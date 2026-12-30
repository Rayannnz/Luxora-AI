package api

import (
	"encoding/json"
	"strings"
	"testing"

	"luxora/backend/contract"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/testkit"
)

// withPassword signs in with an address and its password, and returns the session token.
func (o *officeSite) withPassword(t *testing.T, email, password string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "password": password, "to": "/dashboard"})
	in := o.send(t, 200, `"token"`, "", "POST", "/v1/sign-in/password", string(body))
	if err := contract.SameShape([]byte(in), "session.json"); err != nil {
		t.Fatal(err)
	}
	var session auth.SignedIn
	if err := json.Unmarshal([]byte(in), &session); err != nil {
		t.Fatal(err)
	}
	return session.Token
}

func password(p string) string {
	body, _ := json.Marshal(map[string]string{"password": p})
	return string(body)
}

func TestPasswordsThroughTheAPI(t *testing.T) {
	const first, second, third = "the first password", "the second password", "the third password"
	o := newOffice(t)
	admin := o.signIn(t, testkit.AdminEmail)
	theirs := "/v1/users/" + o.StaffID + "/password"
	try := func(p string) string {
		body, _ := json.Marshal(map[string]string{"email": testkit.StaffEmail, "password": p, "to": "/dashboard"})
		return string(body)
	}

	// Nobody has a password until an administrator gives one.
	o.send(t, 403, `"wrong_password"`, "", "POST", "/v1/sign-in/password", try(first))
	if users := o.send(t, 200, "", admin, "GET", "/v1/users", ""); strings.Contains(users, `"hasPassword":true`) {
		t.Errorf("someone has a password already: %s", users)
	}
	for _, bad := range []string{"", "too short", strings.Repeat("a", 73)} {
		o.send(t, 422, `"password":"Use 10 to 72 characters."`, admin, "PUT", theirs, password(bad))
	}
	o.send(t, 204, "", admin, "PUT", theirs, password(first))
	users := o.send(t, 200, `"hasPassword":true`, admin, "GET", "/v1/users", "")
	if err := contract.SameShape([]byte(users), "users.json"); err != nil {
		t.Error(err)
	}

	staff := o.withPassword(t, testkit.StaffEmail, first)
	me := o.send(t, 200, `"hasPassword":true`, staff, "GET", "/v1/me", "")
	if err := contract.SameShape([]byte(me), "me.json"); err != nil || !strings.Contains(me, testkit.StaffEmail) {
		t.Errorf("me: %v %s", err, me)
	}
	o.send(t, 200, `"hasPassword":false`, admin, "GET", "/v1/me", "")
	o.send(t, 422, `"invalid_destination"`, "", "POST", "/v1/sign-in/password",
		`{"email":"`+testkit.StaffEmail+`","password":"`+first+`","to":"https://evil.example"}`)
	// Staff give nobody a password.
	o.send(t, 403, `"administrators_only"`, staff, "PUT", "/v1/users/"+o.AdminID+"/password", password(second))

	// A person changes their own, and proves with the current one that it is them.
	elsewhere := o.withPassword(t, testkit.StaffEmail, first)
	change := func(current, next string) string {
		body, _ := json.Marshal(map[string]string{"current": current, "password": next})
		return string(body)
	}
	o.send(t, 422, `"current"`, staff, "PUT", "/v1/me/password", change("not the password", second))
	o.send(t, 422, `"password"`, staff, "PUT", "/v1/me/password", change(first, "too short"))
	if got := o.one(t, "select failed_sign_ins::text from users where id = $1", o.StaffID); got != "1" {
		t.Errorf("%s wrong tries counted, want the one wrong current password", got)
	}
	o.send(t, 204, "", staff, "PUT", "/v1/me/password", change(first, second))
	o.send(t, 200, "", staff, "GET", "/v1/me", "")
	o.send(t, 401, "", elsewhere, "GET", "/v1/me", "")
	o.send(t, 403, `"wrong_password"`, "", "POST", "/v1/sign-in/password", try(first))
	// Someone who signs in with Google only has no password to change.
	o.send(t, 422, `"current"`, admin, "PUT", "/v1/me/password", change("", second))

	// An administrator's new password signs the person out everywhere. Their own leaves them in.
	o.send(t, 204, "", admin, "PUT", theirs, password(third))
	o.send(t, 401, "", staff, "GET", "/v1/me", "")
	o.withPassword(t, testkit.StaffEmail, third)
	o.send(t, 204, "", admin, "PUT", "/v1/users/"+o.AdminID+"/password", password(first))
	o.send(t, 200, `"hasPassword":true`, admin, "GET", "/v1/me", "")

	// Five wrong passwords lock the address, also for the right one.
	for range auth.WrongLimit {
		o.send(t, 403, `"wrong_password"`, "", "POST", "/v1/sign-in/password", try("not the password"))
	}
	o.send(t, 403, `"wrong_password"`, "", "POST", "/v1/sign-in/password", try(third))
	o.Clock.Advance(auth.LockFor)
	o.withPassword(t, testkit.StaffEmail, third)

	// What was written down names people and never a password.
	audit := o.one(t, `select string_agg(event_type || ': ' || summary, ' | ' order by created_at, id) from audit_events
		where event_type like 'user.password%' or summary like '%password%'`)
	for _, line := range []string{"user.password_set: A password was set for " + testkit.StaffEmail + ", who was signed out.",
		"user.password_changed: " + testkit.StaffEmail + " changed their own password.",
		"user.password_set: " + testkit.AdminEmail + " set a password for themselves.",
		"user.sign_in_refused: The password of " + testkit.StaffEmail + " is locked for 15 minutes, after 5 wrong passwords in a row."} {
		if !strings.Contains(audit, line) {
			t.Errorf("the audit log lacks %q in: %s", line, audit)
		}
	}
	for _, p := range []string{first, second, third, "not the password"} {
		if strings.Contains(audit, p) || strings.Contains(o.log.String(), p) {
			t.Errorf("the password %q was written down", p)
		}
	}
}

// A firm's administrator can add anyone's address, and can give it a password. That password
// proves nobody's address: the administrator can sign in with it and answer "Is this your firm?"
// in the person's place. The answer must not count for the person themselves.
func TestAPasswordDoesNotAcceptAFirmForTheAddressesOwner(t *testing.T) {
	const bob, theirs = "bob@firm-a.example", "a password they chose for him"
	o := newOffice(t)
	firmB := o.signIn(t, otherAdmin)
	o.send(t, 204, "", firmB, "POST", "/v1/users", `{"name":"Bob","email":"`+bob+`","role":"administrator"}`)
	bobID := o.one(t, "select id::text from users where email = $1 and role <> 'none'", bob)
	o.send(t, 204, "", firmB, "PUT", "/v1/users/"+bobID+"/password", password(theirs))
	asked, not := `"mustConfirmFirm":true`, `"mustConfirmFirm":false`

	// Someone who was given a password and has no Google account here accepts with it. That is
	// how such a person joins at all.
	asBob := o.withPassword(t, bob, theirs)
	o.send(t, 200, asked, asBob, "GET", "/v1/me", "")
	o.send(t, 403, `"confirm_firm"`, asBob, "GET", "/v1/users", "")
	o.send(t, 204, "", asBob, "POST", "/v1/me/accept-firm", "")
	o.send(t, 200, not, asBob, "GET", "/v1/me", "")
	o.send(t, 200, "", asBob, "GET", "/v1/users", "")

	// Bob himself proves the address with Google, and is asked all the same: it was not his answer.
	himself := o.signIn(t, bob)
	o.send(t, 200, asked+`,"addedBy":"`+otherAdmin+`"`, himself, "GET", "/v1/me", "")
	o.send(t, 403, `"confirm_firm"`, himself, "GET", "/v1/users", "")
	// From now on nobody with the password answers for him, however often they try.
	for range 3 {
		o.send(t, 409, `"confirm_with_google"`, asBob, "POST", "/v1/me/accept-firm", "")
		o.send(t, 409, `"confirm_with_google"`, o.withPassword(t, bob, theirs), "POST", "/v1/me/accept-firm", "")
	}
	o.send(t, 200, asked, himself, "GET", "/v1/me", "")
	o.send(t, 403, `"confirm_firm"`, asBob, "GET", "/v1/users", "")
	// Leaving is not accepting. Signing in with Google again asks again.
	o.send(t, 204, "", himself, "POST", "/v1/sign-out", "")
	himself = o.signIn(t, bob)
	o.send(t, 200, asked, himself, "GET", "/v1/me", "")

	// His own answer holds, for later sign-ins with Google and with the password.
	o.send(t, 204, "", himself, "POST", "/v1/me/accept-firm", "")
	o.send(t, 200, not, himself, "GET", "/v1/me", "")
	o.send(t, 200, not, o.signIn(t, bob), "GET", "/v1/me", "")
	o.send(t, 200, not, o.withPassword(t, bob, theirs), "GET", "/v1/me", "")
	if n := o.one(t, "select count(*)::text from audit_events where event_type = 'user.joined' and resource_id = $1", bobID); n != "2" {
		t.Errorf("%s records of joining, want the one with the password and his own", n)
	}

	// Someone who accepted with Google is not asked again because they got a password later.
	admin := o.signIn(t, testkit.AdminEmail)
	o.send(t, 204, "", admin, "PUT", "/v1/users/"+o.StaffID+"/password", password(theirs))
	o.send(t, 200, not, o.withPassword(t, testkit.StaffEmail, theirs), "GET", "/v1/me", "")
	o.send(t, 200, not, o.signIn(t, testkit.StaffEmail), "GET", "/v1/me", "")
}
