package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/inbox"
	"luxora/backend/internal/testkit"
)

// checked is the check of the mailbox, as far as the email dashboard hears of it: each of the
// conversations is read again, and then Gmail is asked what is unread and what holds a draft.
func (s *site) checked(t *testing.T, threads ...string) {
	t.Helper()
	ctx := context.Background()
	watched := inbox.Deps{Pool: s.DB.App, Clock: s.Clock, Log: slog.New(slog.DiscardHandler)}
	mailbox, err := s.Connectors.Gmail(ctx, s.FirmID, s.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range threads {
		thread, err := mailbox.Thread(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := watched.OnThread(ctx, s.FirmID, s.MailboxID, thread); err != nil {
			t.Fatal(err)
		}
	}
	if err := watched.AfterCheck(ctx, s.FirmID, s.MailboxID, mailbox); err != nil {
		t.Fatal(err)
	}
}

func (s *site) alerts(t *testing.T, email string) (answer emailAlertsAnswer) {
	t.Helper()
	if err := json.Unmarshal([]byte(s.want(t, 200, "", email, "GET", "/v1/email-alerts", nil)), &answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// PRD FR-18: an email is listed while it is unread, unanswered for an hour, and no older than a
// day. It leaves when somebody reads it or the firm answers it.
func TestTheEmailDashboardListsWhatIsUnreadAndUnanswered(t *testing.T) {
	s := newSite(t)
	s.fill(t)

	// Dana's answer of yesterday, in the conversation the firm began: a newer email that waits.
	body := s.want(t, 200, `"counts":{"staff":1,"priority":0,"vip":1,"lead":0}`, testkit.StaffEmail, "GET", "/v1/email-alerts", nil)
	for _, part := range []string{`"responseMinutes":60,"windowHours":24`, `"fromName":"Dana Pike","fromEmail":"dana@pike-law.example","subject":"Re: Survey"`,
		`"matter":{"clioId":"` + s.matter + `","reference":"2026-0377"`, `"kinds":["vip"],"followUp":true`, `"ageMinutes":1440`,
		`"name":"Closings mailbox","address":"closings@firm.example","connected":true`, `"count":1`} {
		if !strings.Contains(body, part) {
			t.Errorf("the dashboard lacks %s: %s", part, body)
		}
	}
	// The link into Gmail goes through Google's account chooser with the mailbox's address, and on
	// to the conversation in that mailbox: Gmail alone would open whichever account is signed in.
	first := s.alerts(t, testkit.StaffEmail).Alerts[0]
	for link, fragment := range map[string]string{first.GmailURL: "all/" + s.threadID, first.GmailSearchURL: "search/rfc822msgid:"} {
		chooser, err := url.Parse(link)
		if err != nil || chooser.Scheme+"://"+chooser.Host+chooser.Path != "https://accounts.google.com/AccountChooser" || chooser.Query().Get("Email") != "closings@firm.example" {
			t.Fatalf("the link does not go through the account chooser with the mailbox's address: %s", link)
		}
		gmail, err := url.Parse(chooser.Query().Get("continue"))
		if err != nil || gmail.Scheme+"://"+gmail.Host+gmail.Path != "https://mail.google.com/mail/" || gmail.Query().Get("authuser") != "closings@firm.example" || !strings.HasPrefix(gmail.Fragment, fragment) {
			t.Errorf("the link does not go on to %s in the mailbox: %s", fragment, chooser.Query().Get("continue"))
		}
	}
	// A mailbox whose address is not known gets the plain link, and an email without a Message-ID
	// no search link at all.
	if got := gmailLink("", "18c2f0a1b2c3d4e5"); got != "https://mail.google.com/mail/?authuser=#all/18c2f0a1b2c3d4e5" {
		t.Errorf("without an address: %s", got)
	}
	if got := gmailSearchLink("closings@firm.example", " <> "); got != "" {
		t.Errorf("without a Message-ID: %s", got)
	}

	// The strip above the list: the connected mailboxes, and the mail of the last day in them.
	totals := func(what string, want alertTotals) {
		t.Helper()
		if got := s.alerts(t, testkit.StaffEmail).Totals; got != want {
			t.Errorf("%s: the totals are %+v, want %+v", what, got, want)
		}
	}
	totals("at the start", alertTotals{Mailboxes: 1, Received: 1, Unread: 1})
	if strings.Contains(body, "Next week.") {
		t.Errorf("the dashboard holds email text: %s", body)
	}

	// A new email is not listed in its first hour.
	lee := core.Address{Name: "Lee Pike", Email: "lee@pike-law.example"}
	fresh := s.Mailbox.AddThread(gmailfake.Message{From: lee, To: []core.Address{office}, Subject: "Payoff letter", Text: "Where is it?", Headers: testkit.Verified(lee)})
	s.checked(t, fresh)
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 1 {
		t.Fatalf("in its first hour: %+v", got.Alerts)
	}
	// It is mail of the last day all the same: the totals count what arrived, not what is late.
	totals("in its first hour", alertTotals{Mailboxes: 1, Received: 2, Unread: 2})
	// After the hour it is, and Dana's is older than a day by then: it has left.
	s.Clock.Advance(61 * time.Minute)
	got := s.alerts(t, testkit.StaffEmail)
	if len(got.Alerts) != 1 || got.Alerts[0].Subject != "Payoff letter" || got.Alerts[0].FollowUp || got.Alerts[0].Matter != nil ||
		len(got.Alerts[0].Kinds) != 0 || got.Alerts[0].AgeMinutes != 61 || got.Counts != (alertCounts{Staff: 1}) {
		t.Fatalf("after an hour: %+v", got)
	}

	totals("after an hour, when Dana's email is older than a day", alertTotals{Mailboxes: 1, Received: 1, Unread: 1})

	// The same address may stand on two lists, and the email is then counted for both. Clio has
	// the address in capitals: a list of contacts does not care.
	inClio := s.Clio.AddContact(core.Contact{Name: "Lee Pike", Email: "Lee@Pike-Law.example"})
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/contacts", map[string]string{"kind": "priority", "clioContactId": inClio})
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/contacts", map[string]string{"kind": "lead", "name": "Lee Pike", "email": " Lee@Pike-Law.example "})
	if got := s.alerts(t, testkit.StaffEmail); got.Counts != (alertCounts{Staff: 1, Priority: 1, Lead: 1}) || strings.Join(got.Alerts[0].Kinds, ",") != "lead,priority" {
		t.Errorf("on two lists: %+v", got)
	}

	// A draft answers nothing. Reading does: the email leaves.
	thread, err := s.Connectors.Gmail(context.Background(), s.FirmID, s.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := thread.Thread(context.Background(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := thread.CreateReplyDraft(context.Background(), conversation.Messages[0], []core.Address{lee}, nil, "On its way."); err != nil {
		t.Fatal(err)
	}
	s.checked(t, fresh)
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 1 {
		t.Errorf("with a draft: %+v", got.Alerts)
	}
	s.Mailbox.PersonReads(conversation.Messages[0].ID)
	s.checked(t)
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 0 {
		t.Errorf("after it was read: %+v", got.Alerts)
	}

	totals("after it was read", alertTotals{Mailboxes: 1, Received: 1, Unread: 0})

	// An email that the firm answers without reading it in this mailbox leaves too.
	answered := s.Mailbox.AddThread(gmailfake.Message{From: lee, To: []core.Address{office}, Subject: "Title report", Text: "Attached.", Headers: testkit.Verified(lee)})
	s.checked(t, answered)
	s.Clock.Advance(2 * time.Hour)
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 1 {
		t.Fatalf("before the answer: %+v", got.Alerts)
	}
	s.Mailbox.AddMessage(answered, gmailfake.Message{From: office, To: []core.Address{lee}, Subject: "Re: Title report", Text: "Thank you.", Labels: []string{"SENT"}})
	s.checked(t, answered)
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 0 {
		t.Errorf("after the answer: %+v", got.Alerts)
	}
	// Answered, and still unread in Gmail: "unread" says what Gmail says, not what waits.
	totals("after the answer", alertTotals{Mailboxes: 1, Received: 2, Unread: 1})
	// A mailbox that is not read counts for nothing: what we know of it is old.
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.MailboxID)
	totals("a mailbox that needs reconnecting", alertTotals{})
	s.exec(t, "update integrations set status = 'connected' where id = $1", s.MailboxID)

	// What we know of a mailbox that is not checked is old. Its emails are not listed.
	waits := s.Mailbox.AddThread(gmailfake.Message{From: lee, To: []core.Address{office}, Subject: "Survey map", Text: "Attached.", Headers: testkit.Verified(lee)})
	s.checked(t, waits)
	s.Clock.Advance(2 * time.Hour)
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 1 {
		t.Fatalf("a connected mailbox: %+v", got.Alerts)
	}
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.MailboxID)
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 0 || len(got.Mailboxes) != 1 || got.Mailboxes[0].Connected {
		t.Errorf("a mailbox that needs reconnecting: %+v", got)
	}

	// Another firm has none of it.
	if got := s.alerts(t, otherAdmin); len(got.Alerts) != 0 || len(got.Mailboxes) != 0 {
		t.Errorf("another firm: %+v", got)
	}
}

// The email of a row is read from Gmail when a person asks, and stays unread there.
func TestPreviewingAnEmail(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	path := "/v1/email-alerts/" + s.emailThread + "/preview"
	s.want(t, 200, `"subject":"Re: Survey","fromName":"Dana Pike","from":"dana@pike-law.example","to":"closings@firm.example","cc":""`, testkit.StaffEmail, "GET", path, nil)
	body := s.want(t, 200, `"body":"Next week.","verified":true,"uncertain":false`, testkit.StaffEmail, "GET", path, nil)
	if strings.Contains(body, "Please send") {
		t.Errorf("the preview holds another email of the conversation: %s", body)
	}
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 1 {
		t.Errorf("a preview marked the email as read: %+v", got.Alerts)
	}
	s.checked(t)
	if got := s.alerts(t, testkit.StaffEmail); len(got.Alerts) != 1 {
		t.Errorf("after a preview and a check: %+v", got.Alerts)
	}

	s.want(t, 404, `"not_found"`, otherAdmin, "GET", path, nil)
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/email-alerts/"+absent+"/preview", nil)
	// A failure of Gmail is said, never shown as an empty email.
	s.Mailbox.FailNext(1, gmailfake.Failure{Status: 500})
	s.want(t, 503, `"gmail_unavailable"`, testkit.StaffEmail, "GET", path, nil)
	s.Mailbox.SetRevoked(true)
	s.want(t, 503, "is not connected, so this email cannot be shown", testkit.StaffEmail, "GET", path, nil)
	s.Mailbox.SetRevoked(false)
	// "Too many requests" passes within seconds: the page asks again before it gives up.
	pauses := gmailPauses
	gmailPauses = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { gmailPauses = pauses })
	s.Mailbox.FailNext(2, gmailfake.Failure{Method: "threads.get", Status: 429})
	s.want(t, 200, `"body":"Next week."`, testkit.StaffEmail, "GET", path, nil)
	s.Mailbox.FailNext(3, gmailfake.Failure{Method: "threads.get", Status: 429})
	s.want(t, 503, "Try again in a moment", testkit.StaffEmail, "GET", path, nil)
	if strings.Contains(s.log.String(), "Next week.") || strings.Contains(s.log.String(), dana.Email) {
		t.Error("the log holds something of the email")
	}
	// The email is gone from the mailbox.
	s.exec(t, "update email_threads set incoming_message_id = 'gone' where id = $1", s.emailThread)
	s.want(t, 404, "no longer in the mailbox", testkit.StaffEmail, "GET", path, nil)
	s.exec(t, "update email_threads set provider_thread_id = 'ffff' where id = $1", s.emailThread)
	s.want(t, 404, "no longer in the mailbox", testkit.StaffEmail, "GET", path, nil)
}

// PRD FR-19: a conversation waits, has a draft, or was answered. A draft never completes it.
func TestTheEmailRepliesSayWhatTheFirmDid(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	states := func() string {
		t.Helper()
		var answer emailRepliesAnswer
		if err := json.Unmarshal([]byte(s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/email-replies", nil)), &answer); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range answer.Replies {
			who := "nobody"
			if r.RepliedBy != nil {
				who = r.RepliedBy.How
			}
			out = append(out, r.Subject+": "+r.State+" by "+who)
		}
		return strings.Join(out, "; ")
	}
	// The firm began the conversation, Dana answered, and a draft of the firm's waits in it.
	if got := states(); got != "Re: Survey: in_progress by unknown" {
		t.Fatalf("with a draft: %s", got)
	}
	// The conversation the firm began and nobody answered is no reply to anyone: it is not listed.
	s.checked(t, s.second)
	if got := states(); got != "Re: Survey: in_progress by unknown" {
		t.Errorf("a conversation without an email from outside: %s", got)
	}

	// The draft is discarded: the conversation waits again.
	for _, d := range s.Mailbox.Drafts() {
		s.Mailbox.PersonDiscards(d.ID)
	}
	s.checked(t)
	if got := states(); got != "Re: Survey: awaiting by unknown" {
		t.Errorf("the draft discarded: %s", got)
	}

	// The firm answers: completed, with the time and who.
	s.Clock.Advance(time.Hour)
	s.Mailbox.AddMessage(s.threadID, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Re: Survey", Text: "Thank you.", Labels: []string{"SENT"},
		Headers: map[string]string{"X-Google-Sender-Delegation": testkit.StaffEmail + " Trusted Delivery"}})
	s.checked(t, s.threadID)
	if got := states(); got != "Re: Survey: completed by delegation" {
		t.Errorf("answered: %s", got)
	}
	s.want(t, 200, `"repliedAt":"2026-12-23T16:00:00Z","repliedBy":{"how":"delegation","name":"sam.lee@firm.example","address":"sam.lee@firm.example"}`, testkit.StaffEmail, "GET", "/v1/email-replies", nil)

	// Dana writes again: it waits again, and the firm's answer stays on record.
	s.Clock.Advance(time.Hour)
	s.Mailbox.AddMessage(s.threadID, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: Survey", Text: "One more thing.", Headers: testkit.Verified(dana)})
	s.checked(t, s.threadID)
	if got := states(); got != "Re: Survey: awaiting by delegation" {
		t.Errorf("a newer email: %s", got)
	}
	if body := s.want(t, 200, `"threadId":"`+s.threadID+`"`, testkit.StaffEmail, "GET", "/v1/email-replies", nil); strings.Contains(body, "One more thing") {
		t.Errorf("the replies hold email text: %s", body)
	}
	s.want(t, 200, `"replies":[]`, otherAdmin, "GET", "/v1/email-replies", nil)

	// What we know of a mailbox that is not checked is old: its conversations are not listed,
	// as on the dashboard, and the mailbox is named as not connected.
	for _, status := range []string{"needs_reconnecting", "not_connected"} {
		s.exec(t, "update integrations set status = $2 where id = $1", s.MailboxID, status)
		if got := states(); got != "" {
			t.Errorf("a mailbox that is %s: %s", status, got)
		}
	}
	s.want(t, 200, `"mailboxes":[]`, testkit.StaffEmail, "GET", "/v1/email-replies", nil)
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", s.MailboxID)
	s.want(t, 200, `"connected":false`, testkit.StaffEmail, "GET", "/v1/email-replies", nil)
	s.exec(t, "update integrations set status = 'connected' where id = $1", s.MailboxID)
	if got := states(); got != "Re: Survey: awaiting by delegation" {
		t.Errorf("connected again: %s", got)
	}
}

// The dashboard of one mailbox, chosen in the switcher or by an administrator's limit, holds that
// mailbox's share: of the emails, of the counts, and of the totals above them.
func TestTheEmailDashboardOfOneMailbox(t *testing.T) {
	s := newSite(t)
	s.fill(t) // Dana's email of yesterday waits in the closings mailbox; she is a VIP client
	bank := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
		values ($1, 'gmail', 'Bank', 'connected', 'bank@firm.example') returning id::text`, s.FirmID)
	for i, unread := range []bool{true, true, false} {
		s.exec(t, `insert into email_threads (firm_id, integration_id, provider_thread_id, subject, from_email, incoming_message_id, incoming_at, waiting, unread)
			values ($1, $2, 't-' || $3::int, 'Payoff', 'loans@bank.example', 'm-' || $3::int, $4, true, $5)`, s.FirmID, bank, i, morning.Add(-2*time.Hour), unread)
	}
	s.exec(t, "insert into watched_contacts (firm_id, kind, name, email) values ($1, 'lead', 'Loans desk', 'Loans@bank.example')", s.FirmID)
	share := func(email, query string) string {
		t.Helper()
		answer := read[emailAlertsAnswer](t, s, email, "/v1/email-alerts"+query)
		out := fmt.Sprintf("%d alerts, counts %v, totals %v", len(answer.Alerts), answer.Counts, answer.Totals)
		for _, m := range answer.Mailboxes {
			out += fmt.Sprintf(", %s %d", m.Name, m.Count)
		}
		return out
	}
	const (
		all          = "3 alerts, counts {3 0 1 2}, totals {2 4 3}, Closings mailbox 1, Bank 2"
		onlyBank     = "2 alerts, counts {2 0 0 2}, totals {1 3 2}, Bank 2"
		onlyClosings = "1 alerts, counts {1 0 1 0}, totals {1 1 1}, Closings mailbox 1"
	)
	check := func(who, email, query, want string) {
		t.Helper()
		if got := share(email, query); got != want {
			t.Errorf("%s %q:\n%s, want\n%s", who, query, got, want)
		}
	}
	check("staff", testkit.StaffEmail, "", all)
	check("staff", testkit.StaffEmail, "?mailbox="+bank, onlyBank)
	check("staff", testkit.StaffEmail, "?mailbox="+s.MailboxID, onlyClosings)
	if got := read[emailRepliesAnswer](t, s, testkit.StaffEmail, "/v1/email-replies?mailbox="+bank); len(got.Replies) != 3 || len(got.Mailboxes) != 1 || got.Mailboxes[0].Count != 3 {
		t.Errorf("the replies of one mailbox: %+v", got)
	}

	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/users/"+s.StaffID+"/mailboxes", map[string]any{"all": false, "mailboxes": []string{bank}})
	check("limited staff", testkit.StaffEmail, "", onlyBank)
	check("limited staff", testkit.StaffEmail, "?mailbox="+bank, onlyBank)
	check("the administrator", testkit.AdminEmail, "", all)
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/users/"+s.StaffID+"/mailboxes", map[string]any{"all": false, "mailboxes": []string{}})
	check("staff with no mailbox", testkit.StaffEmail, "", "0 alerts, counts {0 0 0 0}, totals {0 0 0}")
}

// The email replies hold the latest 500 conversations, by the last email of either side.
func TestTheEmailRepliesHoldTheLatest(t *testing.T) {
	s := newSite(t)
	s.exec(t, `insert into email_threads (firm_id, integration_id, provider_thread_id, subject, from_email, incoming_message_id, incoming_at, waiting, unread)
		select $1, $2, 't-' || n, n::text, 'dana@pike-law.example', 'm-' || n, $3::timestamptz - make_interval(mins => n), true, false from generate_series(1, $4::int) n`,
		s.FirmID, s.MailboxID, morning, mostReplies+1)
	// The firm answered the oldest one a moment ago.
	s.exec(t, "update email_threads set waiting = false, replied_at = $1 where subject = $2::int::text", morning, mostReplies+1)
	got := read[emailRepliesAnswer](t, s, testkit.StaffEmail, "/v1/email-replies").Replies
	if len(got) != mostReplies || got[0].Subject != "501" || got[0].State != "completed" || got[1].Subject != "1" || got[mostReplies-1].Subject != "499" {
		t.Errorf("%d conversations: %s, %s ... %s", len(got), got[0].Subject, got[1].Subject, got[len(got)-1].Subject)
	}
}
