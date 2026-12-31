package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"luxora/backend/contract"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/config"
	"luxora/backend/internal/testkit"
)

// office is a site where people sign in with Google. Requests carry a session token.
type officeSite struct {
	*site
	providers *authfake.Server
	handler   http.Handler
}

func newOffice(t *testing.T) *officeSite {
	t.Helper()
	o := &officeSite{site: newSite(t)}
	o.providers = authfake.New(o.Clock)
	o.providers.Gmail, o.providers.Clio = o.Mailbox, o.Clio
	fake := httptest.NewServer(o.providers)
	t.Cleanup(fake.Close)
	log := slog.New(slog.NewTextHandler(&o.log, nil))
	service := auth.New(auth.Settings{WebURL: "https://app.example", Google: o.providers.App(), Clio: o.providers.App(),
		Endpoints: o.providers.Endpoints(fake.URL)}, o.DB.App, o.Box, o.Clock, log)
	// These people accepted their firm long ago.
	o.exec(t, "update users set joined_at = now()")
	// The development login is set too. Sign-in with Google must win over it.
	o.handler = (&Server{Config: config.Config{DevLogin: testkit.AdminEmail}, Pool: o.DB.App, Log: log, Clock: o.Clock,
		Connectors: service.Connectors(), Auth: service, Box: o.Box, Queue: o.queue}).Handler()
	return o
}

func (o *officeSite) send(t *testing.T, status int, part, token, method, path, body string) string {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	o.handler.ServeHTTP(recorder, request)
	if got := recorder.Body.String(); recorder.Code != status || !strings.Contains(got, part) {
		t.Errorf("%s %s: %d %s; want %d with %q", method, path, recorder.Code, got, status, part)
	}
	return recorder.Body.String()
}

// answerOf plays the consent page and returns the body that finishes what start began.
func (o *officeSite) answerOf(t *testing.T, start string) string {
	t.Helper()
	if err := contract.SameShape([]byte(start), "authorization.json"); err != nil {
		t.Fatal(err)
	}
	var begun auth.Authorization
	if err := json.Unmarshal([]byte(start), &begun); err != nil {
		t.Fatal(err)
	}
	code, state, err := o.providers.Consent(begun.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(providerAnswer{code, state, begun.Flow})
	return string(body)
}

func (o *officeSite) signIn(t *testing.T, email string) string {
	t.Helper()
	o.providers.SetPerson(authfake.Account{Subject: "g-" + email, Email: email})
	answer := o.answerOf(t, o.send(t, 200, "", "", "POST", "/v1/sign-in/start", `{"to":"/dashboard"}`))
	in := o.send(t, 200, "", "", "POST", "/v1/sign-in/finish", answer)
	if err := contract.SameShape([]byte(in), "session.json"); err != nil {
		t.Fatal(err)
	}
	var session auth.SignedIn
	if err := json.Unmarshal([]byte(in), &session); err != nil {
		t.Fatal(err)
	}
	return session.Token
}

func TestSigningInThroughTheAPI(t *testing.T) {
	o := newOffice(t)
	o.send(t, 401, `"not_signed_in"`, "", "GET", "/v1/me", "")
	o.send(t, 401, `"not_signed_in"`, strings.Repeat("A", 43), "GET", "/v1/me", "")
	o.send(t, 422, `"invalid_destination"`, "", "POST", "/v1/sign-in/start", `{"to":"//evil.example"}`)
	o.send(t, 400, `"expired"`, "", "POST", "/v1/sign-in/finish", `{"code":"c","state":"s","flow":"f"}`)

	admin, staff := o.signIn(t, testkit.AdminEmail), o.signIn(t, testkit.StaffEmail)
	o.send(t, 200, testkit.StaffEmail, staff, "GET", "/v1/me", "")
	for _, rt := range (&Server{}).routes() {
		if rt.adminOnly {
			method, path, _ := strings.Cut(rt.pattern, " ")
			path = strings.NewReplacer("{id}", o.StaffID, "{version}", "v1").Replace(path)
			o.send(t, 403, `"administrators_only"`, staff, method, path, "{}")
		}
	}

	// A change of role takes effect at once, and signs the person out.
	o.send(t, 204, "", admin, "PUT", "/v1/users/"+o.StaffID+"/role", `{"role":"administrator"}`)
	o.send(t, 401, "", staff, "GET", "/v1/me", "")
	staff = o.signIn(t, testkit.StaffEmail)
	o.send(t, 200, "", staff, "GET", "/v1/users", "")

	o.send(t, 204, "", staff, "POST", "/v1/sign-out", "")
	o.send(t, 401, "", staff, "POST", "/v1/sign-out", "")
	staff = o.signIn(t, testkit.StaffEmail)
	o.send(t, 204, "", admin, "DELETE", "/v1/users/"+o.StaffID, "")
	o.send(t, 401, "", staff, "GET", "/v1/me", "")
	if log := o.log.String(); strings.Contains(log, admin) || strings.Contains(log, staff) {
		t.Error("a session token is in the log")
	}
}

func (l *lockedBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// A firm's administrator can add anyone's address. The person's sign-in is worth nothing to that
// firm until they agree.
func TestAFirmMustBeAcceptedFirst(t *testing.T) {
	const bob = "bob@firm-a.example"
	o := newOffice(t)
	firmA, firmB := o.signIn(t, testkit.AdminEmail), o.signIn(t, otherAdmin)
	add := `{"name":"Bob","email":"` + bob + `","role":"administrator"}`
	o.send(t, 204, "", firmB, "POST", "/v1/users", add)
	o.send(t, 422, `"email"`, firmA, "POST", "/v1/users", add)
	bobID := o.one(t, "select id::text from users where email = $1 and role <> 'none'", bob)

	pending := `"firmName":"Other Law","mustConfirmFirm":true,"addedBy":"` + otherAdmin + `"`
	refusedEverywhere := func(token string) {
		t.Helper()
		open := []string{}
		for _, rt := range (&Server{}).routes() {
			method, path, _ := strings.Cut(rt.pattern, " ")
			if rt.beforeJoining {
				open = append(open, rt.pattern)
			} else if !rt.public {
				path = strings.NewReplacer("{id}", o.StaffID, "{version}", "v1").Replace(path)
				o.send(t, 403, `"confirm_firm"`, token, method, path, "{}")
			}
		}
		if got := strings.Join(open, ", "); got != "POST /v1/sign-out, GET /v1/me, POST /v1/me/accept-firm" {
			t.Errorf("open before accepting: %s", got)
		}
	}

	token := o.signIn(t, bob)
	refusedEverywhere(token)
	if err := contract.SameShape([]byte(o.send(t, 200, pending, token, "GET", "/v1/me", "")), "me.json"); err != nil {
		t.Error(err)
	}
	// Leaving is not accepting, and signing in again asks again.
	o.send(t, 204, "", token, "POST", "/v1/sign-out", "")
	token = o.signIn(t, bob)
	refusedEverywhere(token)

	o.send(t, 204, "", token, "POST", "/v1/me/accept-firm", "")
	o.send(t, 204, "", token, "POST", "/v1/me/accept-firm", "") // a second click
	o.send(t, 200, `"mustConfirmFirm":false,"addedBy":""`, token, "GET", "/v1/me", "")
	o.send(t, 200, "", token, "GET", "/v1/users", "")
	o.send(t, 200, "", o.signIn(t, bob), "GET", "/v1/users", "")
	if n := o.one(t, "select count(*)::text from audit_events where event_type = 'user.joined'"); n != "1" {
		t.Errorf("%s records of joining, want 1", n)
	}

	// Removed and added again, they are asked again.
	o.send(t, 204, "", firmB, "DELETE", "/v1/users/"+bobID, "")
	o.send(t, 204, "", firmB, "POST", "/v1/users", add)
	token = o.signIn(t, bob)
	o.send(t, 200, pending, token, "GET", "/v1/me", "")
	refusedEverywhere(token)
}

func TestAddingAndRemovingUsers(t *testing.T) {
	s := newSite(t)
	admin := testkit.AdminEmail
	body := func(name, email, role string) map[string]string {
		return map[string]string{"name": name, "email": email, "role": role}
	}
	s.want(t, 204, "", admin, "POST", "/v1/users", body(" Jordan Lee ", "Jordan.Lee@firm.example", "staff"))
	s.want(t, 200, `"name":"Jordan Lee","email":"jordan.lee@firm.example","role":"staff","lastSignInAt":null`, admin, "GET", "/v1/users", nil)
	s.want(t, 200, `"role":"staff"`, "jordan.lee@firm.example", "GET", "/v1/me", nil)
	for _, c := range []struct{ field, name, email, role string }{
		{"email", "J", "JORDAN.LEE@firm.example", "staff"},
		{"email", "J", otherAdmin, "staff"}, // of another firm
		{"email", "J", "jordan", "staff"},
		{"email", "J", "Jordan <j@firm.example>", "staff"},
		{"email", "J", "j\u043e@firm.example", "staff"},
		{"email", "J", "", "staff"},
		{"name", "  ", "j@firm.example", "staff"},
		{"name", strings.Repeat("J", 101), "j@firm.example", "staff"},
		{"role", "J", "j@firm.example", "none"},
	} {
		s.want(t, 422, `"`+c.field+`":`, admin, "POST", "/v1/users", body(c.name, c.email, c.role))
	}

	path := "/v1/users/" + s.StaffID
	s.want(t, 404, "", otherAdmin, "DELETE", path, nil)
	s.want(t, 409, `"last_administrator"`, admin, "DELETE", "/v1/users/"+s.AdminID, nil)
	s.want(t, 204, "", admin, "PUT", path+"/role", map[string]string{"role": "administrator"})
	s.want(t, 409, `"yourself"`, admin, "DELETE", "/v1/users/"+s.AdminID, nil)

	// Two administrators remove each other at the same moment. One of them stays.
	var group sync.WaitGroup
	group.Go(func() { s.call(t, testkit.StaffEmail, "DELETE", "/v1/users/"+s.AdminID, nil) })
	group.Go(func() { s.call(t, admin, "DELETE", path, nil) })
	group.Wait()
	if n := s.one(t, "select count(*)::text from users where role = 'administrator' and firm_id = $1", s.FirmID); n != "1" {
		t.Fatalf("%s administrators left", n)
	}

	left, gone, goneID := admin, testkit.StaffEmail, s.StaffID
	if s.one(t, "select role from users where id = $1", s.AdminID) == "none" {
		left, gone, goneID = gone, left, s.AdminID
	}
	s.want(t, 401, "", gone, "GET", "/v1/me", nil)
	s.want(t, 404, "", left, "DELETE", "/v1/users/"+goneID, nil)
	s.want(t, 404, "", left, "PUT", "/v1/users/"+goneID+"/role", map[string]string{"role": "staff"})
	if list := s.want(t, 200, "", left, "GET", "/v1/users", nil); strings.Contains(list, gone) {
		t.Errorf("a removed user is listed: %s", list)
	}
	s.want(t, 200, `"user.removed"`, left, "GET", "/v1/audit-events", nil)
	// The address is free again, also for another firm.
	s.want(t, 204, "", otherAdmin, "POST", "/v1/users", body("Back Again", gone, "staff"))
	s.want(t, 200, `"firmName":"Other Law"`, gone, "GET", "/v1/me", nil)
}

func TestConnectingThroughTheAPI(t *testing.T) {
	o := newOffice(t)
	admin, again := o.signIn(t, testkit.AdminEmail), o.signIn(t, testkit.AdminEmail)
	other := o.signIn(t, otherAdmin)
	o.providers.SetPerson(authfake.Account{Subject: "x", Email: testkit.MailboxAddress})
	const finish = "/v1/connections/finish"
	for id, account := range map[string]string{o.MailboxID: testkit.MailboxAddress, o.ClioID: "Example Law Firm (dana@example.com)"} {
		path := "/v1/connections/" + id
		o.exec(t, "update integrations set status = 'needs_reconnecting', status_note = 'Reconnect.' where id = $1", id)
		o.send(t, 404, "", other, "POST", path+"/authorize", "")
		answer := o.answerOf(t, o.send(t, 200, "", admin, "POST", path+"/authorize", ""))
		o.send(t, 400, `"expired"`, again, "POST", finish, answer)
		o.send(t, 400, `"expired"`, other, "POST", finish, answer)
		o.send(t, 204, "", admin, "POST", finish, answer)
		o.send(t, 200, `"account":"`+account+`","status":"connected"`, admin, "GET", "/v1/connections", "")
		if n := o.one(t, "select length(credentials_encrypted)::text from integrations where id = $1", id); n == "0" {
			t.Error("no tokens were saved")
		}

		o.send(t, 204, "", admin, "POST", path+"/disconnect", "")
		if got := o.one(t, "select status || ' ' || (credentials_encrypted is null) || ' ' || cardinality(scopes) from integrations where id = $1", id); got != "not_connected true 0" {
			t.Errorf("after disconnecting: %s", got)
		}
	}
	if access, _ := o.providers.Good(); access != 3 { // those of the three sign-ins
		t.Errorf("%d access tokens still work, want 3", access)
	}
	o.send(t, 200, "withdrawn at Google", admin, "GET", "/v1/audit-events", "")
	o.send(t, 200, "withdrawn at Clio", admin, "GET", "/v1/audit-events", "")

	// The provider does not answer. The tokens are erased all the same, and the record says so.
	path := "/v1/connections/" + o.MailboxID
	o.send(t, 204, "", admin, "POST", finish, o.answerOf(t, o.send(t, 200, "", admin, "POST", path+"/authorize", "")))
	o.providers.SetBroken(true)
	o.send(t, 204, "", admin, "POST", path+"/disconnect", "")
	if o.one(t, "select (credentials_encrypted is null)::text from integrations where id = $1", o.MailboxID) != "true" {
		t.Error("the tokens were kept")
	}
	o.send(t, 200, "did not confirm", admin, "GET", "/v1/audit-events", "")
	for _, secret := range o.providers.Issued() {
		if strings.Contains(o.log.String(), secret) {
			t.Error("a code or a token is in the log")
		}
	}
}

func TestOnlyTheWebAppsServerMayCall(t *testing.T) {
	stub := testServer(config.Config{StubAPI: true}).Handler()
	dev := testServer(config.Config{DevLogin: testkit.AdminEmail}).Handler() // with no database: 401 once inside
	withGoogle := testServer(config.Config{DevLogin: testkit.AdminEmail})
	withGoogle.Auth = auth.New(auth.Settings{Google: auth.App{ID: "id"}}, nil, nil, withGoogle.Clock, withGoogle.Log)
	google := withGoogle.Handler()

	send := func(h http.Handler, method, host, body string, headers ...string) (int, string) {
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		request := httptest.NewRequest(method, "/v1/me", reader)
		if method != "GET" {
			request = httptest.NewRequest(method, "/v1/sign-out", reader)
		}
		request.Host = host
		for i := 0; i < len(headers); i += 2 {
			request.Header.Set(headers[i], headers[i+1])
		}
		recorder := httptest.NewRecorder()
		h.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}
	const local, kind, json = "localhost:8080", "Content-Type", "application/json"
	for _, c := range []struct {
		name    string
		handler http.Handler
		method  string
		host    string
		body    string
		headers []string
		status  int
		code    string
	}{
		{"the web app, with no body", stub, "POST", "api:8080", "", nil, 204, ""},
		{"the web app, with JSON", stub, "POST", "api:8080", "{}", []string{kind, json + "; charset=utf-8"}, 204, ""},
		{"as Node's fetch sends it", stub, "POST", "api:8080", "{}", []string{kind, json, "Sec-Fetch-Mode", "cors"}, 204, ""},

		{"another site", stub, "POST", local, "", []string{"Sec-Fetch-Site", "cross-site"}, 403, "cross_site"},
		{"another port of this machine", stub, "POST", local, "", []string{"Sec-Fetch-Site", "same-site", "Origin", "http://localhost:3100"}, 403, "cross_site"},
		{"an old browser", stub, "POST", local, "", []string{"Origin", "https://evil.example"}, 403, "cross_site"},
		{"a sandboxed page", dev, "DELETE", local, "", []string{"Origin", "null"}, 403, "cross_site"},
		{"reading changes nothing", stub, "GET", local, "", []string{"Sec-Fetch-Site", "cross-site"}, 200, ""},

		{"a form", stub, "POST", local, "a=b", []string{kind, "application/x-www-form-urlencoded"}, 415, "not_json"},
		{"plain text", dev, "POST", local, "{}", []string{kind, "text/plain"}, 415, "not_json"},
		{"no type", stub, "POST", local, "{}", nil, 415, "not_json"},
		{"a form with files, as a page can send it", stub, "POST", local, "--x--", []string{kind, "multipart/form-data; boundary=x"}, 415, "not_json"},
		{"a form with files from the web app", stub, "POST", "api:8080", "--x--", []string{kind, "multipart/form-data; boundary=x", filesHeader, "1"}, 204, ""},

		{"the development login at localhost", dev, "GET", local, "", nil, 401, "not_signed_in"},
		{"without a port", dev, "GET", "LOCALHOST", "", nil, 401, "not_signed_in"},
		{"at 127.0.0.1", dev, "GET", "127.0.0.1:9", "", nil, 401, "not_signed_in"},
		{"a name pointed at this machine", dev, "GET", "evil.example:8080", "", nil, 403, "wrong_host"},
		{"a name that begins like it", dev, "GET", "localhost.evil.example", "", nil, 403, "wrong_host"},
		{"no name", dev, "GET", "", "", nil, 403, "wrong_host"},
		{"any name once sign-in is on", google, "GET", "api.internal", "", nil, 401, "not_signed_in"},
	} {
		status, body := send(c.handler, c.method, c.host, c.body, c.headers...)
		if status != c.status || !strings.Contains(body, c.code) {
			t.Errorf("%s: %d %s, want %d %s", c.name, status, body, c.status, c.code)
		}
	}
}

// In the demo both services are stand-ins, and in a trial Clio is. Connecting one says so, and
// sends nobody to Google or Clio. Disconnecting one says so too and changes nothing: it could
// never be connected again. What is not a stand-in is still asked for its client.
func TestConnectingAStandInSaysSo(t *testing.T) {
	s := newSite(t)
	s.config.StandInClioURL = "http://standins:8080"
	s.want(t, 409, `"stand_in"`, testkit.AdminEmail, "POST", "/v1/connections/"+s.ClioID+"/authorize", nil)
	s.want(t, 409, `"stand_in"`, testkit.AdminEmail, "POST", "/v1/connections/"+s.ClioID+"/disconnect", nil)
	if status := s.one(t, "select status from integrations where id = $1", s.ClioID); status != "connected" {
		t.Errorf("the stand-in Clio is %s after the refused disconnect", status)
	}
	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/connections/"+s.MailboxID+"/disconnect", nil)
	s.exec(t, "update integrations set status = 'connected' where id = $1", s.MailboxID)
	s.want(t, 409, `"not_configured"`, testkit.AdminEmail, "POST", "/v1/connections/"+s.MailboxID+"/authorize", nil)
	s.config.StandInGmailURL = "http://standins:8080"
	s.want(t, 409, `"stand_in"`, testkit.AdminEmail, "POST", "/v1/connections/"+s.MailboxID+"/authorize", nil)
	s.want(t, 403, `"administrators_only"`, testkit.StaffEmail, "POST", "/v1/connections/"+s.ClioID+"/authorize", nil)
}
