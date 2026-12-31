package api

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/testkit"
)

// DECISIONS.md 11.6: an administrator limits a staff member to chosen mailboxes. The API then
// holds back the rest: it is not for the screen to hide it.
func TestAStaffMemberSeesOnlyTheirMailboxes(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	closings := s.MailboxID
	bank := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
		values ($1, 'gmail', 'Bank', 'connected', 'bank@firm.example') returning id::text`, s.FirmID)
	theirs := s.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Theirs') returning id::text", s.otherID)
	s.exec(t, `insert into email_threads (firm_id, integration_id, provider_thread_id, subject, from_email, incoming_message_id, incoming_at, waiting, unread)
		values ($1, $2, 't-bank', 'In the bank mailbox', 'dana@pike-law.example', 'm-1', $3, true, true)`, s.FirmID, bank, morning.Add(-2*time.Hour))
	s.exec(t, "update review_items set integration_id = $1 where number = $2", bank, strings.TrimPrefix(s.manual, "R-"))
	body, err := json.Marshal(core.DailyReport{
		Date: core.MustDate("2026-12-23"), Checking: 3,
		Counts:    core.ReportCounts{TasksRetrieved: 9, FollowUpsKept: 3, FollowUpsSkipped: 2, FollowUpsNotProcessed: 1},
		Errors:    []core.ReportError{{Source: "Clio", Message: "c"}, {Source: "Gmail", Message: "g", MailboxID: closings}, {Source: "Gmail", Message: "b", MailboxID: bank}},
		Reminders: []core.ReportReminder{{ID: "rem-1", MailboxID: closings, Label: core.LabelTaskDraft}, {ID: "rem-2", MailboxID: bank, Label: core.LabelTaskDraft}},
		// The second names no mailbox: it is the default mailbox's.
		Exceptions: []core.ReportException{{ID: "exc-1", Kind: "no_thread", MailboxID: bank}, {ID: "exc-2", Kind: "person_unclear"}},
		Mailboxes: []core.ReportMailbox{
			{MailboxID: closings, Checking: 2, Counts: core.ReportCounts{FollowUpsKept: 2, FollowUpsSkipped: 2}},
			{MailboxID: bank, Checking: 1, Counts: core.ReportCounts{FollowUpsKept: 1, FollowUpsNotProcessed: 1}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.exec(t, "update daily_runs set report = $1 where firm_id = $2", body, s.FirmID)

	path := "/v1/users/" + s.StaffID + "/mailboxes"
	limit := func(all bool, ids ...string) map[string]any {
		return map[string]any{"all": all, "mailboxes": append([]string{}, ids...)}
	}
	// sees is everything the person gets: the mailboxes, the lines of the report with its counts,
	// and the items of the queue.
	sees := func(email, query string) string {
		t.Helper()
		var boxes []struct{ Name string }
		var report core.DailyReport
		var items []struct{ ID string }
		for path, into := range map[string]any{"/v1/mailboxes": &boxes, "/v1/daily-report" + query: &report, "/v1/review-items" + query: &items} {
			if err := json.Unmarshal([]byte(s.want(t, 200, "", email, "GET", path, nil)), into); err != nil {
				t.Fatal(err)
			}
		}
		var out []string
		for _, b := range boxes {
			out = append(out, b.Name)
		}
		out = append(out, "|")
		for _, e := range report.Errors {
			out = append(out, e.Message)
		}
		for _, l := range report.Reminders {
			out = append(out, l.ID)
		}
		for _, l := range report.Exceptions {
			out = append(out, l.ID)
		}
		c := report.Counts
		out = append(out, "|", strings.Join([]string{strconv.Itoa(c.TasksRetrieved), strconv.Itoa(c.FollowUpsKept), strconv.Itoa(c.FollowUpsSkipped), strconv.Itoa(c.FollowUpsNotProcessed), strconv.Itoa(report.Checking), strconv.Itoa(len(report.Mailboxes))}, ","), "|")
		var ids []string
		for _, item := range items {
			ids = append(ids, map[string]string{s.change: "change", s.check: "check", s.match: "match", s.manual: "manual"}[item.ID])
		}
		slices.Sort(ids)
		return strings.Join(append(out, ids...), " ")
	}
	const everything = "Closings mailbox Bank | c g b rem-1 rem-2 exc-1 exc-2 | 9,3,2,1,3,2 | change check manual match"

	// Nobody is limited until an administrator says so.
	if got := sees(testkit.StaffEmail, ""); got != everything {
		t.Fatalf("staff, not limited: %s", got)
	}

	// Who may limit whom, and to what.
	s.want(t, 403, "administrators_only", testkit.StaffEmail, "PUT", path, limit(false, bank))
	s.want(t, 404, `"not_found"`, otherAdmin, "PUT", path, limit(false))
	s.want(t, 422, `"mailboxes":"Choose mailboxes of this firm."`, testkit.AdminEmail, "PUT", path, limit(false, theirs))
	s.want(t, 422, `"mailboxes":"Choose mailboxes of this firm."`, testkit.AdminEmail, "PUT", path, limit(false, bank, s.ClioID))
	s.want(t, 422, `"mailboxes":"Choose mailboxes of this firm."`, testkit.AdminEmail, "PUT", path, limit(false, "x"))
	s.want(t, 422, `"all":"An administrator always sees every mailbox.`, testkit.AdminEmail, "PUT", "/v1/users/"+s.AdminID+"/mailboxes", limit(false, bank))
	if got := sees(testkit.StaffEmail, ""); got != everything || s.one(t, "select count(*)::text from user_mailboxes") != "0" {
		t.Fatalf("after refused requests: %s", got)
	}

	// Limited to the second mailbox: its lines and counts, Clio's failure and its own, its item.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path, limit(false, bank, strings.ToUpper(bank)))
	const onlyBank = "Bank | c b rem-2 exc-1 | 9,1,0,1,1,1 | manual"
	for _, query := range []string{"", "?mailbox=" + bank} {
		if got := sees(testkit.StaffEmail, query); got != onlyBank {
			t.Errorf("limited to the second mailbox, %q: %s", query, got)
		}
	}
	// The other mailbox is not there for them, and neither is what is in it. The answer for an
	// item of that mailbox is the answer for an item that nobody has.
	for _, mailbox := range []string{closings, theirs} {
		s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/daily-report?mailbox="+mailbox, nil)
		s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/review-items?mailbox="+mailbox, nil)
	}
	// The email dashboard and the email replies hold their mailbox's conversations only, and the
	// email of a conversation in the other mailbox is not there to be previewed.
	for _, path := range []string{"/v1/email-alerts", "/v1/email-replies"} {
		s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", path+"?mailbox="+closings, nil)
		if body := s.want(t, 200, `"name":"Bank"`, testkit.StaffEmail, "GET", path, nil); strings.Contains(body, "Closings mailbox") || strings.Contains(body, "Survey") {
			t.Errorf("%s shows another mailbox: %s", path, body)
		}
	}
	s.want(t, 200, "In the bank mailbox", testkit.StaffEmail, "GET", "/v1/email-replies", nil)
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/email-alerts/"+s.emailThread+"/preview", nil)
	_, nobodys := s.call(t, testkit.StaffEmail, "GET", "/v1/review-items/R-999999", nil)
	// The item that names no mailbox is the default mailbox's, which is not theirs.
	for _, id := range []string{s.change, s.check, s.match} {
		if status, answer := s.call(t, testkit.StaffEmail, "GET", "/v1/review-items/"+id, nil); status != 404 || answer != nobodys {
			t.Errorf("an item of another mailbox: %d %s", status, answer)
		}
		for _, action := range []string{"approve", "reject", "no_match", "reviewed"} {
			s.want(t, 404, `"not_found"`, testkit.StaffEmail, "POST", "/v1/review-items/"+id+"/decision", map[string]string{"action": action})
		}
	}
	// The matter's two conversations lie in the other mailbox: the matter is not there for them.
	if body := s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/conversations", nil); body != "[]\n" {
		t.Errorf("the conversations of a mailbox that is not theirs: %s", body)
	}
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/conversations/"+s.matterID, nil)
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "POST", "/v1/conversations/"+s.matterID+"/decision", map[string]string{"action": "reviewed"})
	// Nor can they have its emails read to the AI, or write to its people.
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "POST", "/v1/conversations/"+s.matterID+"/context", map[string]any{"conversations": []string{absent}})
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "POST", "/v1/conversations/"+s.matterID+"/new-thread", map[string]any{
		"conversations": []string{absent}, "to": []string{"dana@pike-law.example"}, "subject": "S", "text": "T", "mailboxId": s.MailboxID})
	if n := s.Jobs(t, "conversation_context", "available") + s.Jobs(t, "conversation_new_thread", "available"); n != 0 {
		t.Errorf("%d jobs were queued for a mailbox that is not theirs", n)
	}
	// A follow-up task belongs to the mailbox of its matter: its custom reminder is not shown to
	// them, and the answer to a change is the one for a task that nobody has.
	theirMatter, theirTask := s.copied(t, core.Matter{DisplayNumber: "8"}, core.Task{DueDate: day("2026-12-22")})
	s.exec(t, "update integrations set handles_fields = '{BANK CLOSING}' where id = $1", bank)
	_, bankTask := s.copied(t, core.Matter{DisplayNumber: "9", CustomFields: []core.CustomField{{Name: "BANK CLOSING", Value: "Yes"}}}, core.Task{DueDate: day("2026-12-22")})
	s.want(t, 204, "", testkit.AdminEmail, "PUT", reminderPath(theirTask), remindOn("2026-12-28"))
	_, noTask := s.call(t, testkit.StaffEmail, "PUT", reminderPath("999999999"), remindOn("2026-12-28"))
	for _, method := range []string{"PUT", "DELETE"} {
		if answer := s.want(t, 404, `"not_found"`, testkit.StaffEmail, method, reminderPath(theirTask), remindOn("2026-12-29")); answer != noTask {
			t.Errorf("a task of another mailbox: %s", answer)
		}
	}
	if got := s.listed(t, testkit.StaffEmail, theirTask); got != "none, can set false" {
		t.Errorf("the reminder of another mailbox's task: %s", got)
	}
	// The page of its matter, which anyone may open in Clio's name, says no more.
	matter := "/v1/matters/" + theirMatter
	s.want(t, 200, `"reminder":null,"canSetReminder":false`, testkit.StaffEmail, "GET", matter, nil)
	s.want(t, 200, `"reminder":{"on":"2026-12-28"`, testkit.AdminEmail, "GET", matter, nil)
	if got := s.listed(t, testkit.AdminEmail, theirTask); got != "2026-12-28 by "+testkit.AdminEmail+", can set true" {
		t.Errorf("the same task for an administrator: %s", got)
	}
	s.want(t, 204, "", testkit.StaffEmail, "PUT", reminderPath(bankTask), remindOn("2026-12-28"))
	if got := s.listed(t, testkit.StaffEmail, bankTask); got != "2026-12-28 by "+testkit.StaffEmail+", can set true" {
		t.Errorf("a task of their mailbox: %s", got)
	}
	if n := s.one(t, "select count(*)::text from review_items where status = 'pending'"); n != "4" {
		t.Errorf("%s items still wait, want all 4: a refused decision changed one", n)
	}
	// Each is told whether their screens show the whole firm.
	s.want(t, 200, `"allMailboxes":false`, testkit.StaffEmail, "GET", "/v1/me", nil)
	s.want(t, 200, `"allMailboxes":true`, testkit.AdminEmail, "GET", "/v1/me", nil)
	// The administrator sees everything as before, and the Users screen says who is limited.
	if got := sees(testkit.AdminEmail, ""); got != everything {
		t.Errorf("the administrator: %s", got)
	}
	users := s.want(t, 200, `"role":"staff","lastSignInAt":null,"allMailboxes":false,"mailboxes":["`+bank+`"]`, testkit.AdminEmail, "GET", "/v1/users", nil)
	if !strings.Contains(users, `"role":"administrator"`) || strings.Count(users, `"allMailboxes":true,"mailboxes":[]`) != 1 {
		t.Errorf("the administrator on the Users screen: %s", users)
	}
	// Their own item is theirs to open and to decide.
	s.want(t, 200, `"id":"`+s.manual+`"`, testkit.StaffEmail, "GET", "/v1/review-items/"+s.manual, nil)
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/review-items/"+s.manual+"/decision", map[string]string{"action": "reviewed"})

	// Limited to the default mailbox: what names no mailbox comes with it.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path, limit(false, closings))
	if got := sees(testkit.StaffEmail, ""); got != "Closings mailbox | c g rem-1 exc-2 | 9,2,2,0,2,1 | change check match" {
		t.Errorf("limited to the default mailbox: %s", got)
	}
	s.want(t, 200, `"id":"`+s.match+`"`, testkit.StaffEmail, "GET", "/v1/review-items/"+s.match, nil)
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/daily-report?mailbox="+bank, nil)

	// Limited to no mailbox at all: only what concerns the whole firm is left.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path, limit(false))
	if got := sees(testkit.StaffEmail, ""); got != "| c | 9,0,0,0,0,0 |" {
		t.Errorf("limited to no mailbox: %q", got)
	}

	// An administrator sees every mailbox whatever is saved for them, and staff again when the
	// limit is taken away.
	s.exec(t, "update users set role = 'administrator' where id = $1", s.StaffID)
	if got := sees(testkit.StaffEmail, ""); !strings.HasPrefix(got, "Closings mailbox Bank | c g b rem-1 rem-2 exc-1 exc-2 | 9,3,2,1,3,2 |") {
		t.Errorf("made an administrator: %s", got)
	}
	s.exec(t, "update users set role = 'staff' where id = $1", s.StaffID)
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path, limit(true, bank))
	if got := sees(testkit.StaffEmail, ""); !strings.HasPrefix(got, "Closings mailbox Bank | c g b rem-1 rem-2 exc-1 exc-2 | 9,3,2,1,3,2 |") ||
		s.one(t, "select count(*)::text from user_mailboxes") != "0" {
		t.Errorf("after the limit was taken away: %s", got)
	}

	records := s.one(t, "select string_agg(summary, ' / ' order by created_at, id) from audit_events where event_type = 'user.mailboxes_changed'")
	const who = testkit.StaffEmail // the test world names a person by their address
	if records != who+" sees only: Bank. / "+who+" sees only: Closings mailbox. / "+who+" sees no mailbox. / "+who+" sees every mailbox." {
		t.Errorf("audit records: %s", records)
	}
}
