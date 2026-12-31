package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"luxora/backend/internal/core"
	"luxora/backend/internal/testkit"
)

// The mailbox switcher of the web app: everyone who is signed in gets the firm's mailboxes, and
// the daily report and the review queue can be narrowed to one of them.
func TestTheWorkOfOneMailbox(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	bank := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
		values ($1, 'gmail', 'Bank', 'connected', 'bank@firm.example') returning id::text`, s.FirmID)
	theirs := s.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Theirs') returning id::text", s.otherID)
	closings := s.MailboxID

	// The default mailbox first. Staff may ask, another firm gets its own.
	s.want(t, 200, `[{"id":"`+closings+`","name":"Closings mailbox","account":"`+testkit.MailboxAddress+`","status":"connected","isDefault":true},`+
		`{"id":"`+bank+`","name":"Bank","account":"bank@firm.example","status":"connected","isDefault":false}]`, testkit.StaffEmail, "GET", "/v1/mailboxes", nil)
	if body := s.want(t, 200, `"name":"Theirs","account":null,"status":"not_connected"`, otherAdmin, "GET", "/v1/mailboxes", nil); strings.Contains(body, bank) || strings.Contains(body, closings) {
		t.Errorf("another firm sees this firm's mailboxes: %s", body)
	}

	// Not a mailbox of the firm: another firm's, Clio, nobody's, and no id at all.
	for _, path := range []string{"/v1/daily-report", "/v1/review-items", "/v1/email-alerts", "/v1/email-replies", "/v1/conversations"} {
		for _, id := range []string{theirs, s.ClioID, absent, "x", "%27"} {
			s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", path+"?mailbox="+id, nil)
		}
	}

	report := core.DailyReport{
		Date: core.MustDate("2026-12-23"), Checking: 1,
		Counts:    core.ReportCounts{TasksRetrieved: 9, FollowUpsKept: 3, FollowUpsSkipped: 2, FollowUpsNotProcessed: 1},
		Errors:    []core.ReportError{{Source: "Clio", Message: "c"}, {Source: "Gmail", Message: "g", MailboxID: closings}, {Source: "Gmail", Message: "b", MailboxID: bank}},
		Responses: []core.ReportResponse{{ID: "resp-1", MailboxID: bank}}, StaffEngaged: []core.ReportEngagement{{ID: "eng-1", MailboxID: closings}},
		Reminders: []core.ReportReminder{{ID: "rem-1", MailboxID: closings, Label: core.LabelTaskDraft}, {ID: "rem-2", MailboxID: bank, Label: core.LabelTaskDraft}},
		CallTasks: []core.ReportCallTask{{ID: "call-1", MailboxID: bank, State: "proposed"}},
		// The second names no mailbox: the firm had no default mailbox when it was written.
		Exceptions: []core.ReportException{{ID: "exc-1", Kind: "no_thread", MailboxID: bank}, {ID: "exc-2", Kind: "person_unclear"}},
		Mailboxes: []core.ReportMailbox{
			{MailboxID: closings, Checking: 1, Counts: core.ReportCounts{FollowUpsKept: 2, FollowUpsSkipped: 2}},
			{MailboxID: bank, Counts: core.ReportCounts{FollowUpsKept: 1, FollowUpsNotProcessed: 1}},
		},
	}
	save := func(r core.DailyReport) {
		t.Helper()
		body, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		s.exec(t, "update daily_runs set report = $1 where firm_id = $2", body, s.FirmID)
	}
	// lines lists what a report holds, by the ids of its lines and the messages of its errors.
	lines := func(mailbox string) (string, core.DailyReport) {
		t.Helper()
		var r core.DailyReport
		if err := json.Unmarshal([]byte(s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/daily-report"+mailbox, nil)), &r); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, e := range r.Errors {
			ids = append(ids, e.Message)
		}
		for _, l := range r.Responses {
			ids = append(ids, l.ID)
		}
		for _, l := range r.StaffEngaged {
			ids = append(ids, l.ID)
		}
		for _, l := range r.Reminders {
			ids = append(ids, l.ID)
		}
		for _, l := range r.CallTasks {
			ids = append(ids, l.ID)
		}
		for _, l := range r.Exceptions {
			ids = append(ids, l.ID)
		}
		return strings.Join(ids, " "), r
	}

	save(report)
	for _, c := range []struct {
		name, mailbox, want string
		checking            int
		counts              core.ReportCounts
		shares              int
	}{
		{"every mailbox", "", "c g b resp-1 eng-1 rem-1 rem-2 call-1 exc-1 exc-2", 1, report.Counts, 2},
		// A failure of Clio concerns every mailbox, one of Gmail its own mailbox. The line that
		// names no mailbox is the default mailbox's. The tasks read are the whole firm's.
		{"the default mailbox", "?mailbox=" + closings, "c g eng-1 rem-1 exc-2", 1, core.ReportCounts{TasksRetrieved: 9, FollowUpsKept: 2, FollowUpsSkipped: 2}, 1},
		{"the other mailbox", "?mailbox=" + bank, "c b resp-1 rem-2 call-1 exc-1", 0, core.ReportCounts{TasksRetrieved: 9, FollowUpsKept: 1, FollowUpsNotProcessed: 1}, 1},
	} {
		if got, r := lines(c.mailbox); got != c.want || r.Checking != c.checking || r.Counts != c.counts || len(r.Mailboxes) != c.shares {
			t.Errorf("%s: %q, %d being checked, %+v, %d shares; want %q, %d, %+v, %d", c.name, got, r.Checking, r.Counts, len(r.Mailboxes), c.want, c.checking, c.counts, c.shares)
		}
	}

	// A report from the time when one mailbox did all the work names no mailbox anywhere.
	old := report
	old.Mailboxes, old.Errors = nil, []core.ReportError{{Source: "Gmail", Message: "g"}}
	old.Responses, old.StaffEngaged, old.CallTasks, old.Exceptions = nil, nil, nil, nil
	old.Reminders = []core.ReportReminder{{ID: "rem-1", Label: core.LabelTaskDraft}}
	save(old)
	if got, r := lines("?mailbox=" + closings); got != "g rem-1" || r.Counts != report.Counts || r.Checking != 1 {
		t.Errorf("an old report for the default mailbox: %q %+v", got, r)
	}
	if got, r := lines("?mailbox=" + bank); got != "g" || r.Counts != (core.ReportCounts{TasksRetrieved: 9}) || r.Checking != 0 {
		t.Errorf("an old report for another mailbox: %q %+v", got, r)
	}

	// The review queue. Two of the four items are in the default mailbox, and two name none.
	s.exec(t, "update review_items set integration_id = $1 where number = $2", bank, strings.TrimPrefix(s.manual, "R-"))
	queue := func(mailbox string) string {
		t.Helper()
		var items []struct {
			ID        string
			MailboxID *string
		}
		if err := json.Unmarshal([]byte(s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/review-items"+mailbox, nil)), &items); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, item := range items {
			owner := "none"
			if item.MailboxID != nil {
				owner = map[string]string{closings: "closings", bank: "bank"}[*item.MailboxID]
			}
			ids = append(ids, item.ID+":"+owner)
		}
		slices.Sort(ids)
		return strings.Join(ids, " ")
	}
	all := []string{s.change + ":closings", s.check + ":closings", s.match + ":none", s.manual + ":bank"}
	slices.Sort(all)
	if got := queue(""); got != strings.Join(all, " ") {
		t.Errorf("every mailbox: %s", got)
	}
	if got := queue("?mailbox=" + bank); got != s.manual+":bank" {
		t.Errorf("the other mailbox: %s", got)
	}
	inDefault := []string{s.change + ":closings", s.check + ":closings", s.match + ":none"}
	slices.Sort(inDefault)
	if got := queue("?mailbox=" + closings); got != strings.Join(inDefault, " ") {
		t.Errorf("the default mailbox: %s", got)
	}
}
