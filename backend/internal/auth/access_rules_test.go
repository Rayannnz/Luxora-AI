package auth_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/secrets"
	"luxora/backend/internal/testkit"
)

func (w *world) addMailbox(t *testing.T, name string) string {
	t.Helper()
	return w.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', $2) returning id::text", w.FirmID, name)
}

func (w *world) disconnect(t *testing.T, id string) {
	t.Helper()
	w.exec(t, "update integrations set status = 'not_connected', credentials_encrypted = null, updated_at = clock_timestamp() where id = $1", id)
}

// someoneWaits waits until a transaction in this database waits for another one's lock, or done
// reports true.
func (w *world) someoneWaits(done func() bool) bool {
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		var waiting bool
		if err := w.DB.Owner.QueryRow(ctx, `select exists (select from pg_locks l join pg_stat_activity a using (pid)
			where not l.granted and a.datname = current_database())`).Scan(&waiting); err != nil {
			return false
		}
		if waiting || done() {
			return true
		}
	}
	return false
}

// An address may stand on one card only, also on a card that is disconnected: that card holds
// the mailbox's history.
func TestAMailboxBelongsToOneCard(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	spare := w.addMailbox(t, "Spare")
	w.disconnect(t, w.MailboxID)
	w.exec(t, "update integrations set account_reference = upper(account_reference) where id = $1", w.MailboxID)

	wantCode(t, "the mailbox of a disconnected card", w.connect(t, who, spare), "already_connected")
	if got := w.one(t, integration, spare); got != "not_connected||t|f" {
		t.Errorf("the refused card: %s", got)
	}
	// Its own card takes it back, whatever letters the address was saved in.
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	if n := w.one(t, "select count(*)::text from integrations where provider = 'gmail'"); n != "2" {
		t.Errorf("%s mailbox cards, want no new one", n)
	}

	// Another mailbox cannot take the place of one that only needs reconnecting.
	w.exec(t, "update integrations set account_reference = 'old@firm.example', status = 'needs_reconnecting' where id = $1", w.MailboxID)
	before := w.one(t, integration, w.MailboxID)
	wantCode(t, "another mailbox", w.connect(t, who, w.MailboxID), "wrong_account")
	if after := w.one(t, integration, w.MailboxID); after != before {
		t.Errorf("changed from %s to %s", before, after)
	}
}

// Two administrators connect one mailbox on two cards at the same moment.
func TestOneMailboxOnTwoCardsAtOnce(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.disconnect(t, w.MailboxID)
	w.exec(t, "update integrations set account_reference = null where id = $1", w.MailboxID)
	cards := []string{w.MailboxID, w.addMailbox(t, "Spare")}
	// Both know whose mailbox it is before either saves it.
	var both sync.WaitGroup
	both.Add(2)
	w.Service = w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/profile") {
			both.Done()
			both.Wait()
		}
		next.ServeHTTP(rw, r)
	})
	results := make([]error, 2)
	var group sync.WaitGroup
	for i, id := range cards {
		start, err := w.StartConnect(ctx, who, id)
		if err != nil {
			t.Fatal(err)
		}
		code, state, err := w.providers.Consent(start.URL)
		if err != nil {
			t.Fatal(err)
		}
		group.Go(func() { results[i] = w.FinishConnect(ctx, who, code, state, start.Flow) })
	}
	group.Wait()
	if results[0] == nil {
		slices.Reverse(results)
	}
	wantCode(t, "the second one", results[0], "already_connected")
	if results[1] != nil {
		t.Errorf("the first one: %v", results[1])
	}
	if n := w.one(t, "select count(*)::text from integrations where status = 'connected' and account_reference = $1", testkit.MailboxAddress); n != "1" {
		t.Errorf("the mailbox is connected on %s cards", n)
	}
}

// Another mailbox on a disconnected card gets a card of its own, and the audit log names it.
func TestAnotherMailboxTakesThePlace(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.disconnect(t, w.MailboxID)
	w.exec(t, "update integrations set account_reference = 'old@firm.example' where id = $1", w.MailboxID)
	// The monitor looked a minute ago, without the mailbox.
	w.exec(t, "insert into daily_runs (firm_id, run_date, checked_at) values ($1, '2026-12-21', now())", w.FirmID)
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	// It must not wait a quarter of an hour before it looks with the new connection.
	if n := w.one(t, "select count(*)::text from daily_runs where checked_at is null"); n != "1" {
		t.Error("the monitor was not told to look again after the connection")
	}
	names := w.one(t, "select string_agg(name || '=' || account_reference, ', ' order by name) from integrations where provider = 'gmail'")
	if want := "Closings mailbox=" + testkit.MailboxAddress + ", Closings mailbox (old@firm.example)=old@firm.example"; names != want {
		t.Errorf("cards: %s\nwant %s", names, want)
	}
	name := w.one(t, "select name from users where id = $1", w.AdminID)
	got := w.one(t, `select concat_ws('|', a.actor_name, i.account_reference, a.summary) from audit_events a
		join integrations i on i.id::text = a.resource_id where a.event_type = 'integration.connected'`)
	if want := name + "|" + testkit.MailboxAddress + "|Closings mailbox was connected to " + testkit.MailboxAddress + "."; got != want {
		t.Errorf("audit log: %s\nwant %s", got, want)
	}
}

// Whatever goes wrong between the consent page and the end, the card is as it was, and no
// access is kept.
func TestAConnectionThatFailsChangesNothing(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.disconnect(t, w.MailboxID)
	w.disconnect(t, w.ClioID)
	for _, c := range []struct {
		name, id, want string
		prepare        func()
		address        func(string) string // changes the address of the consent page
	}{
		{name: "Google gives no lasting access", id: w.MailboxID, want: "access_not_granted",
			address: func(a string) string { return strings.Replace(a, "access_type=offline", "access_type=online", 1) }},
		{name: "Gmail fails", id: w.MailboxID, want: "provider_unavailable", prepare: func() { w.Mailbox.SetRevoked(true) }},
		{name: "Clio fails", id: w.ClioID, want: "provider_unavailable", prepare: func() { w.Clio.FailNext(1, 500, 0) }},
		{name: "Clio asks to slow down", id: w.ClioID, want: "provider_unavailable", prepare: func() { w.Clio.FailNext(1, 429, time.Minute) }},
		{name: "Clio may not read notes", id: w.ClioID, want: "clio_permissions", prepare: func() { w.Clio.Forbid("notes") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := w.one(t, integration, c.id)
			start, err := w.StartConnect(ctx, who, c.id)
			if err != nil {
				t.Fatal(err)
			}
			if c.address != nil {
				start.URL = c.address(start.URL)
			}
			code, state, err := w.providers.Consent(start.URL)
			if err != nil {
				t.Fatal(err)
			}
			if c.prepare != nil {
				c.prepare()
			}
			wantCode(t, c.name, w.FinishConnect(ctx, who, code, state, start.Flow), c.want)
			if after := w.one(t, integration, c.id); after != before {
				t.Errorf("changed from %s to %s", before, after)
			}
			w.Mailbox.SetRevoked(false)
			w.Clio.Forbid()
			w.Clio.FailNext(0, 0, 0)
		})
	}
	if n := w.one(t, "select count(*)::text from audit_events where event_type = 'integration.connected'"); n != "0" {
		t.Errorf("the audit log has %s connections", n)
	}

	// The card was removed while the person was at Google's page.
	spare := w.addMailbox(t, "Spare")
	start, err := w.StartConnect(ctx, who, spare)
	if err != nil {
		t.Fatal(err)
	}
	code, state, err := w.providers.Consent(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	w.exec(t, "delete from integrations where id = $1", spare)
	wantCode(t, "a card that is gone", w.FinishConnect(ctx, who, code, state, start.Flow), "not_found")
}

func TestWhatHasNoConnection(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	for _, id := range []string{w.MailboxID, w.ClioID} {
		if err := w.connect(t, who, id); err != nil {
			t.Fatal(err)
		}
	}
	other := w.DB.Firm(t, "Other Law")
	conns := w.Service.Connectors()
	for name, c := range map[string]struct{ firm, id string }{
		"Clio's card":              {w.FirmID, w.ClioID},
		"another firm's mailbox":   {other, w.MailboxID},
		"a card that is not there": {w.FirmID, "00000000-0000-4000-8000-000000000000"},
	} {
		if client, err := conns.Gmail(ctx, c.firm, c.id); !errors.Is(err, connect.ErrNotConnected) || client != nil {
			t.Errorf("%s: %v, %v", name, client, err)
		}
	}
	// Another firm cannot withdraw it either.
	access, refresh := w.providers.Good()
	if w.Withdraw(ctx, other, w.MailboxID) {
		t.Error("another firm withdrew the access")
	}
	if a, r := w.providers.Good(); a != access || r != refresh {
		t.Errorf("%d and %d tokens are left of %d and %d", a, r, access, refresh)
	}
}

// Google ends the whole grant. Clio ends only the access token in use (SECURITY.md, section 11).
func TestWhatWithdrawingEnds(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	for _, c := range []struct {
		name, id string
		lasting  int // the refresh tokens that still work afterwards
	}{{"Google", w.MailboxID, 0}, {"Clio", w.ClioID, 1}} {
		w.providers.RevokeAll()
		if err := w.connect(t, who, c.id); err != nil {
			t.Fatal(err)
		}
		if !w.Withdraw(ctx, w.FirmID, c.id) {
			t.Errorf("%s: not withdrawn", c.name)
		}
		if access, refresh := w.providers.Good(); access != 0 || refresh != c.lasting {
			t.Errorf("%s: %d access and %d refresh tokens still work, want 0 and %d", c.name, access, refresh, c.lasting)
		}
	}
	// No answer is not a confirmation.
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}
	w.providers.SetBroken(true)
	if w.Withdraw(ctx, w.FirmID, w.MailboxID) {
		t.Error("Google failed, and the access was called withdrawn")
	}
	settings := w.settings
	settings.Endpoints.GoogleRevoke = "http://127.0.0.1:1/revoke"
	if auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger).Withdraw(ctx, w.FirmID, w.MailboxID) {
		t.Error("Google did not answer, and the access was called withdrawn")
	}
}

// expiring connects a card with an access token that has to be renewed at its next use. The
// tokens given after that last an hour.
func (w *world) expiring(t *testing.T, who auth.Who, id string) {
	t.Helper()
	w.providers.SetLifetime(30 * time.Second)
	if err := w.connect(t, who, id); err != nil {
		t.Fatal(err)
	}
	w.providers.SetLifetime(time.Hour)
}

func isRenewal(r *http.Request) bool {
	return r.URL.Path == "/google/token" && r.PostFormValue("grant_type") == "refresh_token"
}

// The API and the worker need the same mailbox at the same moment. One of them renews.
func TestTwoProgramsRenewOnce(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.expiring(t, who, w.MailboxID)
	var mu sync.Mutex
	asked := 0
	slow := func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if isRenewal(r) {
			mu.Lock()
			asked++
			mu.Unlock()
			// Answer when the other program has come to the same point.
			w.someoneWaits(func() bool { mu.Lock(); defer mu.Unlock(); return asked > 1 })
		}
		next.ServeHTTP(rw, r)
	}
	var group sync.WaitGroup
	for _, program := range []*auth.Service{w.through(t, slow), w.through(t, slow)} {
		mailbox, err := program.Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
		if err != nil {
			t.Fatal(err)
		}
		group.Go(func() {
			if profile, err := mailbox.Profile(ctx); err != nil || profile.Address != testkit.MailboxAddress {
				t.Errorf("%q, %v", profile.Address, err)
			}
		})
	}
	group.Wait()
	if n := w.providers.Renewals(); n != 1 {
		t.Errorf("renewed %d times", n)
	}
}

// An administrator disconnects while a worker is renewing the access. The access stays erased.
func TestDisconnectingDuringARenewal(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.expiring(t, who, w.MailboxID)
	var disconnected sync.WaitGroup
	var problem error
	service := w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if isRenewal(r) {
			done := make(chan struct{})
			disconnected.Go(func() {
				defer close(done)
				_, problem = w.DB.Owner.Exec(ctx, "update integrations set status = 'not_connected', credentials_encrypted = null where id = $1", w.MailboxID)
			})
			w.someoneWaits(func() bool {
				select {
				case <-done:
					return true
				default:
					return false
				}
			})
		}
		next.ServeHTTP(rw, r)
	})
	mailbox, err := service.Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mailbox.Profile(ctx) // either outcome is right: it was asked before the disconnect
	disconnected.Wait()
	if problem != nil || w.providers.Renewals() != 1 {
		t.Fatalf("disconnecting: %v, %d renewals", problem, w.providers.Renewals())
	}
	if got := w.one(t, "select status || ' ' || (credentials_encrypted is null) from integrations where id = $1", w.MailboxID); got != "not_connected true" {
		t.Errorf("status and no saved access: %s", got)
	}
}

// A worker that opened the mailbox before it was disconnected cannot renew its way back in.
func TestAWorkerHoldsADisconnectedMailbox(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.expiring(t, who, w.MailboxID)
	mailbox, err := w.Service.Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	w.disconnect(t, w.MailboxID)
	if _, err := mailbox.Profile(ctx); !errors.Is(err, gmail.ErrNeedsReconnect) {
		t.Errorf("the worker's mailbox: %v", err)
	}
	if n := w.providers.Renewals(); n != 0 {
		t.Errorf("renewed %d times after the disconnect", n)
	}
	if got := w.one(t, integration, w.MailboxID); !strings.HasPrefix(got, "not_connected||"+testkit.MailboxAddress+"|t|") {
		t.Errorf("integration: %s", got)
	}
}

// Google may replace the refresh token when it renews. The new one is then the one that is kept.
func TestAReplacedRefreshTokenIsKept(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	w.expiring(t, who, w.MailboxID)
	var withdrawn string
	service := w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		switch {
		case isRenewal(r):
			reply(rw, 200, map[string]any{"access_token": "access-2", "refresh_token": "refresh-2", "token_type": "Bearer", "expires_in": 3600})
		case r.URL.Path == "/google/revoke":
			withdrawn = r.PostFormValue("token")
		default:
			next.ServeHTTP(rw, r)
		}
	})
	mailbox, err := service.Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mailbox.Profile(ctx) // the stand-in does not know the new access token; the renewal is what counts
	if !service.Withdraw(ctx, w.FirmID, w.MailboxID) || withdrawn != "refresh-2" {
		t.Errorf("the saved token is %q, want the replacement", withdrawn)
	}
}

// A renewal that fails for any other reason than a withdrawal is an outage: asking the
// administrator to reconnect would not help.
func TestARenewalThatFailsIsNotAWithdrawal(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	for _, id := range []string{w.MailboxID, w.ClioID} {
		w.expiring(t, who, id)
	}
	for _, c := range []struct {
		name      string
		status    int
		code      string
		reconnect bool
	}{
		{"withdrawn", 400, "invalid_grant", true},
		{"our own secret is wrong", 401, "invalid_client", false},
		{"down", 503, "", false},
		{"busy", 429, "slow_down", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			conns := w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
				if strings.HasSuffix(r.URL.Path, "/token") {
					reply(rw, c.status, map[string]string{"error": c.code})
					return
				}
				next.ServeHTTP(rw, r)
			}).Connectors()
			mailbox, err := conns.Gmail(ctx, w.FirmID, w.MailboxID)
			if err != nil {
				t.Fatal(err)
			}
			office, err := conns.Clio(ctx, w.FirmID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mailbox.Profile(ctx); err == nil || errors.Is(err, gmail.ErrNeedsReconnect) != c.reconnect {
				t.Errorf("Gmail: %v", err)
			}
			if _, err := office.Account(ctx); err == nil || errors.Is(err, clio.ErrNeedsReconnect) != c.reconnect {
				t.Errorf("Clio: %v", err)
			}
		})
	}
	// Nothing was lost: with the provider back, the saved access still works.
	mailbox, err := w.Service.Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mailbox.Profile(context.Background()); err != nil {
		t.Errorf("after the outage: %v", err)
	}
}

// With another LUXORA_SECRET_KEY nothing that was saved or started opens, and that is an error,
// not "nothing is connected" (SECURITY.md, section 4).
func TestAnotherInstallationKey(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	for _, id := range []string{w.MailboxID, w.ClioID} {
		if err := w.connect(t, who, id); err != nil {
			t.Fatal(err)
		}
	}
	start, err := w.StartSignIn("/")
	if err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New([]byte("another key, also of 32 bytes...")[:32])
	if err != nil {
		t.Fatal(err)
	}
	changed := auth.New(w.settings, w.DB.App, box, w.Clock, w.logger)
	_, err = changed.Connectors().Gmail(ctx, w.FirmID, w.MailboxID)
	_, err2 := changed.Connectors().Clio(ctx, w.FirmID)
	for _, err := range []error{err, err2} {
		if err == nil || errors.Is(err, connect.ErrNotConnected) {
			t.Errorf("saved access: %v", err)
		}
	}
	if changed.Withdraw(ctx, w.FirmID, w.MailboxID) {
		t.Error("withdrew access it cannot read")
	}
	code, state, _ := w.providers.Consent(start.URL)
	_, err = changed.FinishSignIn(ctx, code, state, start.Flow)
	wantCode(t, "a flow sealed with the old key", err, "expired")
}
