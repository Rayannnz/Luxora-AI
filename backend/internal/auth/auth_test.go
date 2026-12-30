package auth_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/testkit"
)

var ctx = context.Background()

// world is a firm whose Google and Clio are stand-ins, from the sign-in page to the API.
type world struct {
	*testkit.World
	*auth.Service
	providers *authfake.Server
	settings  auth.Settings
	logger    *slog.Logger
	log       lockedLog
}

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedLog) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{World: testkit.New(t, time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))}
	w.providers = authfake.New(w.Clock)
	w.providers.Gmail, w.providers.Clio = w.Mailbox, w.Clio
	server := httptest.NewServer(w.providers)
	t.Cleanup(server.Close)
	w.settings = auth.Settings{WebURL: "https://app.example", Google: w.providers.App(), Clio: w.providers.App(),
		Endpoints: w.providers.Endpoints(server.URL)}
	w.logger = slog.New(slog.NewTextHandler(&w.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	w.Service = w.another()
	w.providers.SetPerson(authfake.Account{Subject: "g-alex", Email: testkit.AdminEmail})
	return w
}

// another is a second program on the same database, such as the worker.
func (w *world) another() *auth.Service {
	return auth.New(w.settings, w.DB.App, w.Box, w.Clock, w.logger)
}

func (w *world) signIn(t *testing.T) (auth.SignedIn, error) {
	t.Helper()
	start, err := w.StartSignIn("/dashboard/review?x=1")
	if err != nil {
		t.Fatal(err)
	}
	code, state, err := w.providers.Consent(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return w.FinishSignIn(ctx, code, state, start.Flow)
}

func (w *world) mustSignIn(t *testing.T) (auth.Who, string) {
	t.Helper()
	in, err := w.signIn(t)
	if err != nil {
		t.Fatal(err)
	}
	who, found, err := w.UseSession(ctx, in.Token)
	if err != nil || !found {
		t.Fatalf("session: %t %v", found, err)
	}
	return who, in.Token
}

func (w *world) one(t *testing.T, query string, args ...any) (value string) {
	t.Helper()
	if err := w.DB.Owner.QueryRow(ctx, query, args...).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

func (w *world) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := w.DB.Owner.Exec(ctx, statement, args...); err != nil {
		t.Fatal(err)
	}
}

func wantCode(t *testing.T, what string, err error, code string) {
	t.Helper()
	var refused *auth.Refusal
	if !errors.As(err, &refused) || refused.Code != code {
		t.Errorf("%s: %v, want %s", what, err, code)
	}
}

func TestWhoMaySignIn(t *testing.T) {
	w := newWorld(t)
	in, err := w.signIn(t)
	if err != nil || in.To != "/dashboard/review?x=1" || in.MaxAgeSeconds != 7*24*3600 {
		t.Fatalf("%v, to %q for %d seconds", err, in.To, in.MaxAgeSeconds)
	}
	who, found, err := w.UseSession(ctx, in.Token)
	if err != nil || !found || who.ID != w.AdminID || who.FirmID != w.FirmID || who.Role != core.RoleAdministrator {
		t.Errorf("signed in as %+v, %t, %v", who, found, err)
	}
	if got := w.one(t, "select google_subject || ' ' || (last_sign_in_at = $2) from users where id = $1", w.AdminID, w.Clock.Now()); got != "g-alex true" {
		t.Errorf("user: %s", got)
	}

	w.exec(t, "update users set role = 'none' where id = $1", w.StaffID)
	before := w.one(t, "select count(*)::text from sessions")
	for name, person := range map[string]authfake.Account{
		"an unknown address":        {Subject: "g-x", Email: "nobody@firm.example"},
		"an unverified address":     {Subject: "g-alex", Email: testkit.AdminEmail, Unverified: true},
		"a changed subject":         {Subject: "g-other", Email: testkit.AdminEmail},
		"a removed user":            {Subject: "g-sam", Email: testkit.StaffEmail},
		"no address":                {Subject: "g-alex"},
		"a letter that looks alike": {Subject: "g-alex", Email: strings.Replace(testkit.AdminEmail, "a", "\u0430", 1)},
	} {
		w.providers.SetPerson(person)
		_, err := w.signIn(t)
		wantCode(t, name, err, "not_allowed")
	}
	if after := w.one(t, "select count(*)::text from sessions"); after != before {
		t.Errorf("%s sessions, want %s", after, before)
	}
	if n := w.one(t, "select count(*)::text from audit_events where event_type = 'user.sign_in_refused'"); n != "1" {
		t.Errorf("%s refusals in the audit log, want the changed subject", n)
	}
	// The same person in other letters, later.
	w.providers.SetPerson(authfake.Account{Subject: "g-alex", Email: strings.ToUpper(testkit.AdminEmail)})
	if _, err := w.signIn(t); err != nil {
		t.Errorf("a later sign-in: %v", err)
	}
}

func TestAnswersThatDoNotBelong(t *testing.T) {
	w := newWorld(t)
	start, err := w.StartSignIn("/")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"code_challenge=", "code_challenge_method=S256", "nonce=", "state=", "redirect_uri=https%3A%2F%2Fapp.example%2Fauth%2Fcallback", "scope=openid+email"} {
		if !strings.Contains(start.URL, part) {
			t.Errorf("the address has no %s", part)
		}
	}
	other, _ := w.StartSignIn("/")
	code, state, err := w.providers.Consent(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	finish := func(name, code, state, flow, want string) {
		t.Helper()
		_, err := w.FinishSignIn(ctx, code, state, flow)
		wantCode(t, name, err, want)
	}
	finish("a wrong state", code, "x", start.Flow, "expired")
	finish("no state", code, "", start.Flow, "expired")
	finish("no flow, so no verifier", code, state, "", "expired")
	finish("the flow of another browser", code, state, other.Flow, "expired")
	finish("a damaged flow", code, state, start.Flow[:len(start.Flow)-4]+"AAAA", "expired")
	finish("no code", "", state, start.Flow, "expired")
	connecting, err := w.StartConnect(ctx, auth.Who{User: core.User{ID: w.AdminID, FirmID: w.FirmID}}, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	_, connectState, _ := w.providers.Consent(connecting.URL)
	finish("the flow of a connection", code, connectState, connecting.Flow, "expired")

	if _, err := w.FinishSignIn(ctx, code, state, start.Flow); err != nil {
		t.Fatal(err) // none of the above used the code up
	}
	finish("a reused code", code, state, start.Flow, "expired")

	// A code that was asked for with another verifier, as when someone else's code is slipped in.
	mine, _ := w.StartSignIn("/")
	theirs, _ := w.StartSignIn("/")
	_, mineState, _ := w.providers.Consent(mine.URL)
	theirCode, _, _ := w.providers.Consent(theirs.URL)
	finish("a code with another verifier", theirCode, mineState, mine.Flow, "expired")

	w.providers.SetNonce("another")
	_, err = w.signIn(t)
	wantCode(t, "a wrong nonce", err, "expired")
	w.providers.SetNonce("")

	late, _ := w.StartSignIn("/")
	lateCode, lateState, _ := w.providers.Consent(late.URL)
	w.Clock.Advance(10 * time.Minute)
	finish("too late", lateCode, lateState, late.Flow, "expired")

	w.providers.SetBroken(true)
	broken, _ := w.StartSignIn("/")
	finish("Google does not answer", "code", stateOf(broken.URL), broken.Flow, "provider_unavailable")
}

func stateOf(address string) string {
	_, rest, _ := strings.Cut(address, "state=")
	state, _, _ := strings.Cut(rest, "&")
	return state
}

func TestTheProvidersRefuseAMissingVerifier(t *testing.T) {
	w := newWorld(t)
	start, _ := w.StartSignIn("/")
	stripped := strings.Replace(start.URL, "code_challenge=", "ignored=", 1)
	if _, _, err := w.providers.Consent(stripped); err == nil {
		t.Error("the stand-in accepts a request without PKCE, so the tests above prove nothing")
	}
}

func TestDestinations(t *testing.T) {
	w := newWorld(t)
	for _, to := range []string{"/", "/dashboard/review/R-1042?date=2026-12-23&x=a%2Fb"} {
		if _, err := w.StartSignIn(to); err != nil {
			t.Errorf("%s: %v", to, err)
		}
	}
	for _, to := range []string{"", "dashboard", "https://evil.example", "//evil.example", "/\\evil.example", "\\\\evil.example", "/\t/evil.example",
		"/\n/evil.example", " //evil.example", "javascript:alert(1)", "/.//evil.example", "/a/..//evil.example", "/" + strings.Repeat("a", 1000)} {
		_, err := w.StartSignIn(to)
		wantCode(t, to, err, "invalid_destination")
	}
}

func TestSessionsEnd(t *testing.T) {
	w := newWorld(t)
	alive := func(token string) bool {
		t.Helper()
		_, found, err := w.UseSession(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	_, idle := w.mustSignIn(t)
	w.Clock.Advance(auth.IdleLimit - time.Second)
	if !alive(idle) {
		t.Fatal("ended before the idle limit")
	}
	w.Clock.Advance(auth.IdleLimit - time.Second)
	if !alive(idle) {
		t.Fatal("use did not extend the session")
	}
	w.Clock.Advance(auth.IdleLimit)
	if alive(idle) {
		t.Error("alive at the idle limit")
	}

	_, busy := w.mustSignIn(t)
	for range 15 {
		w.Clock.Advance(auth.IdleLimit - time.Hour)
		if !alive(busy) {
			t.Fatal("a used session ended before the absolute limit")
		}
	}
	w.Clock.Advance(auth.AbsoluteLimit - 15*(auth.IdleLimit-time.Hour) - time.Second)
	if !alive(busy) {
		t.Fatal("ended before the absolute limit")
	}
	w.Clock.Advance(time.Second)
	if alive(busy) {
		t.Error("alive at the absolute limit")
	}

	who, one := w.mustSignIn(t)
	_, two := w.mustSignIn(t)
	if one == two {
		t.Fatal("two sign-ins share a session")
	}
	if err := w.SignOut(ctx, who); err != nil || alive(one) || !alive(two) {
		t.Errorf("after signing out of one of two sessions: %v, %t, %t", err, alive(one), alive(two))
	}
	if err := db.WithFirm(ctx, w.DB.App, w.FirmID, func(tx pgx.Tx) error { return auth.EndSessions(ctx, tx, w.AdminID) }); err != nil || alive(two) {
		t.Errorf("after ending every session: %v, %t", err, alive(two))
	}
	for _, token := range []string{"", "x", strings.Repeat("A", 43), one + "="} {
		if alive(token) {
			t.Errorf("%q is a session", token)
		}
	}
}

// connect plays the whole flow as the person who is signed in.
func (w *world) connect(t *testing.T, who auth.Who, id string) error {
	t.Helper()
	start, err := w.StartConnect(ctx, who, id)
	if err != nil {
		return err
	}
	code, state, err := w.providers.Consent(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return w.FinishConnect(ctx, who, code, state, start.Flow)
}

const integration = `select concat_ws('|', status, status_note, account_reference, sync_position, credentials_encrypted is null, is_default, scopes[1])
	from integrations where id = $1`

func TestConnectingAndUsingGmail(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.exec(t, "update integrations set status = 'needs_reconnecting', status_note = 'Reconnect.', sync_position = '1000' where id = $1", w.MailboxID)
	conns := w.Service.Connectors()
	if _, err := conns.Gmail(ctx, w.FirmID, w.MailboxID); !errors.Is(err, connect.ErrNotConnected) {
		t.Errorf("before connecting: %v", err)
	}
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	if got := w.one(t, integration, w.MailboxID); got != "connected||"+testkit.MailboxAddress+"|1000|f|t|Read messages and threads" {
		t.Errorf("integration: %s", got)
	}
	read := func(c connect.Connectors) error {
		t.Helper()
		mailbox, err := c.Gmail(ctx, w.FirmID, w.MailboxID)
		if err != nil {
			return err
		}
		_, err = mailbox.Profile(ctx)
		return err
	}
	if err := read(conns); err != nil || w.providers.Renewals() != 0 {
		t.Fatalf("%v, %d renewals", err, w.providers.Renewals())
	}

	// An access token about to expire is renewed, once, and saved for every program.
	w.providers.SetLifetime(30 * time.Second)
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	saved := func() string {
		return w.one(t, "select md5(credentials_encrypted) from integrations where id = $1", w.MailboxID)
	}
	updated := func() string { return w.one(t, "select updated_at::text from integrations where id = $1", w.MailboxID) }
	tokens, at := saved(), updated()
	w.providers.SetLifetime(time.Hour)
	if err := read(conns); err != nil || w.providers.Renewals() != 1 || saved() == tokens || updated() != at {
		t.Fatalf("renewing: %v, %d renewals, saved %t, updated_at kept %t", err, w.providers.Renewals(), saved() != tokens, updated() == at)
	}
	if err := read(w.another().Connectors()); err != nil || w.providers.Renewals() != 1 {
		t.Errorf("the other program: %v, %d renewals", err, w.providers.Renewals())
	}

	// Withdrawn at Google: with an access token that has not expired, and with one that has.
	w.providers.RevokeAll()
	if err := read(conns); !errors.Is(err, gmail.ErrNeedsReconnect) {
		t.Errorf("a withdrawn access token: %v", err)
	}
	w.providers.SetLifetime(30 * time.Second)
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	w.providers.RevokeAll()
	if err := read(conns); !errors.Is(err, gmail.ErrNeedsReconnect) {
		t.Errorf("a withdrawn refresh token: %v", err)
	}
	// Google being down is not a withdrawal.
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	w.providers.SetBroken(true)
	if err := read(conns); err == nil || errors.Is(err, gmail.ErrNeedsReconnect) {
		t.Errorf("Google is down: %v", err)
	}
}

func TestOneClioClientPerFirm(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	conns := w.Service.Connectors()
	open := func() clio.Client {
		t.Helper()
		client, err := conns.Clio(ctx, w.FirmID)
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	// Renewed at every use, which must not replace the client.
	w.providers.SetLifetime(30 * time.Second)
	if err := w.connect(t, who, w.ClioID); err != nil {
		t.Fatal(err)
	}
	if got := w.one(t, integration, w.ClioID); !strings.HasPrefix(got, "connected||Example Law Firm (dana@example.com)|f|") {
		t.Errorf("integration: %s", got)
	}
	first := open()
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if client, err := conns.Clio(ctx, w.FirmID); err != nil || client != first {
				t.Errorf("another client: %v", err)
			} else if _, err := client.Account(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if w.providers.Renewals() == 0 || open() != first {
		t.Errorf("%d renewals, same client %t", w.providers.Renewals(), open() == first)
	}

	if err := w.connect(t, who, w.ClioID); err != nil {
		t.Fatal(err)
	}
	second := open()
	if second == first {
		t.Error("a reconnect kept the old client")
	}
	w.providers.RevokeAll()
	if _, err := second.Account(ctx); !errors.Is(err, clio.ErrNeedsReconnect) {
		t.Errorf("withdrawn access: %v", err)
	}
	// Disconnected by the API while the worker still holds the client.
	w.exec(t, "update integrations set status = 'not_connected', credentials_encrypted = null, updated_at = now() where id = $1", w.ClioID)
	if _, err := conns.Clio(ctx, w.FirmID); !errors.Is(err, connect.ErrNotConnected) {
		t.Errorf("after disconnecting: %v", err)
	}
	if _, err := second.Account(ctx); !errors.Is(err, clio.ErrNeedsReconnect) {
		t.Errorf("the old client after disconnecting: %v", err)
	}
	if _, err := conns.Clio(ctx, w.DB.Firm(t, "Other Law")); !errors.Is(err, connect.ErrNotConnected) {
		t.Errorf("another firm: %v", err)
	}
}

func TestAConnectAnswerForSomeoneElse(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	sameUser, _ := w.mustSignIn(t)
	otherFirm := w.DB.Firm(t, "Other Law")
	w.DB.User(t, otherFirm, "kim@other.example", "administrator")
	w.providers.SetPerson(authfake.Account{Subject: "g-kim", Email: "kim@other.example"})
	other, _ := w.mustSignIn(t)
	before := w.one(t, integration, w.MailboxID)

	start, err := w.StartConnect(ctx, who, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	code, state, err := w.providers.Consent(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, "another session of the same person", w.FinishConnect(ctx, sameUser, code, state, start.Flow), "expired")
	wantCode(t, "another firm", w.FinishConnect(ctx, other, code, state, start.Flow), "expired")
	wantCode(t, "a wrong state", w.FinishConnect(ctx, who, code, "x", start.Flow), "expired")
	_, err = w.StartConnect(ctx, other, w.MailboxID)
	wantCode(t, "starting for another firm's mailbox", err, "not_found")
	if after := w.one(t, integration, w.MailboxID); after != before {
		t.Errorf("changed from %s to %s", before, after)
	}
	if err := w.FinishConnect(ctx, who, code, state, start.Flow); err != nil {
		t.Errorf("the one who started: %v", err)
	}
	wantCode(t, "a reused code", w.FinishConnect(ctx, who, code, state, start.Flow), "expired")
}

func TestWhichMailboxMayBeConnected(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)

	w.providers.SetScope("openid https://www.googleapis.com/auth/gmail.readonly")
	wantCode(t, "a permission that was unticked", w.connect(t, who, w.MailboxID), "access_not_granted")
	w.providers.SetScope("")

	var spare string
	if err := w.DB.Owner.QueryRow(ctx, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Spare') returning id::text", w.FirmID).Scan(&spare); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "a mailbox that is on another card", w.connect(t, who, spare), "already_connected")
	w.exec(t, "delete from integrations where id = $1", spare)

	w.exec(t, "update integrations set account_reference = 'old@firm.example', sync_position = '77' where id = $1", w.MailboxID)
	wantCode(t, "reconnecting with another mailbox", w.connect(t, who, w.MailboxID), "wrong_account")

	// After disconnecting it is allowed. The old mailbox keeps its row and its address.
	w.exec(t, "update integrations set status = 'not_connected', send_reminders = true, send_answers = true where id = $1", w.MailboxID)
	w.exec(t, "insert into user_mailboxes (firm_id, user_id, integration_id) select firm_id, id, $2 from users where firm_id = $1 limit 1", w.FirmID, w.MailboxID)
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	if got := w.one(t, integration, w.MailboxID); got != "not_connected||old@firm.example|77|t|f" {
		t.Errorf("the old mailbox: %s", got)
	}
	added := w.one(t, "select id::text from integrations where account_reference = $1", testkit.MailboxAddress)
	if got := w.one(t, integration, added); got != "connected||"+testkit.MailboxAddress+"|f|t|Read messages and threads" {
		t.Errorf("the new mailbox: %s", got)
	}
	if _, err := w.Service.Connectors().Gmail(ctx, w.FirmID, added); err != nil {
		t.Error(err)
	}
	// The firm switched sending on for the account it knew, not for this one. Whoever was given
	// the mailbox goes on seeing its work.
	if got := w.one(t, "select send_reminders::text || send_answers::text from integrations where id = $1", added); got != "falsefalse" {
		t.Errorf("the new account sends by itself: %s", got)
	}
	if got := w.one(t, "select count(*)::text from user_mailboxes where integration_id in ($1, $2)", added, w.MailboxID); got != "2" {
		t.Errorf("%s rows say who sees the mailbox, want the old one and the new one", got)
	}
}

func TestWithdrawing(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	for _, id := range []string{w.MailboxID, w.ClioID} {
		if w.Withdraw(ctx, w.FirmID, id) {
			t.Error("withdrew what was never given")
		}
		if err := w.connect(t, who, id); err != nil {
			t.Fatal(err)
		}
		access, _ := w.providers.Good()
		if !w.Withdraw(ctx, w.FirmID, id) {
			t.Error("not withdrawn")
		}
		if left, _ := w.providers.Good(); left >= access {
			t.Errorf("%d access tokens still work", left)
		}
		if w.Withdraw(ctx, w.FirmID, id) {
			t.Error("withdrawn twice")
		}
	}
}

// Every table and the log, searched for every code and token that was ever given.
func TestNothingIsKeptInTheClear(t *testing.T) {
	w := newWorld(t)
	who, session := w.mustSignIn(t)
	w.providers.SetLifetime(30 * time.Second)
	for _, id := range []string{w.MailboxID, w.ClioID} {
		if err := w.connect(t, who, id); err != nil {
			t.Fatal(err)
		}
	}
	conns := w.Service.Connectors()
	mailbox, err := conns.Gmail(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	office, err := conns.Clio(ctx, w.FirmID)
	if err != nil {
		t.Fatal(err)
	}
	var errs []string
	use := func() {
		_, err1 := mailbox.Profile(ctx)
		_, err2 := office.Account(ctx)
		if err1 != nil || err2 != nil {
			errs = append(errs, err1.Error(), err2.Error())
		}
	}
	use()
	if w.providers.Renewals() < 2 || len(errs) > 0 {
		t.Fatalf("%d renewals, %v", w.providers.Renewals(), errs)
	}
	w.providers.SetBroken(true)
	use()
	w.providers.SetBroken(false)
	w.providers.RevokeAll()
	use()
	w.Withdraw(ctx, w.FirmID, w.MailboxID)
	_, err = w.FinishSignIn(ctx, "code-x", "x", "x")
	errs = append(errs, err.Error())

	seen := w.log.String() + strings.Join(errs, "\n")
	rows, err := w.DB.Owner.Query(ctx, "select table_name from information_schema.tables where table_schema = 'public' and table_type = 'BASE TABLE'")
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		seen += w.one(t, "select coalesce(string_agg(x::text, ' '), '') from "+pgx.Identifier{table}.Sanitize()+" x")
	}
	for _, secret := range append(w.providers.Issued(), session) {
		hex := w.one(t, "select encode($1::text::bytea, 'hex')", secret)
		if strings.Contains(seen, secret) || strings.Contains(seen, hex) {
			t.Errorf("a %s is in the database, the log or an error", strings.SplitN(secret, "-", 3)[:2])
		}
	}
	if !strings.Contains(seen, "integration.connected") || !strings.Contains(w.log.String(), "not renewed") {
		t.Error("the search did not see the audit log or the program's log")
	}
	// A row copied to another firm's or another integration's row does not open.
	w.exec(t, "update integrations a set status = 'connected', credentials_encrypted = b.credentials_encrypted from integrations b where a.id = $1 and b.id = $2", w.ClioID, w.MailboxID)
	if _, err := conns.Clio(ctx, w.FirmID); err == nil || errors.Is(err, connect.ErrNotConnected) {
		t.Errorf("tokens of another integration were opened: %v", err)
	}
}

func TestSwitchedOff(t *testing.T) {
	w := newWorld(t)
	off := auth.New(auth.Settings{}, w.DB.App, w.Box, w.Clock, w.logger)
	for _, s := range []*auth.Service{nil, off} {
		if s.SignInEnabled() || s.Withdraw(ctx, w.FirmID, w.MailboxID) {
			t.Error("on")
		}
		_, err := s.StartSignIn("/")
		wantCode(t, "starting", err, "not_configured")
		_, err = s.FinishSignIn(ctx, "c", "s", "f")
		wantCode(t, "finishing", err, "not_configured")
		_, err = s.StartConnect(ctx, auth.Who{User: core.User{FirmID: w.FirmID}}, w.MailboxID)
		wantCode(t, "connecting", err, "not_configured")
	}
}

func TestSettingsFromEnv(t *testing.T) {
	names := []string{"LUXORA_WEB_URL", "LUXORA_GOOGLE_CLIENT_ID", "LUXORA_GOOGLE_CLIENT_SECRET", "LUXORA_CLIO_CLIENT_ID", "LUXORA_CLIO_CLIENT_SECRET"}
	for _, c := range []struct {
		name       string
		values     [5]string
		production bool
		ok         bool
	}{
		{"nothing", [5]string{}, true, true},
		{"Google only", [5]string{"https://app.example.com/", "id", "secret"}, true, true},
		{"development", [5]string{"http://localhost:3100", "id", "secret", "id", "secret"}, false, true},
		{"production without HTTPS", [5]string{"http://app.example.com", "id", "secret"}, true, false},
		{"no web address", [5]string{"", "id", "secret"}, false, false},
		{"an address with a path", [5]string{"https://app.example.com/app", "id", "secret"}, false, false},
		{"an id without its secret", [5]string{"https://app.example.com", "id"}, false, false},
		{"a secret without its id", [5]string{"https://app.example.com", "", "", "", "secret"}, false, false},
	} {
		for i, name := range names {
			t.Setenv(name, c.values[i])
		}
		s, err := auth.SettingsFromEnv(c.production)
		if (err == nil) != c.ok || strings.HasSuffix(s.WebURL, "/") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestAddingAFirm(t *testing.T) {
	w := newWorld(t)
	id, err := auth.AddFirm(ctx, w.DB.Owner, auth.NewFirm{Name: " New Law ", AdminName: "Kim Park", AdminEmail: "Kim.Park@new.example", ClioRegion: "eu",
		Mailboxes: []string{"Closings", "General"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.one(t, "select string_agg(concat_ws(' ', provider, name, region, status, is_default), ', ' order by provider, name) from integrations where firm_id = $1", id); got !=
		"clio Clio Manage eu not_connected f, gmail Closings us not_connected t, gmail General us not_connected f" {
		t.Errorf("connections: %s", got)
	}
	w.providers.SetPerson(authfake.Account{Subject: "g-kim", Email: "kim.park@new.example"})
	if who, _ := w.mustSignIn(t); who.FirmID != id || who.Role != core.RoleAdministrator || who.Joined {
		t.Errorf("signed in as %+v, want a new administrator who has not accepted the firm yet", who)
	}
	if err := db.WithFirm(ctx, w.DB.App, id, func(tx pgx.Tx) error {
		firm, err := db.LoadFirm(ctx, tx)
		if firm.Name != "New Law" || firm.SignOffLine != "New Law" || firm.FollowUpTaskRule == "" || firm.CustomFieldNames["dead"] != "DEAD" {
			t.Errorf("firm: %+v", firm)
		}
		return err
	}); err != nil {
		t.Error(err)
	}

	if _, err := auth.AddFirm(ctx, w.DB.Owner, auth.NewFirm{Name: "Again", AdminName: "Kim", AdminEmail: "KIM.PARK@new.example"}); !errors.Is(err, auth.ErrEmailTaken) {
		t.Errorf("the same administrator twice: %v", err)
	}
	if _, err := auth.AddFirm(ctx, w.DB.Owner, auth.NewFirm{AdminEmail: "kim", Timezone: "Mars", ClioRegion: "x"}); err == nil || strings.Count(err.Error(), ";") != 4 {
		t.Errorf("a firm with everything wrong: %v", err)
	}
	if n := w.one(t, "select count(*)::text from firms where name = 'Again'"); n != "0" {
		t.Error("half a firm was left")
	}
}

// A Clio application has only the permissions its maker ticked. One that lacks what the product
// reads is not connected, and the answer says what to do. Lacking only the permission for users
// costs no more than the account's name.
func TestClioWithoutAPermission(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.exec(t, "update integrations set status = 'not_connected', credentials_encrypted = null where id = $1", w.ClioID)

	w.Clio.Forbid("custom_fields", "users")
	var refusal *auth.Refusal
	if err := w.connect(t, who, w.ClioID); !errors.As(err, &refusal) || refusal.Code != "clio_permissions" {
		t.Fatalf("without custom fields: %v", err)
	}
	if got := w.one(t, integration, w.ClioID); !strings.HasPrefix(got, "not_connected|") || !strings.Contains(w.log.String(), "refused=\"Custom Fields\"") {
		t.Errorf("integration %s, log %s", got, w.log.String())
	}

	w.Clio.Forbid("users")
	if err := w.connect(t, who, w.ClioID); err != nil {
		t.Fatalf("without users only: %v", err)
	}
	if got := w.one(t, integration, w.ClioID); !strings.HasPrefix(got, "connected||Clio account|") {
		t.Errorf("integration: %s", got)
	}
}
