package seed_test

import (
	"context"
	"testing"

	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/seed"
)

func one(t *testing.T, d *dbtest.DB, query string) (out string) {
	t.Helper()
	if err := d.Owner.QueryRow(context.Background(), "select coalesce(("+query+")::text, 'null')").Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func exec(t *testing.T, d *dbtest.DB, statement string) {
	t.Helper()
	if _, err := d.Owner.Exec(context.Background(), statement); err != nil {
		t.Fatal(err)
	}
}

const (
	hours = "select concat_ws(' ', to_char(opens_at, 'HH24:MI'), to_char(closes_at, 'HH24:MI'), cardinality(working_days), ai_provider, ai_endpoint, ai_model) from firms"
	users = "select string_agg(email || ' ' || role, ', ' order by email) from users"
)

// The demo works at any hour, says nothing was checked before anything was, and is started again
// with `docker compose up` without taking back what its user has set.
func TestTheDemoFirm(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	start := func(address string) string {
		t.Helper()
		id, timezone, err := seed.Demo(ctx, d.Owner, address)
		if err != nil || timezone != "America/New_York" {
			t.Fatalf("timezone %q, %v", timezone, err)
		}
		return id
	}
	id := start("http://first.example/v1")
	if got := one(t, d, hours); got != "00:00 23:59 7 local http://first.example/v1 stand-in" {
		t.Errorf("the demo firm: %s", got)
	}
	if got := one(t, d, "select string_agg(name || ' ' || (last_successful_sync_at is null), ', ' order by name) || ' ' || (select count(*) from gmail_labels) from integrations where status = 'connected'"); got != "Clio Manage true, Closings mailbox true 0" {
		t.Errorf("connections that were never checked, and labels: %s", got)
	}
	// Not used yet: the stand-ins may have moved to another address.
	if again := start("http://second.example/v1"); again != id {
		t.Error("a second firm was added")
	}
	if got := one(t, d, hours); got != "00:00 23:59 7 local http://second.example/v1 stand-in" {
		t.Errorf("before its first use: %s", got)
	}
	exec(t, d, `update firms set last_daily_run_on = '2026-12-23', opens_at = '10:00', closes_at = '16:00', working_days = '{mon}', ai_model = 'chosen';
		update integrations set last_successful_sync_at = now() where provider = 'clio'`)
	start("http://third.example/v1")
	if got := one(t, d, hours); got != "10:00 16:00 1 local http://second.example/v1 chosen" {
		t.Errorf("after its first use the settings were changed to %s", got)
	}
	if got := one(t, d, "select last_successful_sync_at is null from integrations where provider = 'clio'"); got != "false" {
		t.Error("the last check was forgotten")
	}
}

// A trial's firm belongs to whoever runs it as soon as it has been used.
func TestTheTrialFirmKeepsWhatItsAdministratorSet(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	start := func(admin string) error {
		_, _, err := seed.Trial(ctx, d.Owner, admin, "http://standins.example/v1")
		return err
	}
	if err := start("Owner@Example.com"); err != nil {
		t.Fatal(err)
	}
	if got := one(t, d, hours); got != "00:00 23:59 7 local http://standins.example/v1 stand-in" {
		t.Errorf("the trial firm: %s", got)
	}
	if got := one(t, d, users); got != "owner@example.com administrator" {
		t.Errorf("users: %s", got)
	}
	// The mailbox is a real one, so nobody but its owner can connect it.
	if got := one(t, d, "select string_agg(provider || ' ' || status || ' ' || sends_reminders, ', ' order by provider) from integrations"); got != "clio connected false, gmail not_connected true" {
		t.Errorf("connections: %s", got)
	}
	if got := one(t, d, "select count(*) || ' ' || string_agg(version || ' ' || active || ' ' || (length(body) > 20), ',') from instruction_versions"); got != "1 1 true true" {
		t.Errorf("instructions: %s; want one active version, or the AI is not used", got)
	}

	exec(t, d, `update firms set last_daily_run_on = '2026-12-23', opens_at = '09:00', closes_at = '17:00', working_days = '{mon,tue}', ai_provider = 'openai', ai_endpoint = '', ai_model = 'chosen';
		update instruction_versions set active = false; insert into instruction_versions (firm_id, version, body, active) select id, 2, 'Mine.', true from firms`)
	for range 2 {
		if err := start("owner@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if got := one(t, d, hours); got != "09:00 17:00 2 openai  chosen" {
		t.Errorf("the settings were changed to %s", got)
	}
	if got := one(t, d, "select string_agg(version || ' ' || active, ', ' order by version) from instruction_versions"); got != "1 false, 2 true" {
		t.Errorf("instructions: %s", got)
	}
	if got := one(t, d, "select count(*) || ' ' || (select count(*) from users) from firms"); got != "1 1" {
		t.Errorf("firms and users: %s", got)
	}
}

func TestATrialNeedsAnAddressThatIsFree(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	if _, _, err := seed.Trial(ctx, d.Owner, "not an address", "http://standins.example/v1"); err == nil || one(t, d, "select count(*) from firms") != "0" {
		t.Errorf("a firm nobody can sign in to: %v", err)
	}
	d.User(t, d.Firm(t, "Another firm"), "taken@example.com", "staff")
	if _, _, err := seed.Trial(ctx, d.Owner, "taken@example.com", "http://standins.example/v1"); err == nil || one(t, d, "select count(*) from firms") != "1" {
		t.Errorf("someone of another firm became the administrator: %v", err)
	}
	if _, _, err := seed.Trial(ctx, d.Owner, "owner@example.com", "http://standins.example/v1"); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"taken@example.com", "nonsense"} { // corrected in the settings, wrongly
		if _, _, err := seed.Trial(ctx, d.Owner, address, "http://standins.example/v1"); err == nil {
			t.Errorf("%q was accepted as the administrator of the trial that is there", address)
		}
	}
	if got := one(t, d, users); got != "owner@example.com administrator, taken@example.com staff" {
		t.Errorf("users: %s", got)
	}
}

// Seeding again brings nothing back that a developer has changed or removed.
func TestSeedingAgainChangesNothing(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	if _, err := seed.Dev(ctx, d.Owner); err != nil {
		t.Fatal(err)
	}
	// Nobody can use the sample as it stands for a real account: it holds no access and no key.
	if got := one(t, d, "select (select count(*) from integrations where credentials_encrypted is not null) + (select count(*) from firms where ai_key_encrypted is not null)"); got != "0" {
		t.Error("the sample firm has credentials")
	}
	exec(t, d, "delete from users where role = 'staff'; update firms set footer = 'Mine'; delete from integrations where provider = 'clio'")
	if _, err := seed.Dev(ctx, d.Owner); err != nil {
		t.Fatal(err)
	}
	if got := one(t, d, "select concat_ws(' ', (select count(*) from users), footer, (select count(*) from integrations)) from firms"); got != "2 Mine 3" {
		t.Errorf("after seeding again: %s", got)
	}
}
