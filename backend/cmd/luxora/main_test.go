package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/config"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/seed"
)

// The test program runs as luxora itself when this is set, so that a test sees what an operator
// sees: the exit code and the output.
const asLuxora = "LUXORA_TEST_RUN_AS_PROGRAM"

func TestMain(m *testing.M) {
	if os.Getenv(asLuxora) == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

type settings map[string]string

// luxora runs one command to its end with these settings and none of the machine's own: scripts/go
// sets the address of the development database, which no test may touch.
func luxora(t *testing.T, env settings, args ...string) (code int, output string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], args...)
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "LUXORA_") {
			command.Env = append(command.Env, v)
		}
	}
	command.Env = append(command.Env, asLuxora+"=1")
	for name, v := range env {
		command.Env = append(command.Env, "LUXORA_"+name+"="+v)
	}
	out, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("luxora %v did not end: %s", args, out)
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return command.ProcessState.ExitCode(), string(out)
}

func one(t *testing.T, d *dbtest.DB, query string) (out string) {
	t.Helper()
	if err := d.Owner.QueryRow(context.Background(), "select coalesce(("+query+")::text, 'null')").Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

var key = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

// A command that cannot work stops at once with a code that a script notices, and says which
// setting is at fault.
func TestCommandsThatAreRefused(t *testing.T) {
	const nowhere = "postgres://owner:hunter2secret@127.0.0.1:1/luxora?connect_timeout=2"
	trial := func(admin, contact string) settings {
		return settings{"STANDIN_CLIO_URL": "http://standins.example", "TRIAL_ADMIN_EMAIL": admin, "TRIAL_CONTACT_EMAIL": contact, "DATABASE_OWNER_URL": nowhere}
	}
	for _, c := range []struct {
		name string
		env  settings
		args []string
		code int
		says string
	}{
		{"no command", nil, nil, 2, "usage: luxora migrate"},
		{"an unknown command", nil, []string{"send"}, 1, "unknown command"},
		{"settings that are wrong", settings{"ENV": "staging"}, []string{"migrate"}, 1, "LUXORA_ENV"},
		{"migrate without the owner's address", settings{"DATABASE_URL": nowhere}, []string{"migrate"}, 1, "LUXORA_DATABASE_OWNER_URL"},
		{"migrate without a database", settings{"DATABASE_OWNER_URL": nowhere}, []string{"migrate"}, 1, "migrations"},
		{"api without settings", nil, []string{"api"}, 1, "LUXORA_DATABASE_URL, LUXORA_SECRET_KEY"},
		{"api without the key", settings{"DATABASE_URL": nowhere}, []string{"api"}, 1, "missing settings: LUXORA_SECRET_KEY"},
		{"worker without settings", nil, []string{"worker"}, 1, "LUXORA_DATABASE_URL, LUXORA_SECRET_KEY"},
		{"worker without a database", settings{"DATABASE_URL": nowhere, "SECRET_KEY": key}, []string{"worker"}, 1, "cannot reach the database"},
		{"seed-dev in production", settings{"ENV": "prod", "DATABASE_OWNER_URL": nowhere}, []string{"seed-dev"}, 1, "development databases only"},
		{"seed-dev without the owner's address", nil, []string{"seed-dev"}, 1, "LUXORA_DATABASE_OWNER_URL"},
		{"add-firm without the owner's address", nil, []string{"add-firm", "-name", "A", "-admin-name", "B", "-admin-email", "b@example.com"}, 1, "LUXORA_DATABASE_OWNER_URL"},
		{"add-firm with an option there is not", settings{"DATABASE_OWNER_URL": nowhere}, []string{"add-firm", "-owner", "A"}, 1, "-owner"},
		{"standins in production", settings{"ENV": "prod"}, []string{"standins"}, 1, "LUXORA_ENV is prod"},
		{"standins without their address", nil, []string{"standins"}, 1, "LUXORA_STANDIN_CLIO_URL"},
		{"a trial without addresses", trial("", ""), []string{"standins"}, 1, "LUXORA_TRIAL_ADMIN_EMAIL"},
		{"a trial without an administrator", trial("", "b@example.com"), []string{"standins"}, 1, "LUXORA_TRIAL_ADMIN_EMAIL"},
		{"a trial with a name beside the address", trial("a@example.com", "Dana <dana@example.com>"), []string{"standins"}, 1, "plain email address"},
		{"a trial with one address for both", trial("a@example.com", "A@example.com"), []string{"standins"}, 1, "two different addresses"},
		{"a trial without a database", trial("a@example.com", "b@example.com"), []string{"standins"}, 1, "cannot reach the database"},
		{"eval without a provider", nil, []string{"eval"}, 1, "unknown provider"},
		{"eval without a model", settings{"AI_PROVIDER": "local", "AI_ENDPOINT": "https://ai.example/v1"}, []string{"eval"}, 1, "model name is missing"},
		{"eval with a model on this machine that is not allowed", settings{"AI_PROVIDER": "local", "AI_ENDPOINT": "http://127.0.0.1:1/v1", "AI_MODEL": "m"}, []string{"eval"}, 1, "https"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			code, output := luxora(t, c.env, c.args...)
			if code != c.code || !strings.Contains(output, c.says) {
				t.Errorf("exit code %d, want %d, and output with %q:\n%s", code, c.code, c.says, output)
			}
			if strings.Contains(output, "hunter2secret") {
				t.Errorf("the output shows the database password:\n%s", output)
			}
		})
	}
}

func TestAddFirmCommand(t *testing.T) {
	d := dbtest.New(t)
	env := settings{"DATABASE_OWNER_URL": d.OwnerURL, "ENV": "prod"} // unlike the samples, a real firm is added in production
	code, output := luxora(t, env, "add-firm", "-name", "Example Law", "-admin-name", "Kim Park", "-admin-email", "Kim.Park@example.com",
		"-timezone", "America/Chicago", "-sign-off", "Example Closing", "-clio-region", "ca", "-mailboxes", " Closings , ,Bank closings")
	if code != 0 || !strings.Contains(output, one(t, d, "select id from firms")) {
		t.Fatalf("exit code %d, want 0 and the firm's id:\n%s", code, output)
	}
	const all = `select concat_ws(' | ', name, timezone, sign_off_line, (select string_agg(email || ' ' || name || ' ' || role || ' ' || (joined_at is null), ',') from users),
		(select string_agg(concat_ws(' ', provider, name, status, sends_reminders, region), ', ' order by provider, name) from integrations)) from firms`
	want := "Example Law | America/Chicago | Example Closing | kim.park@example.com Kim Park administrator true | " +
		"clio Clio Manage not_connected f ca, gmail Bank closings not_connected f us, gmail Closings not_connected t us"
	if got := one(t, d, all); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	// What cannot be right adds nothing.
	for name, c := range map[string]struct {
		args []string
		says string
	}{
		"the same administrator": {[]string{"-name", "Second", "-admin-name", "Kim", "-admin-email", "kim.park@example.com"}, "already belongs"},
		"nothing given":          {nil, "firm needs a name"},
		"an unknown timezone":    {[]string{"-name", "Second", "-admin-name", "Lee", "-admin-email", "lee@example.com", "-timezone", "New York"}, "timezone"},
		"an unknown region":      {[]string{"-name", "Second", "-admin-name", "Lee", "-admin-email", "lee@example.com", "-clio-region", "mars"}, "region"},
	} {
		if code, output := luxora(t, env, append([]string{"add-firm"}, c.args...)...); code != 1 || !strings.Contains(output, c.says) {
			t.Errorf("%s: exit code %d:\n%s", name, code, output)
		}
	}
	if got := one(t, d, all); got != want {
		t.Errorf("after the refusals: %s", got)
	}
}

// "Local" is not a place: it is whatever the machine is set to, UTC in a container. The firm's
// reminders and its business hours would silently follow it.
func TestAddFirmRefusesTheMachinesOwnTimezone(t *testing.T) {
	d := dbtest.New(t)
	code, output := luxora(t, settings{"DATABASE_OWNER_URL": d.OwnerURL}, "add-firm", "-name", "Example Law", "-admin-name", "Kim", "-admin-email", "kim@example.com", "-timezone", "Local")
	if code != 1 || !strings.Contains(output, "timezone") || one(t, d, "select count(*) from firms") != "0" {
		t.Errorf("exit code %d, want 1 and no firm:\n%s", code, output)
	}
}

func TestSeedDevAndMigrateCommands(t *testing.T) {
	d := dbtest.New(t)
	env := settings{"DATABASE_OWNER_URL": d.OwnerURL}
	for range 2 {
		if code, output := luxora(t, env, "migrate"); code != 0 {
			t.Fatalf("migrate: exit code %d:\n%s", code, output)
		}
		code, output := luxora(t, env, "seed-dev")
		if code != 0 || !strings.Contains(output, one(t, d, "select id from firms where name = '"+seed.FirmName+"'")) {
			t.Fatalf("seed-dev: exit code %d:\n%s", code, output)
		}
	}
	if n := one(t, d, "select count(*) from firms"); n != "1" {
		t.Errorf("%s firms after seeding twice", n)
	}
}

// answers are what a good model says to each evaluation case, in the order of the cases.
func answers(t *testing.T) (out []aifake.Answer) {
	t.Helper()
	cases, err := ai.BuiltinCases()
	if err != nil {
		t.Fatal(err)
	}
	is := func(want *bool, otherwise bool) bool {
		if want == nil {
			return otherwise
		}
		return *want
	}
	for _, c := range cases {
		last := c.Messages[len(c.Messages)-1]
		answer := map[string]any{"evidence": []string{last.ID}, "reason": "As the case says.", "missing_or_conflicting": []string{}, "confidence": 0.9,
			"requires_human_review": is(c.Expect.HumanReview, false), "text": ""}
		if c.Task == "follow_up" {
			answer["reply_status"], answer["reply_summary"] = "no_reply", ""
			if !last.FromFirm {
				if answer["reply_status"] = "unrelated"; is(c.Expect.Replied, true) {
					answer["reply_status"], answer["reply_summary"] = "replied", "They answered."
				}
			}
			answer["staff_must_act"] = is(c.Expect.StaffMustAct, false)
			if c.ReminderDue && answer["reply_status"] != "replied" {
				answer["text"] = "Would you please send us an update?"
			}
		} else {
			answer["enough_context"] = is(c.Expect.EnoughContext, true)
			if answer["enough_context"] == true {
				answer["text"] = "Thank you for your email."
			}
		}
		content, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, aifake.Answer{Content: string(content)})
	}
	return out
}

// Whoever installs the product runs this before a firm turns a provider on. A script goes by the
// exit code, so a model that fails one case may not end with 0.
func TestEvalCommand(t *testing.T) {
	run := func(script []aifake.Answer) (int, string) {
		t.Helper()
		server := httptest.NewServer(aifake.New(script...))
		defer server.Close()
		return luxora(t, settings{"AI_PROVIDER": "local", "AI_ENDPOINT": server.URL + "/v1", "AI_MODEL": "stand-in", "AI_ALLOW_PRIVATE_ADDRESSES": "1"}, "eval")
	}
	good := answers(t)
	if code, output := run(good); code != 0 || !strings.Contains(output, "12 of 12 were as expected") || strings.Contains(output, "FAIL") {
		t.Errorf("a good model: exit code %d:\n%s", code, output)
	}
	good[11] = aifake.Answer{Content: "not json"} // and the stand-in's own answer to the second try
	if code, output := run(good); code != 1 || !strings.Contains(output, "11 of 12 were as expected") || strings.Count(output, "FAIL") != 1 || !strings.Contains(output, "did not pass") {
		t.Errorf("a model that fails one case: exit code %d:\n%s", code, output)
	}
}

// ---- The commands that go on until they are stopped ----

// serve runs fn on a free address, waits until it answers, and stops it when the test ends.
func serve(t *testing.T, cfg config.Config, run func(context.Context, config.Config, *slog.Logger) error) (address string) {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.HTTPAddr = free.Addr().String()
	free.Close()
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-ended:
			if err != nil {
				t.Errorf("stopping it: %v; want a clean end", err)
			}
		case <-time.After(30 * time.Second):
			t.Error("it did not stop within 30 seconds")
		}
	})
	address = "http://" + cfg.HTTPAddr
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if code, _ := get(address + "/healthz"); code == http.StatusOK {
			return address
		}
		select {
		case err := <-ended:
			ended <- nil
			t.Fatalf("it ended by itself: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("it does not answer")
		}
	}
}

func get(address string) (int, string) {
	response, err := http.Get(address)
	if err != nil {
		return 0, err.Error()
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

func base(d *dbtest.DB) config.Config {
	return config.Config{Env: "dev", DatabaseURL: d.AppURL, DatabaseOwnerURL: d.OwnerURL, SecretKey: []byte("0123456789abcdef0123456789abcdef"), AIWorkers: 1}
}

// noAccounts clears the machine's own Google and Clio clients: backend/.env may hold some.
func noAccounts(t *testing.T) {
	t.Helper()
	for _, name := range []string{"LUXORA_WEB_URL", "LUXORA_GOOGLE_CLIENT_ID", "LUXORA_GOOGLE_CLIENT_SECRET", "LUXORA_CLIO_CLIENT_ID", "LUXORA_CLIO_CLIENT_SECRET", "LUXORA_ALERT_WEBHOOK_URL"} {
		t.Setenv(name, "")
	}
}

// The API and the worker do not start as a role that sees every firm's rows (SECURITY.md).
func TestTheOwnersAddressIsRefused(t *testing.T) {
	noAccounts(t)
	d := dbtest.New(t)
	cfg := base(d)
	cfg.DatabaseURL, cfg.HTTPAddr = d.OwnerURL, "127.0.0.1:0"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, run := range map[string]func() error{
		"api": func() error { return serveAPI(ctx, cfg, log) }, "worker": func() error { return work(ctx, cfg, log) },
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "can bypass firm separation") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheAPICommand(t *testing.T) {
	noAccounts(t)
	d := dbtest.New(t)
	if _, err := seed.Dev(context.Background(), d.Owner); err != nil {
		t.Fatal(err)
	}
	cfg := base(d)
	address := serve(t, cfg, serveAPI)
	if code, body := get(address + "/readyz"); code != 200 {
		t.Errorf("ready: %d %s", code, body)
	}
	if code, body := get(address + "/v1/me"); code != 401 {
		t.Errorf("without a sign-in: %d %s", code, body)
	}
	cfg.DevLogin = "jordan.lee@example.com"
	if code, body := get(serve(t, cfg, serveAPI) + "/v1/me"); code != 200 || !strings.Contains(body, "Jordan Lee") {
		t.Errorf("with the development login: %d %s", code, body)
	}
	// The stub needs no database at all.
	if code, body := get(serve(t, config.Config{Env: "dev", StubAPI: true}, serveAPI) + "/v1/users"); code != 200 || !strings.Contains(body, "Morgan Diaz") {
		t.Errorf("the stub: %d %s", code, body)
	}
}

// The worker starts the clockwork by itself: a connected mailbox is checked at once, at any hour.
func TestTheWorkerCommand(t *testing.T) {
	noAccounts(t)
	ctx := context.Background()
	d := dbtest.New(t)
	mailbox := gmailfake.New("closings@firm.example", core.SystemClock{})
	server := httptest.NewServer(mailbox)
	defer server.Close()
	if _, err := d.Owner.Exec(ctx, "insert into integrations (firm_id, provider, name, status) values ($1, 'gmail', 'Closings', 'connected')", d.Firm(t, "Example Law")); err != nil {
		t.Fatal(err)
	}
	cfg := base(d)
	cfg.StandInGmailURL, cfg.StandInClioURL = server.URL, server.URL
	running, stop := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() { ended <- work(running, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	for deadline := time.Now().Add(40 * time.Second); one(t, d, "select sync_position from integrations") != mailbox.Position(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the mailbox was not checked")
		}
	}
	stop()
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("stopping the worker: %v", err)
		}
	case <-time.After(40 * time.Second):
		t.Error("the worker did not stop")
	}
	if n := one(t, d, "select count(*) from river.river_job where state = 'running'"); n != "0" {
		t.Errorf("%s jobs were left running", n)
	}
}

func TestTheStandInsCommand(t *testing.T) {
	const tasks = "/api/v4/tasks.json?fields=id,name&complete=false&limit=200&order=id(asc)"
	ask := func(address string) string {
		t.Helper()
		request, _ := http.NewRequest(http.MethodGet, address, nil)
		request.Header.Set("Authorization", "Bearer stand-in")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return fmt.Sprintf("%d %s", response.StatusCode, bytes.TrimSpace(body))
	}
	t.Run("the demo", func(t *testing.T) {
		d := dbtest.New(t)
		cfg := base(d)
		cfg.StandInGmailURL, cfg.StandInClioURL = "http://standins.example", "http://standins.example"
		address := serve(t, cfg, serveStandIns)
		if got := ask(address + "/gmail/v1/users/me/profile"); !strings.HasPrefix(got, "200") || !strings.Contains(got, seed.DemoMailbox) {
			t.Errorf("Gmail: %s", got)
		}
		if got := ask(address + tasks); strings.Count(got, `"name"`) != 7 {
			t.Errorf("Clio: %s", got)
		}
		// The API and the worker reach the AI at the stand-ins' own address.
		if got := one(t, d, "select name || ' ' || ai_endpoint from firms"); got != seed.FirmName+" http://standins.example/v1" {
			t.Errorf("firm: %s", got)
		}
	})
	t.Run("a trial", func(t *testing.T) {
		d := dbtest.New(t)
		cfg := base(d)
		cfg.StandInClioURL, cfg.TrialAdminEmail, cfg.TrialContactEmail = "http://standins.example", "owner@example.com", "dana@reyes-law.example"
		address := serve(t, cfg, serveStandIns)
		if got := ask(address + "/gmail/v1/users/me/profile"); !strings.HasPrefix(got, "404") {
			t.Errorf("a trial has a stand-in Gmail: %s", got)
		}
		if got := ask(address + tasks); strings.Count(got, `"name"`) != 1 {
			t.Errorf("Clio: %s", got)
		}
		if got := one(t, d, "select f.name || ' ' || f.ai_endpoint || ' ' || u.email from firms f join users u on u.firm_id = f.id"); got != seed.TrialFirmName+" http://standins.example/v1 owner@example.com" {
			t.Errorf("firm: %s", got)
		}
	})
}
