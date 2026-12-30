package api

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

// link makes a conversation of the site's mailbox the matter's, with the summary of what the
// stand-in mailbox holds.
func (s *site) link(t *testing.T, threadID string) string {
	t.Helper()
	ctx := context.Background()
	mailbox, err := s.Connectors.Gmail(ctx, s.FirmID, s.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := mailbox.Thread(ctx, threadID)
	if err != nil {
		t.Fatal(err)
	}
	s.InFirm(t, func(tx pgx.Tx) error {
		who, err := store.LoadSenders(ctx, tx, s.MailboxID, thread)
		if err != nil {
			return err
		}
		if err := store.LinkThread(ctx, tx, store.ThreadLink{IntegrationID: s.MailboxID, ThreadID: threadID, MatterID: s.matterID,
			Method: rules.MatchMatterNumber, Confidence: 0.95}); err != nil {
			return err
		}
		_, err = store.SaveThreadSummary(ctx, tx, s.MailboxID, threadID, rules.Summarise(thread, who.Mailbox, []string{testkit.MailboxAddress}, who.Staff, who.Ours))
		return err
	})
	return s.one(t, "select id::text from matter_threads where provider_thread_id = $1 and integration_id = $2", threadID, s.MailboxID)
}

// PRD FR-17: a matter with two or more conversations is listed with who is in them, and a
// person says what they are: reviewed, separate on purpose, or not this matter's.
func TestTheConversationsOfAMatter(t *testing.T) {
	s := newSite(t)
	s.fill(t) // the matter has two conversations with Dana Pike, and someone kept them separate
	list := func(email, query string) []conversationAnswer {
		t.Helper()
		return read[[]conversationAnswer](t, s, email, "/v1/conversations"+query)
	}
	page := "/v1/conversations/" + s.matterID
	decide := func(status int, want, email string, body map[string]any) {
		t.Helper()
		s.want(t, status, want, email, "POST", page+"/decision", body)
	}

	got := list(testkit.StaffEmail, "")
	if len(got) != 1 {
		t.Fatalf("list: %+v", got)
	}
	m := got[0]
	// Two unknown senders may be two people, and both conversations are going on: high.
	if m.MatterID != s.matterID || m.Matter != "2026-0377" || m.Threads != 2 || m.Hidden != 0 || m.Confidence != rules.OverlapHigh ||
		!strings.Contains(m.Reason, dana.Email) || m.Status != "keep_separate" || m.LastMessageAt == nil ||
		fmt.Sprint(m.Participants) != "["+dana.Email+" lee@pike-law.example]" || fmt.Sprint(m.Subjects) != "[Closing date Survey]" {
		t.Errorf("the matter in the list: %+v", m)
	}
	if senders := fmt.Sprint(m.Senders); senders != "[{delegation "+testkit.StaffEmail+" "+testkit.StaffEmail+"} {unknown  "+testkit.MailboxAddress+"}]" {
		t.Errorf("senders: %s", senders)
	}
	if body := s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/conversations", nil); strings.Contains(body, "Next week.") || strings.Contains(body, "January 8") {
		t.Error("the list holds email text")
	}

	detail := read[conversationDetail](t, s, testkit.StaffEmail, page)
	if len(detail.Conversations) != 2 || detail.DecidedBy != testkit.AdminEmail || detail.DecidedAt == nil {
		t.Fatalf("the matter's page: %+v", detail)
	}
	first, second := detail.Conversations[0], detail.Conversations[1]
	if first.Subject != "Closing date" || len(first.Thread) != 1 || first.Thread[0].SentBy == nil || first.Thread[0].SentBy.How != rules.SentDelegation ||
		first.Mailbox != "Closings mailbox" || first.How == "" || first.Unavailable != "" {
		t.Errorf("the latest conversation: %+v", first)
	}
	// Without our draft, and with what Clio and the users say about the people in it.
	if len(second.Thread) != 2 || second.Thread[1].SentBy != nil || second.Messages != 2 ||
		fmt.Sprint(second.Participants) != "[{"+testkit.MailboxAddress+"   true} {"+dana.Email+"   false} {lee@pike-law.example   false}]" {
		t.Errorf("the first conversation: %+v", second)
	}

	// Refused: an action that is none, and a conversation that is not this matter's.
	decide(422, `"action"`, testkit.StaffEmail, map[string]any{"action": "merge"})
	decide(422, `"conversations"`, testkit.StaffEmail, map[string]any{"action": "not_related"})
	decide(422, `"conversations":"Choose conversations of this matter."`, testkit.StaffEmail, map[string]any{"action": "not_related", "conversations": []string{absent}})

	// A third conversation joins: what was kept separate needs a look again.
	third := s.link(t, s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{{Email: "title@abstract.example"}}, Subject: "Title report",
		Text: "Please send it.", Labels: []string{"SENT"}}))
	if m = list(testkit.StaffEmail, "")[0]; m.Threads != 3 || m.Status != "open" {
		t.Errorf("after a third conversation: %+v", m)
	}
	decide(204, "", testkit.StaffEmail, map[string]any{"action": "reviewed"})
	if m = list(testkit.StaffEmail, "")[0]; m.Status != "reviewed" {
		t.Errorf("after the review: %+v", m)
	}
	decide(204, "", testkit.StaffEmail, map[string]any{"action": "reopen"})
	if m = list(testkit.StaffEmail, "")[0]; m.Status != "open" {
		t.Errorf("opened again: %+v", m)
	}

	// The same conversation in a second mailbox of the firm is counted once, and named.
	bank := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
		values ($1, 'gmail', 'Bank', 'connected', 'bank@firm.example') returning id::text`, s.FirmID)
	s.exec(t, `insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence, subject, people, message_ids, message_count, last_message_at, summarised_at)
		select firm_id, $1, 'copy-in-bank', matter_id, link_method, link_confidence, subject, people, message_ids, message_count, last_message_at, now()
		from matter_threads where id = $2`, bank, third)
	if m = list(testkit.AdminEmail, "")[0]; m.Threads != 3 {
		t.Errorf("with a copy in a second mailbox: %+v", m)
	}
	for _, c := range read[conversationDetail](t, s, testkit.AdminEmail, page).Conversations {
		// Whichever of the two mailboxes shows it, the other is named.
		in := c.Mailbox + " " + fmt.Sprint(c.AlsoIn)
		if copied := in == "Bank [Closings mailbox]" || in == "Closings mailbox [Bank]"; (c.Subject == "Title report") != copied {
			t.Errorf("%s is in %s", c.Subject, in)
		}
	}
	// Narrowed to that mailbox: its one conversation, and a count of the rest.
	if m = list(testkit.AdminEmail, "?mailbox="+bank)[0]; m.Threads != 1 || m.Hidden != 2 || fmt.Sprint(m.Subjects) != "[Title report]" {
		t.Errorf("narrowed to the second mailbox: %+v", m)
	}

	// A staff member who is limited to that mailbox gets no more than that count (DECISIONS 11.6).
	limit := func(ids ...string) {
		t.Helper()
		s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/users/"+s.StaffID+"/mailboxes", map[string]any{"all": false, "mailboxes": append([]string{}, ids...)})
	}
	limit(bank)
	if m = list(testkit.StaffEmail, "")[0]; m.Threads != 1 || m.Hidden != 2 || strings.Contains(fmt.Sprint(m), dana.Email) || strings.Contains(fmt.Sprint(m), "Survey") {
		t.Errorf("limited to the second mailbox: %+v", m)
	}
	if detail = read[conversationDetail](t, s, testkit.StaffEmail, page); len(detail.Conversations) != 1 || detail.Conversations[0].MailboxID != bank {
		t.Errorf("the page of a limited staff member: %+v", detail.Conversations)
	}
	// A conversation of a mailbox they may not see is not theirs to take off the matter.
	decide(422, `"conversations"`, testkit.StaffEmail, map[string]any{"action": "not_related", "conversations": []string{first.ID}})
	limit()
	if got := list(testkit.StaffEmail, ""); len(got) != 0 {
		t.Errorf("limited to no mailbox: %+v", got)
	}
	_, nobodys := s.call(t, testkit.StaffEmail, "GET", "/v1/conversations/"+absent, nil)
	if status, answer := s.call(t, testkit.StaffEmail, "GET", page, nil); status != 404 || answer != nobodys {
		t.Errorf("the page of a matter in no mailbox of theirs: %d %s", status, answer)
	}
	decide(404, `"not_found"`, testkit.StaffEmail, map[string]any{"action": "reviewed"})
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/conversations?mailbox="+s.MailboxID, nil)

	// "Not this matter's" takes a conversation off the matter, with its copy in the other mailbox.
	decide(204, "", testkit.AdminEmail, map[string]any{"action": "not_related", "conversations": []string{third}})
	if n := s.one(t, "select count(*)::text from matter_threads where state = 'not_related'"); n != "2" {
		t.Errorf("%s conversations were taken off the matter, want the one and its copy", n)
	}
	if m = list(testkit.AdminEmail, "")[0]; m.Threads != 2 || m.Hidden != 0 {
		t.Errorf("after one was taken off: %+v", m)
	}
	// With one conversation left the matter is no longer listed.
	decide(204, "", testkit.AdminEmail, map[string]any{"action": "not_related", "conversations": []string{first.ID}})
	if got := list(testkit.AdminEmail, ""); len(got) != 0 {
		t.Errorf("with one conversation left: %+v", got)
	}
	s.want(t, 404, `"not_found"`, testkit.AdminEmail, "GET", page, nil)

	// Who decided what, without a word of the emails.
	records := s.one(t, "select string_agg(summary, ' / ' order by created_at, id) from audit_events where event_type like 'conversation.%'")
	want := "The 3 conversations of matter 2026-0377 were marked as reviewed. / The 3 conversations of matter 2026-0377 were opened again. / " +
		"1 conversation taken off matter 2026-0377: not this matter's. / 1 conversation taken off matter 2026-0377: not this matter's."
	if records != want {
		t.Errorf("audit records: %s", records)
	}

	// Another firm sees none of it.
	if got := list(otherAdmin, ""); len(got) != 0 {
		t.Errorf("another firm's list: %+v", got)
	}
}

// A matter that Clio marks closed is not listed: nobody needs to sort its conversations.
func TestAClosedMattersConversationsAreNotListed(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.exec(t, "update matters set status = 'Closed' where id = $1", s.matterID)
	if body := s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/conversations", nil); body != "[]\n" {
		t.Errorf("the list: %s", body)
	}
	s.want(t, 404, `"not_found"`, testkit.StaffEmail, "GET", "/v1/conversations/"+s.matterID, nil)
}

// PRD FR-17: from the matter's page a person asks for the context of conversations, and for one
// new conversation with people who are in them. The API records the wish and queues the work.
// It writes nothing to Gmail itself, and it lets nobody be written to who is not in the chosen
// conversations.
func TestANewConversationIsAskedForFromTheMattersPage(t *testing.T) {
	s := newSite(t)
	s.fill(t) // the matter has two conversations with Dana Pike
	page := "/v1/conversations/" + s.matterID
	detail := func() conversationDetail {
		t.Helper()
		return read[conversationDetail](t, s, testkit.StaffEmail, page)
	}
	before := detail()
	if before.Context.State != "none" || before.NewThread.State != "none" || len(before.Conversations) != 2 {
		t.Fatalf("before: %+v %+v", before.Context, before.NewThread)
	}
	both := []string{before.Conversations[0].ID, before.Conversations[1].ID}

	// The context.
	s.want(t, 422, `"conversations":"Choose conversations of this matter."`, testkit.StaffEmail, "POST", page+"/context", map[string]any{"conversations": []string{absent}})
	s.want(t, 204, "", testkit.StaffEmail, "POST", page+"/context", map[string]any{"conversations": both[:1]})
	if c := detail().Context; c.State != "writing" || fmt.Sprint(c.Conversations) != fmt.Sprint(both[:1]) || c.Text != "" {
		t.Errorf("after asking for the context: %+v", c)
	}
	if n := s.Jobs(t, "conversation_context", "available"); n != 1 {
		t.Errorf("%d context jobs", n)
	}
	if n := len(s.AI.Requests()); n != 0 {
		t.Errorf("the API itself asked the AI %d times", n)
	}

	// The new conversation. Each refusal names the field.
	ask := func(status int, want string, change func(map[string]any)) {
		t.Helper()
		body := map[string]any{"conversations": both, "to": []string{dana.Email, testkit.MailboxAddress}, "cc": []string{"lee@pike-law.example"},
			"subject": " 2026-0377: one conversation ", "text": "Dear Counsel,\n\nPlease use this conversation.", "mailboxId": s.MailboxID}
		if change != nil {
			change(body)
		}
		s.want(t, status, want, testkit.StaffEmail, "POST", page+"/new-thread", body)
	}
	ask(422, `"to":"Choose people who are in the chosen conversations."`, func(b map[string]any) { b["to"] = []string{"stranger@elsewhere.example"} })
	ask(422, `"cc":"Choose people who are in the chosen conversations."`, func(b map[string]any) { b["cc"] = []string{"stranger@elsewhere.example"} })
	// Lee is in the other conversation only.
	ask(422, `"cc"`, func(b map[string]any) { b["conversations"] = both[:1] })
	ask(422, `"to":"Choose at least one person to write to."`, func(b map[string]any) { b["to"] = []string{testkit.MailboxAddress} })
	ask(422, `"subject"`, func(b map[string]any) { b["subject"] = "One\r\nBcc: stranger@elsewhere.example" })
	ask(422, `"conversations":"Choose conversations of this matter."`, func(b map[string]any) { b["conversations"] = []string{absent} })
	ask(422, `"mailboxId":"Choose a connected mailbox."`, func(b map[string]any) { b["mailboxId"] = absent })
	if n := s.Jobs(t, "conversation_new_thread", "available"); n != 0 || detail().Status != "keep_separate" {
		t.Fatalf("a refused request left %d jobs", n)
	}

	ask(204, "", nil)
	after := detail()
	n := after.NewThread
	if after.Status != "consolidation_requested" || n.State != "drafting" || n.Mailbox != "Closings mailbox" || n.Subject != "2026-0377: one conversation" ||
		fmt.Sprint(n.To) != "["+dana.Email+"]" || fmt.Sprint(n.Cc) != "[lee@pike-law.example]" || len(n.Conversations) != 2 || n.RequestedBy != testkit.StaffEmail {
		t.Errorf("after asking: %s %+v", after.Status, n)
	}
	if jobs := s.Jobs(t, "conversation_new_thread", "available"); jobs != 1 {
		t.Errorf("%d jobs", jobs)
	}
	// Asked twice: the first one stands.
	ask(409, `"already_requested"`, nil)
	if jobs := s.Jobs(t, "conversation_new_thread", "available"); jobs != 1 {
		t.Errorf("%d jobs after asking twice", jobs)
	}
	if got := read[[]conversationAnswer](t, s, testkit.StaffEmail, "/v1/conversations"); len(got) != 1 || got[0].Status != "consolidation_requested" {
		t.Errorf("the list: %+v", got)
	}
	// The API wrote nothing to Gmail: the draft is the worker's, inside business hours.
	if len(s.Mailbox.Drafts())+len(s.Mailbox.Sent()) != 1 { // the site's own draft of a reminder
		t.Errorf("drafts %d, sent %d", len(s.Mailbox.Drafts()), len(s.Mailbox.Sent()))
	}
	summary := s.one(t, "select summary from audit_events where event_type = 'conversation.new_requested'")
	if summary != "One new conversation was asked for matter 2026-0377, in place of 2 conversations, to 2 recipients, as a draft in the mailbox Closings mailbox." {
		t.Errorf("the audit record: %s", summary)
	}
	if strings.Contains(summary, "Dear Counsel") || s.one(t, "select count(*)::text from audit_events a where a::text like '%Dear Counsel%'") != "0" {
		t.Error("the audit log holds the email's text")
	}

	// A staff member who may not see every conversation it came from is told neither the context
	// nor whom the new conversation is to (DECISIONS 15.7).
	bank := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
		values ($1, 'gmail', 'Bank', 'connected', 'bank@firm.example') returning id::text`, s.FirmID)
	s.exec(t, `insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence, subject, message_ids, message_count, last_message_at, summarised_at)
		select firm_id, $1, 'only-in-bank', matter_id, link_method, link_confidence, 'Payoff', '{<payoff@bank.example>}', 1, now(), now()
		from matter_threads where id = $2`, bank, both[0])
	s.exec(t, "update matter_conversations set context_state = 'ready', context_text = 'The seller agreed to January 8.'")
	whole := read[conversationDetail](t, s, testkit.AdminEmail, page)
	if whole.Context.Text != "The seller agreed to January 8." || whole.NewThread.Subject == "" || len(whole.Conversations) != 3 {
		t.Errorf("for a person who sees every mailbox: %+v %+v", whole.Context, whole.NewThread)
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/users/"+s.StaffID+"/mailboxes", map[string]any{"all": false, "mailboxes": []string{bank}})
	body := s.want(t, 200, "", testkit.StaffEmail, "GET", page, nil)
	limited := detail()
	if len(limited.Conversations) != 1 || limited.Context.State != "none" || limited.NewThread.State != "drafting" ||
		strings.Contains(body, "January 8") || strings.Contains(body, dana.Email) || strings.Contains(body, "one conversation") {
		t.Errorf("for a person limited to another mailbox: %s", body)
	}
}
