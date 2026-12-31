package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/review"
	"luxora/backend/internal/testkit"
)

func TestARoleDecidesAtOnce(t *testing.T) {
	o := newOffice(t)
	admin, staff := o.signIn(t, testkit.AdminEmail), o.signIn(t, testkit.StaffEmail)
	role := "/v1/users/" + o.StaffID + "/role"

	// Setting the role a person has changes nothing and does not sign them out.
	o.send(t, 204, "", admin, "PUT", role, `{"role":"staff"}`)
	o.send(t, 200, "", staff, "GET", "/v1/me", "")
	if n := o.one(t, "select count(*)::text from audit_events where event_type = 'user.role_changed'"); n != "0" {
		t.Errorf("%s records of a change that was none", n)
	}
	for _, body := range []string{`{"role":""}`, `{"role":"none"}`, `{"role":"Administrator"}`} {
		o.send(t, 422, `"role":`, admin, "PUT", role, body)
	}
	o.send(t, 404, `"not_found"`, admin, "PUT", "/v1/users/"+absent+"/role", `{"role":"staff"}`)

	// An administrator may step down once there is another, and then is staff.
	o.send(t, 204, "", admin, "PUT", role, `{"role":"administrator"}`)
	o.send(t, 204, "", admin, "PUT", "/v1/users/"+o.AdminID+"/role", `{"role":"staff"}`)
	o.send(t, 401, "", admin, "GET", "/v1/me", "")
	admin = o.signIn(t, testkit.AdminEmail)
	o.send(t, 200, `"role":"staff"`, admin, "GET", "/v1/me", "")
	o.send(t, 403, `"administrators_only"`, admin, "GET", "/v1/users", "")
	o.send(t, 200, "", admin, "GET", "/v1/review-items", "")

	staff = o.signIn(t, testkit.StaffEmail)
	o.send(t, 409, `"last_administrator"`, staff, "PUT", role, `{"role":"staff"}`)
	o.send(t, 200, "", staff, "GET", "/v1/users", "") // the refusal did not sign them out
	summary := o.one(t, "select summary from audit_events where event_type = 'user.role_changed' and resource_id = $1", o.AdminID)
	if summary != "Role of "+testkit.AdminEmail+" changed from administrator to staff." {
		t.Errorf("audit record: %s", summary)
	}
}

// Whoever may not sign in learns nothing about why.
func TestWhoIsRefusedAtSignIn(t *testing.T) {
	o := newOffice(t)
	admin := o.signIn(t, testkit.AdminEmail)
	finish := func(status int, part string, account authfake.Account) string {
		t.Helper()
		o.providers.SetPerson(account)
		return o.send(t, status, part, "", "POST", "/v1/sign-in/finish", o.answerOf(t, o.send(t, 200, "", "", "POST", "/v1/sign-in/start", `{"to":"/dashboard"}`)))
	}
	stranger := finish(403, `"not_allowed"`, authfake.Account{Subject: "g-1", Email: "stranger@nowhere.example"})
	unverified := finish(403, `"not_allowed"`, authfake.Account{Subject: "g-2", Email: testkit.StaffEmail, Unverified: true})
	another := finish(403, `"not_allowed"`, authfake.Account{Subject: "g-3", Email: testkit.AdminEmail}) // not the Google account of before
	o.send(t, 204, "", admin, "DELETE", "/v1/users/"+o.StaffID, "")
	removed := finish(403, `"not_allowed"`, authfake.Account{Subject: "g-4", Email: testkit.StaffEmail})
	if unverified != stranger || another != stranger || removed != stranger {
		t.Errorf("the answers differ:\n%s%s%s%s", stranger, unverified, another, removed)
	}
	if n := o.one(t, "select count(*)::text from sessions"); n != "1" {
		t.Errorf("%s sessions, want the administrator's", n)
	}
}

func TestASignInAnswerCountsOnce(t *testing.T) {
	o := newOffice(t)
	o.providers.SetPerson(authfake.Account{Subject: "g-1", Email: testkit.StaffEmail})
	start := func() string {
		return o.answerOf(t, o.send(t, 200, "", "", "POST", "/v1/sign-in/start", `{"to":"/dashboard/review/R-1042"}`))
	}
	answer := start()
	o.send(t, 200, `"to":"/dashboard/review/R-1042"`, "", "POST", "/v1/sign-in/finish", answer)
	o.send(t, 400, `"expired"`, "", "POST", "/v1/sign-in/finish", answer)

	late := start()
	o.Clock.Advance(11 * time.Minute)
	o.send(t, 400, `"expired"`, "", "POST", "/v1/sign-in/finish", late)

	down := start()
	o.providers.SetBroken(true)
	o.send(t, 503, `"provider_unavailable"`, "", "POST", "/v1/sign-in/finish", down)
	if n := o.one(t, "select count(*)::text from sessions"); n != "1" {
		t.Errorf("%s sessions, want 1", n)
	}
}

// Without a Google client nothing can be started or finished, and the answer says who can change that.
func TestWithoutAGoogleClient(t *testing.T) {
	s := newSite(t)
	for _, path := range []string{"/v1/sign-in/start", "/v1/sign-in/finish", "/v1/sign-in/password", "/v1/connections/finish"} {
		s.want(t, 409, `"not_configured"`, testkit.AdminEmail, "POST", path, forms["POST "+path])
	}
	s.want(t, 409, `"not_configured"`, testkit.AdminEmail, "POST", "/v1/connections/"+s.MailboxID+"/authorize", nil)
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/sign-out", nil) // the development login has no session to end
}

// Connecting that does not succeed says why and leaves the connection as it was.
func TestAConnectionThatIsRefused(t *testing.T) {
	mailbox := func(o *officeSite) string { return o.MailboxID }
	clio := func(o *officeSite) string { return o.ClioID }
	for name, c := range map[string]struct {
		id     func(o *officeSite) string
		before func(t *testing.T, o *officeSite) // the person's visit to the consent page
		after  func(t *testing.T, o *officeSite) // between that and the answer
		status int
		code   string
	}{
		"a permission was unticked": {mailbox, func(_ *testing.T, o *officeSite) {
			o.providers.SetScope("https://www.googleapis.com/auth/gmail.readonly")
		}, nil, 409, "access_not_granted"},
		// The stand-in mailbox is closings@firm.example, so it is the saved address that differs.
		"another mailbox": {mailbox, func(t *testing.T, o *officeSite) {
			o.exec(t, "update integrations set account_reference = 'old@firm.example' where id = $1", o.MailboxID)
		}, nil, 409, "wrong_account"},
		"the mailbox of another card": {mailbox, func(t *testing.T, o *officeSite) {
			o.exec(t, "update integrations set account_reference = null where id = $1", o.MailboxID)
			o.exec(t, "insert into integrations (firm_id, provider, name, status, account_reference) values ($1, 'gmail', 'Bank', 'connected', 'Closings@firm.example')", o.FirmID)
		}, nil, 409, "already_connected"},
		"Clio lacks a permission": {clio, func(_ *testing.T, o *officeSite) { o.Clio.Forbid("custom_fields") }, nil, 409, "clio_permissions"},
		"Google does not answer":  {mailbox, nil, func(_ *testing.T, o *officeSite) { o.providers.SetBroken(true) }, 503, "provider_unavailable"},
		"Clio does not answer":    {clio, nil, func(_ *testing.T, o *officeSite) { o.providers.SetBroken(true) }, 503, "provider_unavailable"},
		"after eleven minutes":    {mailbox, nil, func(_ *testing.T, o *officeSite) { o.Clock.Advance(11 * time.Minute) }, 400, "expired"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t)
			admin := o.signIn(t, testkit.AdminEmail)
			o.providers.SetPerson(authfake.Account{Subject: "x", Email: testkit.MailboxAddress})
			if c.before != nil {
				c.before(t, o)
			}
			id := c.id(o)
			o.exec(t, "update integrations set status = 'needs_reconnecting', status_note = 'Reconnect.' where id = $1", id)
			state := func() string { return o.one(t, "select md5(string_agg(i::text, '' order by id)) from integrations i") }
			before := state()
			answer := o.answerOf(t, o.send(t, 200, "", admin, "POST", "/v1/connections/"+id+"/authorize", ""))
			if c.after != nil {
				c.after(t, o)
			}
			o.send(t, c.status, `"code":"`+c.code+`"`, admin, "POST", "/v1/connections/finish", answer)
			if state() != before {
				t.Error("the connection changed")
			}
			if n := o.one(t, "select count(*)::text from audit_events where event_type = 'integration.connected'"); n != "0" {
				t.Error("the audit log says that it was connected")
			}
		})
	}
}

// A consent page left open does not outlive the card it was for.
func TestConnectingAMailboxThatWasRemovedMeanwhile(t *testing.T) {
	o := newOffice(t)
	admin := o.signIn(t, testkit.AdminEmail)
	o.send(t, 204, "", admin, "POST", "/v1/connections", `{"name":"Bank"}`)
	id := o.one(t, "select id::text from integrations where name = 'Bank'")
	o.providers.SetPerson(authfake.Account{Subject: "x", Email: "bank@firm.example"})
	answer := o.answerOf(t, o.send(t, 200, "", admin, "POST", "/v1/connections/"+id+"/authorize", ""))
	o.send(t, 204, "", admin, "DELETE", "/v1/connections/"+id, "")
	o.send(t, 404, `"not_found"`, admin, "POST", "/v1/connections/finish", answer)
	if n := o.one(t, "select count(*)::text from integrations where account_reference = 'bank@firm.example'"); n != "0" {
		t.Error("the removed mailbox came back")
	}
}

// A person who was removed while their approval waited for the morning: the item is back in the
// queue, and another person's approval creates the task once (PRD section 11).
func TestTheApprovalOfARemovedPersonIsNotCarriedOut(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	workers := river.NewWorkers()
	review.Register(workers, review.Deps{Pool: s.DB.App, Connectors: s.Connectors, Clock: s.Clock})
	s.StartWorkers(t, workers)
	path := "/v1/review-items/" + s.change

	s.Clock.Advance(10 * time.Hour) // 8 PM
	s.want(t, 204, "", testkit.StaffEmail, "POST", path+"/decision", map[string]string{"action": "approve"})
	s.WaitForJobs(t)
	s.want(t, 204, "", testkit.AdminEmail, "DELETE", "/v1/users/"+s.StaffID, nil)
	s.want(t, 401, "", testkit.StaffEmail, "POST", path+"/decision", map[string]string{"action": "approve"})

	s.Clock.Advance(13 * time.Hour)
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)
	if n := len(s.Clio.CreatedTasks()); n != 0 {
		t.Fatalf("%d tasks created", n)
	}
	s.want(t, 200, `"reason":"The person who approved this may no longer approve`, testkit.AdminEmail, "GET", "/v1/review-items", nil)
	s.want(t, 200, `"approval.returned"`, testkit.AdminEmail, "GET", "/v1/audit-events", nil)

	s.want(t, 204, "", testkit.AdminEmail, "POST", path+"/decision", map[string]string{"action": "approve"})
	s.WaitForJobs(t)
	if n := len(s.Clio.CreatedTasks()); n != 1 {
		t.Errorf("%d tasks created after the second approval", n)
	}
}

// Clio is down until the job gives up. An administrator replays it, and the task is created once.
func TestReplayingAnApprovalThatFailed(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	workers := river.NewWorkers()
	review.Register(workers, review.Deps{Pool: s.DB.App, Connectors: s.Connectors, Clock: s.Clock})
	s.StartWorkers(t, workers)
	s.Clio.SetRevoked(true)
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/review-items/"+s.change+"/decision", map[string]string{"action": "approve"})
	for range 5 {
		s.WaitForJobs(t)
		s.RunWaitingJobsNow(t)
	}
	s.WaitForJobs(t)
	failed := read[[]failedLine](t, s, testkit.AdminEmail, "/v1/failed-jobs")
	if len(failed) != 1 || failed[0].Target != "Review "+s.change || !strings.Contains(failed[0].LastError, "access was revoked") {
		t.Fatalf("failed jobs: %+v", failed)
	}
	path := "/v1/failed-jobs/" + failed[0].ID + "/replay"
	s.want(t, 403, `"administrators_only"`, testkit.StaffEmail, "POST", path, nil)

	s.Clio.SetRevoked(false)
	s.want(t, 204, "", testkit.AdminEmail, "POST", path, nil)
	s.WaitForJobs(t)
	s.want(t, 409, `"not_failed"`, testkit.AdminEmail, "POST", path, nil)
	s.want(t, 200, "[]", testkit.AdminEmail, "GET", "/v1/failed-jobs", nil)
	if n := len(s.Clio.CreatedTasks()); n != 1 {
		t.Errorf("%d tasks created, want 1", n)
	}
	if got := s.one(t, "select string_agg(actor_name, ' ') from audit_events where event_type = 'job.replayed'"); got != testkit.AdminEmail {
		t.Errorf("replayed by %q", got)
	}
}

// After a mailbox is disconnected nothing of the product can use it, and the screens say what to do.
func TestADisconnectedMailbox(t *testing.T) {
	o := newOffice(t)
	o.fill(t)
	admin := o.signIn(t, testkit.AdminEmail)
	item := "/v1/review-items/" + o.change
	o.providers.SetPerson(authfake.Account{Subject: "x", Email: testkit.MailboxAddress})
	connect := func() {
		o.send(t, 204, "", admin, "POST", "/v1/connections/finish", o.answerOf(t, o.send(t, 200, "", admin, "POST", "/v1/connections/"+o.MailboxID+"/authorize", "")))
	}
	connect()
	o.send(t, 200, "Next week.", admin, "GET", item, "")

	o.send(t, 204, "", admin, "POST", "/v1/connections/"+o.MailboxID+"/disconnect", "")
	o.send(t, 503, "is not connected, so the conversation cannot be shown", admin, "GET", item, "")
	o.send(t, 503, "is not connected, so the label was not created", admin, "POST", "/v1/gmail-labels", forms["POST /v1/gmail-labels"])
	o.send(t, 200, `"labels":[]`, admin, "GET", "/v1/connections", "")
	if labels := o.Mailbox.Labels(); len(labels) != 0 {
		t.Errorf("labels: %v", labels)
	}

	// The same mailbox is connected again and works as before: it still sends the reminders.
	connect()
	o.send(t, 200, "Next week.", admin, "GET", item, "")
	o.send(t, 200, `"account":"`+testkit.MailboxAddress+`","status":"connected","note":"Reminders are sent from this mailbox."`, admin, "GET", "/v1/connections", "")
}

// Signing out ends one session, not the person's others.
func TestSigningOutEndsOneSession(t *testing.T) {
	o := newOffice(t)
	desk, laptop := o.signIn(t, testkit.StaffEmail), o.signIn(t, testkit.StaffEmail)
	o.send(t, 204, "", desk, "POST", "/v1/sign-out", "")
	o.send(t, 401, "", desk, "GET", "/v1/me", "")
	o.send(t, 200, "", laptop, "GET", "/v1/me", "")

	// A token counts only as "Bearer <token>" in full.
	for _, header := range []string{"Basic " + laptop, "Bearer " + laptop[1:], "Bearer  " + laptop, "Bearer"} {
		request := httptest.NewRequest("GET", "/v1/me", nil)
		request.Header.Set("Authorization", header)
		recorder := httptest.NewRecorder()
		o.handler.ServeHTTP(recorder, request)
		if recorder.Code != 401 {
			t.Errorf("a header of another form: %d", recorder.Code)
		}
	}
}

// Every refusal and every accepted change of a decision, as the web app sees them.
func TestDecidingThroughTheAPI(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	decide := func(status int, part, id string, body map[string]string) {
		t.Helper()
		s.want(t, status, part, testkit.StaffEmail, "POST", "/v1/review-items/"+id+"/decision", body)
	}
	decide(404, `"not_found"`, "R-999999", map[string]string{"action": "approve"})
	decide(404, `"not_found"`, strings.TrimPrefix(s.match, "R-"), map[string]string{"action": "approve"})
	decide(422, `"fields":{"candidateId":"Choose one of the suggested matters."}`, s.match, map[string]string{"action": "match"})
	decide(422, `"fields":{"candidateId":`, s.match, map[string]string{"action": "match", "candidateId": "internal-id"})
	decide(422, `"fields":{"action":`, s.match, map[string]string{"action": "approve"})
	decide(422, `"fields":{"draft":`, s.manual, map[string]string{"action": "reviewed", "draft": "x"})
	if n := s.one(t, "select count(*)::text from approvals"); n != "0" {
		t.Errorf("%s approvals after refusals only", n)
	}

	for _, c := range []struct{ id, action, candidate, status string }{
		{s.match, "match", "cand-1", "matched"}, {s.manual, "reviewed", "", "reviewed"}, {s.change, "reject", "", "rejected"}, {s.check, "approve", "", "approved"},
	} {
		decide(204, "", c.id, map[string]string{"action": c.action, "candidateId": c.candidate})
		decide(409, `"already_decided"`, c.id, map[string]string{"action": c.action, "candidateId": c.candidate})
		got := s.one(t, `select concat_ws(' ', i.status, i.decided_by = $2, i.decided_at = $3::timestamptz, (select count(*) from approvals a where a.review_item_id = i.id))
			from review_items i where 'R-' || number = $1`, c.id, s.StaffID, morning)
		if got != c.status+" t t 1" {
			t.Errorf("%s %s: %s", c.action, c.id, got)
		}
	}
	s.want(t, 200, "[]", testkit.StaffEmail, "GET", "/v1/review-items", nil)
	// Only the chosen matter needs a job: the rest is done when it is decided.
	if got := s.one(t, "select string_agg(args->>'review_id', ' ') from river.river_job"); got != s.match {
		t.Errorf("jobs for %s, want %s", got, s.match)
	}
}
