package api

import (
	"encoding/json"
	"strings"
	"testing"

	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/testkit"
)

// Signing in, passwords and connecting fail closed like the rest: whichever statement the database
// refuses, nobody gets a session, no password and no access is half saved, and nothing says
// "wrong password" or "signed out" that is not so.

func TestSigningInIsWholeOrNotAtAll(t *testing.T) {
	const theirs = "a long password"
	o := newOffice(t)
	admin := o.signIn(t, testkit.AdminEmail)
	o.send(t, 204, "", admin, "PUT", "/v1/users/"+o.StaffID+"/password", password(theirs))
	o.providers.SetPerson(authfake.Account{Subject: "g-staff", Email: testkit.StaffEmail})
	findUser, session, record := deniedFunction("auth_find_user(text)"), denied("insert", "sessions", ""), denied("insert", "audit_events", "")
	sessions := func(want string) {
		t.Helper()
		if n := o.one(t, "select count(*)::text from sessions where user_id = $1", o.StaffID); n != want {
			t.Errorf("%s sessions, want %s", n, want)
		}
	}

	// With Google. An answer of Google's counts once, so every try begins anew.
	google := func(status int, part string) string {
		start := o.send(t, 200, "", "", "POST", "/v1/sign-in/start", `{"to":"/dashboard"}`)
		return o.send(t, status, part, "", "POST", "/v1/sign-in/finish", o.answerOf(t, start))
	}
	for _, f := range []fault{findUser, denied("update", "users", "google_subject"), session, record} {
		o.undone(t, f, "sign-in/finish", google)
	}
	sessions("0")
	google(200, `"token"`)
	sessions("1")

	// With a password. A right password that could not be checked is not a wrong one.
	with := func(p string) func(int, string) string {
		body, _ := json.Marshal(map[string]string{"email": testkit.StaffEmail, "password": p, "to": "/dashboard"})
		return func(status int, part string) string {
			return o.send(t, status, part, "", "POST", "/v1/sign-in/password", string(body))
		}
	}
	for _, f := range []fault{findUser, denied("select", "users", "password_hash"), denied("update", "users", "failed_sign_ins"),
		denied("update", "users", "last_sign_in_at"), session, record} {
		o.undone(t, f, "sign-in/password", with(theirs))
	}
	sessions("1")
	// A wrong one that cannot be counted is an error: a try that costs nothing could be made for ever.
	o.undone(t, denied("update", "users", "failed_sign_ins"), "sign-in/password", with("not the password"))
	with(theirs)(200, `"token"`)
	sessions("2")
}

func TestASessionThatCannotBeReadIsNotTheEndOfIt(t *testing.T) {
	o := newOffice(t)
	staff := o.signIn(t, testkit.StaffEmail)
	lookUp := deniedFunction("auth_use_session(bytea, timestamptz, integer)")
	// 401 would send the person to the sign-in page, although they are signed in.
	for _, c := range [][2]string{{"GET", "/v1/me"}, {"GET", "/v1/review-items"}, {"POST", "/v1/sign-out"}} {
		o.undone(t, lookUp, c[1], func(status int, part string) string { return o.send(t, status, part, staff, c[0], c[1], "") })
	}
	// A sign-out that did not happen is not reported as one: the token would still work.
	signOut := func(status int, part string) string {
		return o.send(t, status, part, staff, "POST", "/v1/sign-out", "")
	}
	o.undone(t, denied("delete", "sessions", ""), "sign-out", signOut)
	o.send(t, 200, "", staff, "GET", "/v1/me", "")
	signOut(204, "")
	o.send(t, 401, "", staff, "GET", "/v1/me", "")
}

func TestAPasswordIsSavedWholeOrNotAtAll(t *testing.T) {
	const first, second = "the first password", "the second password"
	o := newOffice(t)
	admin := o.signIn(t, testkit.AdminEmail)
	hash, ends, record := denied("update", "users", "password_hash"), denied("delete", "sessions", ""), denied("insert", "audit_events", "")

	// An administrator gives one. A new password that left the old sessions alive would not shut
	// out whoever has the old one.
	staff := o.signIn(t, testkit.StaffEmail)
	give := func(status int, part string) string {
		return o.send(t, status, part, admin, "PUT", "/v1/users/"+o.StaffID+"/password", password(first))
	}
	for _, f := range []fault{denied("select", "users", "name"), hash, ends, record} {
		o.undone(t, f, "users/{id}/password", give)
	}
	o.send(t, 200, `"hasPassword":false`, staff, "GET", "/v1/me", "")
	give(204, "")
	o.send(t, 401, "", staff, "GET", "/v1/me", "")

	// The person changes it.
	staff = o.withPassword(t, testkit.StaffEmail, first)
	change := func(status int, part string) string {
		return o.send(t, status, part, staff, "PUT", "/v1/me/password", `{"current":"`+first+`","password":"`+second+`"}`)
	}
	for _, f := range []fault{denied("select", "users", "locked_until"), hash, ends, record} {
		o.undone(t, f, "me/password", change)
	}
	o.withPassword(t, testkit.StaffEmail, first)
	change(204, "")
	o.withPassword(t, testkit.StaffEmail, second)
}

func TestAFirmIsAcceptedWholeOrNotAtAll(t *testing.T) {
	o := newOffice(t)
	o.exec(t, "update users set joined_at = null where id = $1", o.StaffID)
	staff := o.signIn(t, testkit.StaffEmail)
	accept := func(status int, part string) string {
		return o.send(t, status, part, staff, "POST", "/v1/me/accept-firm", "")
	}
	for _, f := range []fault{denied("select", "users", "joined_at"), denied("update", "users", "joined_at"), denied("insert", "audit_events", "")} {
		o.undone(t, f, "accept-firm", accept)
		o.send(t, 403, `"confirm_firm"`, staff, "GET", "/v1/review-items", "")
	}
	accept(204, "")
	o.send(t, 200, "", staff, "GET", "/v1/review-items", "")
}

// The access that Google gave is saved with its record, or it is not kept. The person can connect
// again, and the card says what it said before.
func TestAnAccountIsConnectedWholeOrNotAtAll(t *testing.T) {
	o := newOffice(t)
	admin := o.signIn(t, testkit.AdminEmail)
	o.providers.SetPerson(authfake.Account{Subject: "x", Email: testkit.MailboxAddress})
	o.exec(t, "insert into daily_runs (firm_id, run_date, checked_at) values ($1, '2026-12-23', now())", o.FirmID)
	o.exec(t, "update integrations set status = 'needs_reconnecting', status_note = 'Reconnect.' where id = $1", o.MailboxID)
	path := "/v1/connections/" + o.MailboxID + "/authorize"
	begin := func(status int, part string) string {
		return o.send(t, status, part, admin, "POST", path, "")
	}
	which := denied("select", "integrations", "region")
	o.undone(t, which, "authorize", begin)
	var answer string
	finish := func(status int, part string) string {
		return o.send(t, status, part, admin, "POST", "/v1/connections/finish", answer)
	}
	for _, f := range []fault{which, noLock, denied("select", "integrations", "account_reference"), denied("update", "integrations", "credentials_encrypted"),
		noLookSoon, denied("insert", "audit_events", "")} {
		answer = o.answerOf(t, begin(200, ""))
		o.undone(t, f, "connections/finish", finish)
	}
	answer = o.answerOf(t, begin(200, ""))
	finish(204, "")
	if got := o.one(t, "select status || ' ' || (credentials_encrypted is not null) from integrations where id = $1", o.MailboxID); got != "connected true" {
		t.Errorf("after the connection that was accepted: %s", got)
	}
}

// Whoever tries addresses and passwords learns nothing: not which addresses exist, not who has a
// password, not who is locked, not who was removed.
func TestARefusedPasswordDoesNotSayWhy(t *testing.T) {
	const right = "a long password"
	o := newOffice(t)
	admin := o.signIn(t, testkit.AdminEmail)
	o.send(t, 204, "", admin, "PUT", "/v1/users/"+o.StaffID+"/password", password(right))
	try := func(email, p string) string {
		body, _ := json.Marshal(map[string]string{"email": email, "password": p, "to": "/dashboard"})
		return o.send(t, 403, `"wrong_password"`, "", "POST", "/v1/sign-in/password", string(body))
	}
	answers := map[string]string{
		"an unknown address":        try("nobody@nowhere.example", right),
		"no address":                try("", ""),
		"a person without one":      try(testkit.AdminEmail, right),
		"longer than any password":  try(testkit.StaffEmail, right+strings.Repeat("x", 80)),
		"the fifth wrong one":       "",
		"the right one, but locked": "",
		"a removed person":          "",
	}
	wrong := try(testkit.StaffEmail, "not the password")
	for range 4 {
		answers["the fifth wrong one"] = try(testkit.StaffEmail, "not the password")
	}
	answers["the right one, but locked"] = try(testkit.StaffEmail, right)
	o.send(t, 204, "", admin, "DELETE", "/v1/users/"+o.StaffID, "")
	answers["a removed person"] = try(testkit.StaffEmail, right)
	for name, answer := range answers {
		if answer != wrong {
			t.Errorf("%s: %s, a wrong password: %s", name, answer, wrong)
		}
	}
	if n := o.one(t, "select count(*)::text from sessions where user_id = $1", o.StaffID); n != "0" {
		t.Errorf("%s sessions", n)
	}
}
