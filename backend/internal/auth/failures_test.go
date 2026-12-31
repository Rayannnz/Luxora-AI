package auth_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/db"
	"luxora/backend/internal/testkit"
)

// fault is something the database refuses, and the way back.
type fault struct{ breaks, restores string }

// without makes every statement that names the column fail.
func without(table, column string) fault {
	return fault{fmt.Sprintf("alter table %s rename column %s to out_of_reach", table, column),
		fmt.Sprintf("alter table %s rename column out_of_reach to %s", table, column)}
}

// refusing makes writes to a table fail. when says which: "insert on t for each statement".
func refusing(when, table string) fault {
	return fault{`create or replace function refuse() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$;
		create trigger refuse before ` + when + " execute function refuse()", "drop trigger refuse on " + table}
}

func wantDatabaseError(t *testing.T, what string, err error) {
	t.Helper()
	var refused *pgconn.PgError
	// 25P02 is what every statement after the failed one gets: the log would not name the cause.
	if !errors.As(err, &refused) || refused.Code == "25P02" {
		t.Errorf("%s: %v, want the database's own error", what, err)
	}
}

// Another mailbox takes the place of an old one, which changes several rows. When one of them
// cannot be written, all of them stay as they were, and the person can simply try again.
func TestAConnectionIsSavedWholeOrNotAtAll(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.disconnect(t, w.MailboxID)
	w.exec(t, "update integrations set account_reference = 'old@firm.example' where id = $1", w.MailboxID)
	w.exec(t, "insert into daily_runs (firm_id, run_date, checked_at) values ($1, '2026-12-21', now())", w.FirmID)
	w.exec(t, "insert into user_mailboxes (firm_id, user_id, integration_id) values ($1, $2, $3)", w.FirmID, w.StaffID, w.MailboxID)
	const all = `select concat_ws(' | ', (select string_agg(i::text, ',' order by i.id) from integrations i), (select string_agg(d::text, ',') from daily_runs d),
		(select string_agg(u::text, ',' order by u.integration_id) from user_mailboxes u), (select count(*) from audit_events))`
	before := w.one(t, all)
	for _, c := range []struct {
		name  string
		fault fault
	}{
		{"which provider it is", without("integrations", "region")},
		{"the turn of two at once", fault{"revoke update on firms from luxora_app", "grant update on firms to luxora_app"}},
		{"the card", without("integrations", "name")},
		{"the new mailbox's row", refusing("insert on integrations for each statement", "integrations")},
		{"the old mailbox's name", refusing("update on integrations for each row when (new.name <> old.name)", "integrations")},
		{"who sees the mailbox", refusing("insert on user_mailboxes for each statement", "user_mailboxes")},
		{"the access", refusing("update on integrations for each row when (new.credentials_encrypted is not null)", "integrations")},
		{"the monitor's next look", refusing("update on daily_runs for each statement", "daily_runs")},
		{"the audit log", refusing("insert on audit_events for each statement", "audit_events")},
	} {
		start, err := w.StartConnect(ctx, who, w.MailboxID)
		if err != nil {
			t.Fatal(err)
		}
		code, state, err := w.providers.Consent(start.URL)
		if err != nil {
			t.Fatal(err)
		}
		w.exec(t, c.fault.breaks)
		wantDatabaseError(t, c.name, w.FinishConnect(ctx, who, code, state, start.Flow))
		w.exec(t, c.fault.restores)
		if after := w.one(t, all); after != before {
			t.Fatalf("%s: part of it was saved:\n%s\nbefore:\n%s", c.name, after, before)
		}
	}
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatalf("the next try: %v", err)
	}
	if n := w.one(t, "select count(*)::text from user_mailboxes u join integrations i on i.id = u.integration_id where i.status = 'connected'"); n != "1" {
		t.Errorf("the person who saw the old mailbox sees %s connected ones, want 1", n)
	}
}

func TestStartingAConnectionTheDatabaseDoesNotKnow(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	f := without("integrations", "region")
	w.exec(t, f.breaks)
	start, err := w.StartConnect(ctx, who, w.MailboxID)
	wantDatabaseError(t, "start", err)
	if start != (auth.Authorization{}) {
		t.Errorf("the browser is sent to %q", start.URL)
	}
}

// What can change while the person is at Google's page: the card is deleted after its last look,
// the installation loses its Google client, and Google may give an account without an address.
func TestWhatChangesDuringTheConsent(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	finish := func(id string, service *auth.Service) error {
		t.Helper()
		start, err := w.StartConnect(ctx, who, id)
		if err != nil {
			t.Fatal(err)
		}
		code, state, err := w.providers.Consent(start.URL)
		if err != nil {
			t.Fatal(err)
		}
		return service.FinishConnect(ctx, who, code, state, start.Flow)
	}

	spare := w.addMailbox(t, "Spare")
	before := w.one(t, integration, spare)
	settings := w.settings
	settings.Google = auth.App{}
	wantCode(t, "the client was taken out of the settings", finish(spare, auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger)), "not_configured")

	wantCode(t, "a mailbox without an address", finish(spare, w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/profile") {
			reply(rw, 200, map[string]string{"historyId": "1"})
			return
		}
		next.ServeHTTP(rw, r)
	})), "provider_unavailable")
	if after := w.one(t, integration, spare); after != before {
		t.Errorf("the card changed from %s to %s", before, after)
	}

	wantCode(t, "the card was deleted at the last moment", finish(spare, w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/profile") {
			if _, err := w.DB.Owner.Exec(ctx, "delete from integrations where id = $1", spare); err != nil {
				t.Error(err)
			}
		}
		next.ServeHTTP(rw, r)
	})), "not_found")
	if n := w.one(t, "select count(*)::text from audit_events where event_type = 'integration.connected'"); n != "0" {
		t.Errorf("the audit log has %s connections", n)
	}
}

// Clio has an address for each region. Without a known one nothing is sent anywhere: not the
// person, not a token.
func TestAClioRegionThatIsNotKnown(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	if err := w.connect(t, who, w.ClioID); err != nil {
		t.Fatal(err)
	}
	w.exec(t, "update integrations set region = 'mars' where id = $1", w.ClioID)
	settings := w.settings
	settings.Endpoints.Clio = "" // Clio's own addresses, by region
	service := auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger)
	const says = `unknown region "mars"`
	if start, err := service.StartConnect(ctx, who, w.ClioID); err == nil || !strings.Contains(err.Error(), says) || start.URL != "" {
		t.Errorf("connecting: %q, %v", start.URL, err)
	}
	if client, err := service.Connectors().Clio(ctx, w.FirmID); err == nil || !strings.Contains(err.Error(), says) || client != nil {
		t.Errorf("using: %v, %v", client, err)
	}
	if service.Withdraw(ctx, w.FirmID, w.ClioID) {
		t.Error("the access was called withdrawn")
	}
}

func TestWithdrawingAtAnAddressThatIsNone(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	settings := w.settings
	settings.Endpoints.GoogleRevoke = "http://[::1/revoke"
	if auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger).Withdraw(ctx, w.FirmID, w.MailboxID) {
		t.Error("the access was called withdrawn")
	}
	if _, refresh := w.providers.Good(); refresh != 1 {
		t.Errorf("%d refresh tokens work, want the one that nobody withdrew", refresh)
	}
}

// A sign-in that cannot be written down whole gives no session, and the audit log does not say
// that somebody signed in.
func TestASignInThatCannotBeSaved(t *testing.T) {
	w := newWorld(t)
	const state = `select concat_ws('|', (select count(*) from sessions), (select count(*) from audit_events), (select coalesce(google_subject, '-') from users where id = $1))`
	for _, c := range []struct {
		name  string
		fault fault
	}{
		{"finding the user", fault{"alter function auth_find_user(text) rename to out_of_reach", "alter function out_of_reach(text) rename to auth_find_user"}},
		{"tying the account", refusing("update on users for each statement", "users")},
		{"clearing old sessions", refusing("delete on sessions for each statement", "sessions")},
		{"the session", refusing("insert on sessions for each statement", "sessions")},
		{"the audit log", refusing("insert on audit_events for each statement", "audit_events")},
	} {
		w.exec(t, c.fault.breaks)
		in, err := w.signIn(t)
		wantDatabaseError(t, c.name, err)
		if in != (auth.SignedIn{}) {
			t.Errorf("%s: the browser gets a session", c.name)
		}
		w.exec(t, c.fault.restores)
		if got := w.one(t, state, w.AdminID); got != "0|0|-" {
			t.Errorf("%s: sessions, audit records and account: %s, want none", c.name, got)
		}
	}
	w.mustSignIn(t)
}

// A session that cannot be looked up is an error, not "signed out": the web app would send the
// person to the sign-in page for an outage.
func TestASessionThatCannotBeLookedUp(t *testing.T) {
	w := newWorld(t)
	_, token := w.mustSignIn(t)
	const signature = "(bytea, timestamptz, integer)"
	w.exec(t, "alter function auth_use_session"+signature+" rename to out_of_reach")
	who, found, err := w.UseSession(ctx, token)
	wantDatabaseError(t, "looking up", err)
	if found || who != (auth.Who{}) {
		t.Errorf("found %t, %+v", found, who)
	}
	w.exec(t, "alter function out_of_reach"+signature+" rename to auth_use_session")
	if _, found, err := w.UseSession(ctx, token); !found || err != nil {
		t.Errorf("afterwards: %t, %v", found, err)
	}
}

func TestHalfAFirmIsNotAdded(t *testing.T) {
	w := newWorld(t)
	add := func() error {
		_, err := auth.AddFirm(ctx, w.DB.Owner, auth.NewFirm{Name: "New Law", AdminName: "Kim Park", AdminEmail: "kim.park@new.example", Mailboxes: []string{"One", "Two"}})
		return err
	}
	for _, c := range []struct {
		name  string
		fault fault
	}{
		{"the firm", refusing("insert on firms for each statement", "firms")},
		{"its administrator", refusing("insert on users for each statement", "users")},
		{"the second mailbox", refusing("insert on integrations for each row when (new.name = 'Two')", "integrations")},
		{"Clio", refusing("insert on integrations for each row when (new.provider = 'clio')", "integrations")},
	} {
		w.exec(t, c.fault.breaks)
		err := add()
		wantDatabaseError(t, c.name, err)
		if err != nil && !strings.HasPrefix(err.Error(), "auth: adding a firm: ") {
			t.Errorf("%s: the error does not say what failed: %v", c.name, err)
		}
		w.exec(t, c.fault.restores)
		if got := w.one(t, "select concat_ws(' ', (select count(*) from firms), (select count(*) from users), (select count(*) from integrations))"); got != "1 2 2" {
			t.Errorf("%s: firms, users and connections: %s, want those of the first firm", c.name, got)
		}
	}
	if err := add(); err != nil {
		t.Errorf("the next try: %v", err)
	}
}

// Saved access that cannot be read is an error of its own. "Not connected" would hide it.
func TestSavedAccessThatCannotBeRead(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	open := func() error {
		client, err := w.Service.Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
		if err != nil && client != nil {
			t.Error("an error and a client")
		}
		return err
	}
	f := without("integrations", "credentials_encrypted")
	w.exec(t, f.breaks)
	wantDatabaseError(t, "the row", open())
	w.exec(t, f.restores)

	sealed, err := w.Box.Seal([]byte("ya29.private, not JSON"), "firm:"+w.FirmID+":integration:"+w.MailboxID+":tokens")
	if err != nil {
		t.Fatal(err)
	}
	w.exec(t, "update integrations set credentials_encrypted = $2 where id = $1", w.MailboxID, sealed)
	if err := open(); err == nil || errors.Is(err, connect.ErrNotConnected) || err.Error() != "auth: the saved tokens are unreadable" {
		t.Errorf("damaged tokens: %v", err)
	}
}

// Renewing needs the database and the Google client. Without one of them the request fails, no
// token is asked for, and the saved access is not lost.
func TestARenewalThatCannotStart(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.expiring(t, who, w.MailboxID)
	settings := w.settings
	settings.Google = auth.App{}
	withoutClient, err := auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger).Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withoutClient.Profile(ctx); err == nil || !strings.Contains(err.Error(), "not_configured") {
		t.Errorf("without the client: %v", err)
	}
	mailbox, err := w.Service.Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	f := without("integrations", "credentials_encrypted")
	w.exec(t, f.breaks)
	if _, err := mailbox.Profile(ctx); err == nil {
		t.Error("without the database: no error")
	}
	w.exec(t, f.restores)
	if n := w.providers.Renewals(); n != 0 {
		t.Errorf("%d tokens were asked for", n)
	}
	if profile, err := mailbox.Profile(ctx); err != nil || profile.Address != testkit.MailboxAddress || w.providers.Renewals() != 1 {
		t.Errorf("afterwards: %+v, %v, %d renewals", profile, err, w.providers.Renewals())
	}
}

// Google cannot be reached at all when the code is to be exchanged. The log says so without the
// address, which the error of the network repeats.
func TestNobodyAnswersTheExchange(t *testing.T) {
	w := newWorld(t)
	w.providers.SetPerson(authfake.Account{Subject: "g-alex", Email: testkit.AdminEmail})
	settings := w.settings
	settings.Endpoints.GoogleToken = "http://127.0.0.1:1/token-address"
	service := auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger)
	start, err := service.StartSignIn("/")
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.FinishSignIn(ctx, "code-x", stateOf(start.URL), start.Flow)
	wantCode(t, "no answer", err, "provider_unavailable")
	if log := w.log.String(); !strings.Contains(log, `reason="no usable answer"`) || strings.Contains(log, "token-address") || strings.Contains(log, "code-x") {
		t.Errorf("the log says: %s", log)
	}
}

// The same for a sign-in with a password: no half session, and no wrong try that is lost without a
// word. An outage is not "the password is not right": the person would try again until the lock.
func TestAPasswordThatCannotBeCheckedOrSaved(t *testing.T) {
	w := newWorld(t)
	w.setPassword(t, w.StaffID, secret)
	in, err := w.SignInWithPassword(ctx, testkit.StaffEmail, secret, "/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	who, _, err := w.UseSession(ctx, in.Token)
	if err != nil {
		t.Fatal(err)
	}
	const all = `select concat_ws(' | ', (select string_agg(concat_ws(',', password_hash, failed_sign_ins, locked_until, last_sign_in_at), ';' order by id) from users),
		(select string_agg(id::text, ',') from sessions), (select count(*) from audit_events))`
	const updates = "update on users for each row when "
	for _, c := range []struct {
		name     string
		wrong    int // tries that were wrong before
		password string
		fault    fault
	}{
		{"finding the address", 0, secret, fault{"alter function auth_find_user(text) rename to out_of_reach", "alter function out_of_reach(text) rename to auth_find_user"}},
		{"reading the password", 0, secret, without("users", "password_hash")},
		{"starting the count again", 0, secret, refusing(updates+"(new.failed_sign_ins = 0)", "users")},
		{"the time of the sign-in", 0, secret, refusing(updates+"(new.last_sign_in_at is distinct from old.last_sign_in_at)", "users")},
		{"the session", 0, secret, refusing("insert on sessions for each statement", "sessions")},
		{"the audit log", 0, secret, refusing("insert on audit_events for each statement", "audit_events")},
		{"counting a wrong try", 0, "not the password", refusing(updates+"(new.failed_sign_ins > 0)", "users")},
		{"the lock", auth.WrongLimit - 1, "not the password", refusing(updates+"(new.locked_until is not null)", "users")},
		{"the lock in the audit log", auth.WrongLimit - 1, "not the password", refusing("insert on audit_events for each statement", "audit_events")},
	} {
		w.exec(t, "update users set failed_sign_ins = $2 where id = $1", w.StaffID, c.wrong)
		before := w.one(t, all)
		// Advanced, so that every sign-in has a time of its own.
		w.Clock.Advance(time.Second)
		w.exec(t, c.fault.breaks)
		in, err := w.SignInWithPassword(ctx, testkit.StaffEmail, c.password, "/dashboard")
		w.exec(t, c.fault.restores)
		wantDatabaseError(t, c.name, err)
		if in != (auth.SignedIn{}) {
			t.Errorf("%s: the browser gets a session", c.name)
		}
		if after := w.one(t, all); after != before {
			t.Errorf("%s: part of it was saved:\n%s\nbefore:\n%s", c.name, after, before)
		}
	}
	w.exec(t, "update users set failed_sign_ins = 0")

	// Changing it: the old password and every session stay until all of it is saved.
	change := func() error {
		return db.WithFirm(ctx, w.DB.App, w.FirmID, func(tx pgx.Tx) error {
			_, err := auth.ChangePassword(ctx, tx, w.Clock, who, secret, "a brand new password")
			return err
		})
	}
	if _, err := w.SignInWithPassword(ctx, testkit.StaffEmail, secret, "/dashboard"); err != nil { // a session elsewhere, to be ended
		t.Fatal(err)
	}
	before := w.one(t, all)
	for _, c := range []struct {
		name  string
		fault fault
	}{
		{"checking the current one", without("users", "password_hash")},
		{"the new one", refusing(updates+"(new.password_hash <> old.password_hash)", "users")},
		{"ending the other sessions", refusing("delete on sessions for each statement", "sessions")},
		{"the audit log", refusing("insert on audit_events for each statement", "audit_events")},
	} {
		w.exec(t, c.fault.breaks)
		err := change()
		w.exec(t, c.fault.restores)
		wantDatabaseError(t, "changing, "+c.name, err)
		if after := w.one(t, all); after != before {
			t.Errorf("changing, %s: part of it was saved:\n%s\nbefore:\n%s", c.name, after, before)
		}
	}
	if err := change(); err != nil {
		t.Errorf("the next try: %v", err)
	}
	if err := w.withPassword(testkit.StaffEmail, "a brand new password"); err != nil {
		t.Errorf("the new password: %v", err)
	}
	if strings.Contains(w.log.String(), secret) || strings.Contains(w.log.String(), "brand new") {
		t.Error("a password is in the log")
	}
}

// The database goes away between Google's answer and the look whether another card has this mailbox.
// Not knowing it, the connection is not saved.
func TestNotKnowingWhoseMailboxItIs(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	before := w.one(t, integration, w.MailboxID)
	f := without("integrations", "provider")
	service := w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/profile") {
			if _, err := w.DB.Owner.Exec(ctx, f.breaks); err != nil {
				t.Error(err)
			}
		}
		next.ServeHTTP(rw, r)
	})
	start, err := w.StartConnect(ctx, who, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	code, state, err := w.providers.Consent(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	err = service.FinishConnect(ctx, who, code, state, start.Flow)
	w.exec(t, f.restores)
	wantDatabaseError(t, "whose mailbox it is", err)
	if after := w.one(t, integration, w.MailboxID); after != before {
		t.Errorf("the card changed from %s to %s", before, after)
	}
	if n := w.one(t, "select count(*)::text from audit_events where event_type = 'integration.connected'"); n != "0" {
		t.Errorf("the audit log has %s connections", n)
	}
}
