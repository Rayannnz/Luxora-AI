package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// A deleted mailbox leaves the report: its lines, its share, and its part of the firm's counts.
// What is another mailbox's, or no mailbox's, stays, and no list becomes null.
func TestAReportWithoutAMailbox(t *testing.T) {
	r := DailyReport{
		Checking:   3,
		Counts:     ReportCounts{TasksRetrieved: 9, FollowUpsKept: 5, FollowUpsSkipped: 2, FollowUpsNotProcessed: 1},
		Errors:     []ReportError{{Source: "Gmail", Message: "gone", MailboxID: "a"}, {Source: "Clio", Message: "stays"}},
		Reminders:  []ReportReminder{{ID: "rem-1", Person: "GONE", MailboxID: "a"}, {ID: "rem-2", Person: "stays", MailboxID: "b"}},
		Exceptions: []ReportException{{ID: "exc-1", Matter: "GONE", MailboxID: "a"}, {ID: "exc-2", Matter: "stays"}},
		Mailboxes: []ReportMailbox{
			{MailboxID: "a", Checking: 2, Counts: ReportCounts{FollowUpsKept: 3, FollowUpsSkipped: 1, FollowUpsNotProcessed: 1}},
			{MailboxID: "b", Checking: 1, Counts: ReportCounts{FollowUpsKept: 2, FollowUpsSkipped: 1}},
		},
	}
	r.WithoutMailbox("a")
	body, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	got := string(body)
	if r.Checking != 1 || r.Counts != (ReportCounts{TasksRetrieved: 9, FollowUpsKept: 2, FollowUpsSkipped: 1}) {
		t.Errorf("checking %d, counts %+v", r.Checking, r.Counts)
	}
	if strings.Contains(got, "GONE") || strings.Contains(got, `"mailboxId":"a"`) || strings.Count(got, "stays") != 3 || len(r.Mailboxes) != 1 {
		t.Errorf("the lines: %s", got)
	}
	if strings.Contains(got, "null") {
		t.Errorf("a list is null: %s", got)
	}
}
