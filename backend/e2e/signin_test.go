package e2e

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/connect"
)

// endpoint is one line of internal/api/routes.go.
type endpoint struct {
	method, path                     string
	adminOnly, public, beforeJoining bool
}

// endpoints reads the API's own list, so that an endpoint added later is checked here too.
func endpoints(t *testing.T) (list []endpoint) {
	t.Helper()
	source, err := os.ReadFile("../internal/api/routes.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`\{pattern: "([A-Z]+) (/v1/[^"]+)"([^\n]*)handler:`).FindAllStringSubmatch(string(source), -1) {
		path := strings.NewReplacer("{id}", "00000000-0000-0000-0000-000000000000", "{version}", "v1").Replace(m[2])
		list = append(list, endpoint{m[1], path, strings.Contains(m[3], "adminOnly: true"),
			strings.Contains(m[3], "public: true"), strings.Contains(m[3], "beforeJoining: true")})
	}
	if want := strings.Count(string(source), `{pattern: "`); len(list) != want || want < 30 {
		t.Fatalf("read %d of the API's %d endpoints", len(list), want)
	}
	return list
}

// everywhere checks that a person gets this refusal from every endpoint that which picks.
func (s *system) everywhere(status int, code, email string, which func(endpoint) bool) {
	s.t.Helper()
	asked := 0
	for _, e := range endpoints(s.t) {
		if which(e) {
			asked++
			s.want(status, code, email, e.method, e.path, map[string]string{})
		}
	}
	if asked == 0 {
		s.t.Error("no endpoint was asked")
	}
}

// A new firm from nothing to its first report: `luxora add-firm`, and then only the web app,
// with sign-in, Gmail and Clio as in production, at a stand-in Google and Clio.
func TestANewFirmFromSignInToItsFirstReport(t *testing.T) {
	s, o := newSystem(t)
	ctx := context.Background()
	s.exec("delete from firms") // the stand-ins serve only the new firm

	providers := authfake.New(s.world.Clock)
	providers.Gmail, providers.Clio = o.gmailDoor, o.clioDoor
	google := httptest.NewServer(providers)
	t.Cleanup(google.Close)
	s.auth = auth.New(auth.Settings{WebURL: "https://app.example", Google: providers.App(), Clio: providers.App(),
		Endpoints: providers.Endpoints(google.URL)}, s.world.DB.App, s.world.Box, s.world.Clock, quiet)
	conns := s.auth.Connectors() // the saved access, as the program uses it
	conns.AI = s.conns.AI
	s.conns = connect.FormerStaff(s.world.DB.App, conns)
	s.tokens = map[string]string{}

	var err error
	if o.id, err = auth.AddFirm(ctx, s.world.DB.Owner, auth.NewFirm{Name: "Example Law", AdminName: "Alex Morgan", AdminEmail: o.admin,
		SignOffLine: o.signOff}); err != nil {
		t.Fatal(err)
	}
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2, 1)
	s.at(wednesday + " 08:30")

	// answer plays the page of Google or Clio, and returns what the browser comes back with.
	answer := func(started []byte) map[string]string {
		t.Helper()
		var begun struct{ URL, Flow string }
		if err := json.Unmarshal(started, &begun); err != nil {
			t.Fatal(err)
		}
		code, state, err := providers.Consent(begun.URL)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]string{"code": code, "state": state, "flow": begun.Flow}
	}
	signIn := func(email string) {
		t.Helper()
		providers.SetPerson(authfake.Account{Subject: "google-" + email, Email: email})
		back := answer(s.want(200, "", "", "POST", "/v1/sign-in/start", map[string]string{"to": "/dashboard"}))
		var session struct{ Token string }
		if err := json.Unmarshal(s.want(200, "", "", "POST", "/v1/sign-in/finish", back), &session); err != nil || session.Token == "" {
			t.Fatalf("no session: %v", err)
		}
		s.tokens[email] = session.Token
	}
	needsSession := func(e endpoint) bool { return !e.public }
	beforeAccepting := func(e endpoint) bool { return !e.public && !e.beforeJoining }

	// Nobody is signed in, and a stranger's Google account does not help.
	s.everywhere(401, "not_signed_in", "", needsSession)
	providers.SetPerson(authfake.Account{Subject: "google-stranger", Email: "stranger@elsewhere.example"})
	s.want(403, "not_allowed", "", "POST", "/v1/sign-in/finish",
		answer(s.want(200, "", "", "POST", "/v1/sign-in/start", map[string]string{"to": "/dashboard"})))

	// The administrator signs in, and must accept the firm before anything else.
	signIn(o.admin)
	var me struct {
		FirmName        string
		MustConfirmFirm bool
	}
	s.read(o.admin, "/v1/me", &me)
	if !me.MustConfirmFirm || me.FirmName != "Example Law" {
		t.Errorf("before accepting: %+v", me)
	}
	s.everywhere(403, "confirm_firm", o.admin, beforeAccepting)
	s.want(204, "", o.admin, "POST", "/v1/me/accept-firm", nil)

	// They connect Gmail and Clio, and set the firm up.
	for _, c := range o.connections() {
		if c.Status != "not_connected" {
			t.Errorf("%s is %s at the start", c.Name, c.Status)
		}
		s.want(204, "", o.admin, "POST", "/v1/connections/finish",
			answer(s.want(200, "", o.admin, "POST", "/v1/connections/"+c.ID+"/authorize", nil)))
	}
	s.want(204, "", o.admin, "PUT", "/v1/settings/ai", map[string]any{"provider": "local", "endpoint": o.aiURL + "/v1", "model": "stand-in", "apiKey": "",
		"timeoutSeconds": 30, "contextTokens": 16384, "concurrentJobs": 1})
	s.want(204, "", o.admin, "PUT", "/v1/settings/email-format",
		map[string]any{"signOffLine": o.signOff, "footer": o.footer, "followUpTaskRule": "follow up", "reminderDays": 3})
	s.want(204, "", o.admin, "POST", "/v1/instructions", map[string]string{"text": "Write a short, polite reminder."})
	s.want(204, "", o.admin, "POST", "/v1/instructions/v1/activate", nil)
	for _, label := range []string{taskLabel, mailLabel} {
		s.want(204, "", o.admin, "POST", "/v1/gmail-labels", map[string]string{"mailbox": o.address.Email, "label": label})
	}
	s.want(204, "", o.admin, "POST", "/v1/users", map[string]string{"name": "Sam Lee", "email": o.staff, "role": "staff"})
	for _, c := range o.connections() {
		if c.Status != "connected" {
			t.Errorf("%s is %s after connecting", c.Name, c.Status)
		}
	}

	// The staff member signs in, accepts, and is refused on every administrator endpoint.
	signIn(o.staff)
	s.everywhere(403, "confirm_firm", o.staff, beforeAccepting)
	s.want(204, "", o.staff, "POST", "/v1/me/accept-firm", nil)
	s.everywhere(403, "administrators_only", o.staff, func(e endpoint) bool { return e.adminOnly })
	s.want(404, "no_report", o.staff, "GET", "/v1/daily-report", nil)

	// The firm opens. Its saved access works, and the staff member reads the first report.
	s.begin(wednesday + " 09:00")
	if r := o.report(); len(r.Reminders) != 1 || r.Reminders[0].ReminderDay != 2 || len(r.Errors) != 0 {
		t.Errorf("the first report: %+v", r)
	}
	o.draftIn(f.thread, taskLabel)
	o.receives(f.thread, dana, "The signed contract is attached.")
	s.pass(time.Minute)
	if r := o.report(); len(r.Responses) != 1 || len(r.Reminders) != 0 {
		t.Errorf("after the reply: %+v", r)
	}
	o.draftIn(f.thread, mailLabel)

	// After signing out, the session is worth nothing. The other person's still works.
	s.want(204, "", o.staff, "POST", "/v1/sign-out", nil)
	s.everywhere(401, "not_signed_in", o.staff, needsSession)
	s.want(200, "", o.admin, "GET", "/v1/daily-report", nil)
	o.wantStory("user.joined", "integration.connected", "user.added", "user.joined", "gmail.create_draft", "followup.first_check", "gmail.delete_draft")
}
