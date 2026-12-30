package auth_test

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/db"
	"luxora/backend/internal/testkit"
)

const secret = "correct horse battery"

// setPassword is what an administrator does on the Users screen.
func (w *world) setPassword(t *testing.T, userID, password string) {
	t.Helper()
	if problem := auth.CheckPassword(password); problem != "" {
		t.Fatal(problem)
	}
	err := db.WithFirm(ctx, w.DB.App, w.FirmID, func(tx pgx.Tx) error { return auth.SetPassword(ctx, tx, userID, password) })
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) withPassword(email, password string) error {
	_, err := w.SignInWithPassword(ctx, email, password, "/dashboard")
	return err
}

func TestWhoMaySignInWithAPassword(t *testing.T) {
	w := newWorld(t)
	// Nobody has a password until an administrator sets one.
	wantCode(t, "before any password", w.withPassword(testkit.StaffEmail, secret), "wrong_password")

	w.setPassword(t, w.StaffID, secret)
	in, err := w.SignInWithPassword(ctx, strings.ToUpper(testkit.StaffEmail), secret, "/dashboard/review?x=1")
	if err != nil || in.To != "/dashboard/review?x=1" || in.MaxAgeSeconds != 7*24*3600 {
		t.Fatalf("%v, to %q for %d seconds", err, in.To, in.MaxAgeSeconds)
	}
	who, found, err := w.UseSession(ctx, in.Token)
	if err != nil || !found || who.ID != w.StaffID || who.FirmID != w.FirmID {
		t.Errorf("signed in as %+v, %t, %v", who, found, err)
	}
	if got := w.one(t, `select (last_sign_in_at = $2)::text || ' ' || coalesce(google_subject, 'no Google account')
		from users where id = $1`, w.StaffID, w.Clock.Now()); got != "true no Google account" {
		t.Errorf("user: %s", got)
	}
	if got := w.one(t, "select summary from audit_events where event_type = 'user.signed_in' and actor_id = $1", w.StaffID); got != "Signed in with a password." {
		t.Errorf("audit: %s", got)
	}
	if hash := w.one(t, "select password_hash from users where id = $1", w.StaffID); !strings.HasPrefix(hash, "$2") || strings.Contains(hash, secret) {
		t.Errorf("stored: %s", hash)
	}

	// Every refusal is the same answer, so that it tells a stranger nothing.
	before := w.one(t, "select count(*)::text from sessions")
	var words string
	for name, try := range map[string][2]string{
		"a wrong password":          {testkit.StaffEmail, "not the password"},
		"an unknown address":        {"nobody@firm.example", secret},
		"a person without one":      {testkit.AdminEmail, secret},
		"no password":               {testkit.StaffEmail, ""},
		"no address":                {"", secret},
		"a password bcrypt cuts":    {testkit.StaffEmail, secret + strings.Repeat("x", 73)},
		"a letter that looks alike": {strings.Replace(testkit.StaffEmail, "a", "\u0430", 1), secret},
		"an address with a NUL":     {testkit.StaffEmail + "\x00", secret},
	} {
		err := w.withPassword(try[0], try[1])
		wantCode(t, name, err, "wrong_password")
		if words == "" {
			words = err.(*auth.Refusal).Message
		}
		if refused, ok := err.(*auth.Refusal); ok && refused.Message != words {
			t.Errorf("%s is answered in other words: %s", name, refused.Message)
		}
	}
	_, err = w.SignInWithPassword(ctx, testkit.StaffEmail, secret, "//evil.example")
	wantCode(t, "another site", err, "invalid_destination")

	// A removed person's password is worth nothing.
	w.exec(t, "update users set role = 'none', removed_at = now() where id = $1", w.StaffID)
	wantCode(t, "a removed user", w.withPassword(testkit.StaffEmail, secret), "wrong_password")
	if after := w.one(t, "select count(*)::text from sessions"); after != before {
		t.Errorf("%s sessions, want %s", after, before)
	}

	// Where sign-in is off no session is read, so none is made.
	for _, s := range []*auth.Service{nil, auth.New(auth.Settings{}, w.DB.App, w.Box, w.Clock, w.logger)} {
		_, err := s.SignInWithPassword(ctx, testkit.StaffEmail, secret, "/dashboard")
		wantCode(t, "switched off", err, "not_configured")
	}

	if strings.Contains(w.log.String(), secret) || w.one(t, "select count(*)::text from audit_events where summary like '%' || $1 || '%'", secret) != "0" {
		t.Error("the password is in the log or in the audit log")
	}
}

func TestFiveWrongPasswordsLockAnAddress(t *testing.T) {
	w := newWorld(t)
	w.setPassword(t, w.StaffID, secret)
	w.setPassword(t, w.AdminID, secret+" too")
	wrong := func(times int) {
		t.Helper()
		for range times {
			wantCode(t, "a wrong password", w.withPassword(testkit.StaffEmail, "not the password"), "wrong_password")
		}
	}
	state := func() string {
		return w.one(t, "select failed_sign_ins::text || ' ' || coalesce((locked_until - $2::timestamptz)::text, 'open') from users where id = $1", w.StaffID, w.Clock.Now())
	}

	// Four wrong ones and then the right one: the count starts again.
	wrong(auth.WrongLimit - 1)
	if err := w.withPassword(testkit.StaffEmail, secret); err != nil || state() != "0 open" {
		t.Fatalf("after four wrong ones: %v, %s", err, state())
	}

	wrong(auth.WrongLimit)
	if got := state(); got != "0 00:15:00" {
		t.Fatalf("after five wrong ones: %s", got)
	}
	// Locked means the right password is refused too, and a try does not make the lock longer.
	wantCode(t, "the right password while locked", w.withPassword(testkit.StaffEmail, secret), "wrong_password")
	wrong(auth.WrongLimit)
	if got := state(); got != "0 00:15:00" {
		t.Errorf("tries while locked changed it: %s", got)
	}
	if n := w.one(t, "select count(*)::text from audit_events where event_type = 'user.sign_in_refused' and resource_id = $1 and summary like '%locked for 15 minutes%'", w.StaffID); n != "1" {
		t.Errorf("%s audit lines about the lock, want 1", n)
	}
	// It is that address only.
	if err := w.withPassword(testkit.AdminEmail, secret+" too"); err != nil {
		t.Errorf("another person meanwhile: %v", err)
	}

	w.Clock.Advance(auth.LockFor - time.Second)
	wantCode(t, "a second before the end", w.withPassword(testkit.StaffEmail, secret), "wrong_password")
	w.Clock.Advance(time.Second)
	if err := w.withPassword(testkit.StaffEmail, secret); err != nil {
		t.Errorf("after 15 minutes: %v", err)
	}

	// An administrator's new password lifts a lock at once, and the old one is gone.
	wrong(auth.WrongLimit)
	w.setPassword(t, w.StaffID, "a brand new password")
	if err := w.withPassword(testkit.StaffEmail, "a brand new password"); err != nil || state() != "0 open" {
		t.Errorf("after a new password: %v, %s", err, state())
	}
	wantCode(t, "the old password", w.withPassword(testkit.StaffEmail, secret), "wrong_password")
}

func TestChangingOnesOwnPassword(t *testing.T) {
	w := newWorld(t)
	w.setPassword(t, w.StaffID, secret)
	here, err := w.SignInWithPassword(ctx, testkit.StaffEmail, secret, "/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, _ := w.SignInWithPassword(ctx, testkit.StaffEmail, secret, "/dashboard")
	who, _, _ := w.UseSession(ctx, here.Token)
	change := func(current, next string) (changed bool) {
		t.Helper()
		err := db.WithFirm(ctx, w.DB.App, w.FirmID, func(tx pgx.Tx) (err error) {
			changed, err = auth.ChangePassword(ctx, tx, w.Clock, who, current, next)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return changed
	}

	// Not knowing the current one changes nothing, and is a wrong try like one at sign-in.
	if change("not the password", "a brand new password") {
		t.Fatal("changed without the current password")
	}
	if got := w.one(t, "select failed_sign_ins::text from users where id = $1", w.StaffID); got != "1" {
		t.Errorf("%s wrong tries counted, want 1", got)
	}
	if err := w.withPassword(testkit.StaffEmail, secret); err != nil {
		t.Errorf("the password still works: %v", err)
	}

	if !change(secret, "a brand new password") {
		t.Fatal("not changed")
	}
	wantCode(t, "the old password", w.withPassword(testkit.StaffEmail, secret), "wrong_password")
	if err := w.withPassword(testkit.StaffEmail, "a brand new password"); err != nil {
		t.Errorf("the new password: %v", err)
	}
	// This browser stays signed in. Every other one is out.
	if _, found, _ := w.UseSession(ctx, here.Token); !found {
		t.Error("the session that changed it has ended")
	}
	if _, found, _ := w.UseSession(ctx, elsewhere.Token); found {
		t.Error("another session lives on")
	}
	if got := w.one(t, "select summary from audit_events where event_type = 'user.password_changed'"); got != who.Name+" changed their own password." {
		t.Errorf("audit: %s", got)
	}
	if n := w.one(t, "select count(*)::text from audit_events where summary like '%' || $1 || '%' or summary like '%brand new%'", secret); n != "0" || strings.Contains(w.log.String(), "brand new") {
		t.Error("a password is in the log or in the audit log")
	}

	// A person without a password has none to change.
	admin, _ := w.mustSignIn(t)
	err = db.WithFirm(ctx, w.DB.App, w.FirmID, func(tx pgx.Tx) error {
		changed, err := auth.ChangePassword(ctx, tx, w.Clock, admin, "", "a brand new password")
		if changed {
			t.Error("a password was set without one before")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWhichPasswordsAreAccepted(t *testing.T) {
	for password, ok := range map[string]bool{
		"":                      false,
		"123456789":             false,
		"1234567890":            true,
		strings.Repeat("a", 72): true,
		strings.Repeat("a", 73): false,
	} {
		if problem := auth.CheckPassword(password); (problem == "") != ok {
			t.Errorf("%d characters: %q", len(password), problem)
		}
	}
}
