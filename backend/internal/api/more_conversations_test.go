package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

func (s *site) detail(t *testing.T) conversationDetail {
	t.Helper()
	return read[conversationDetail](t, s, testkit.StaffEmail, "/v1/conversations/"+s.matterID)
}

// The people of a conversation are named from Clio's contacts, never from the email.
func TestAMatterNamesItsClientAndThePeopleInIt(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.exec(t, `insert into matter_contacts (firm_id, matter_id, provider_contact_id, name, role, is_client, email) values
		($1, $2, '1', 'Dana  Pike', '', true, ' Dana@pike-law.example '),
		($1, $2, '2', 'Lee Ito', 'Seller Attorney', false, 'lee@pike-law.example'),
		($1, $2, '3', 'Dana Pike', 'Buyer', true, ''), ($1, $2, '4', '', '', true, '')`, s.FirmID, s.matterID)
	for _, c := range []struct{ number, description, label string }{
		{"2026-0377", "Delgado\n purchase", "2026-0377 · Delgado purchase"},
		{"", "Delgado purchase", "Delgado purchase"},
		{"", " ", "Unknown matter"},
	} {
		s.exec(t, "update matters set display_reference = $2, description = $3 where id = $1", s.matterID, c.number, c.description)
		if got := s.detail(t); got.Matter != c.label || got.Number != c.number || got.Client != "Dana Pike" {
			t.Errorf("%q, %q: matter %q, number %q, client %q", c.number, c.description, got.Matter, got.Number, got.Client)
		}
	}
	people := map[string]participantAnswer{}
	for _, c := range s.detail(t).Conversations {
		for _, p := range c.Participants {
			people[p.Email] = p
		}
	}
	if p := people[dana.Email]; p.Name != "Dana Pike" || p.Role != "Client" || p.Firm {
		t.Errorf("a client without a role: %+v", p)
	}
	if p := people["lee@pike-law.example"]; p.Name != "Lee Ito" || p.Role != "Seller Attorney" {
		t.Errorf("a contact with a role: %+v", p)
	}
}

func TestWhyAConversationIsTheMatters(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	for method, part := range map[rules.MatchMethod]string{
		rules.MatchChosen:          "A person chose this matter",
		rules.MatchNewConversation: "from Lexora",
		rules.MatchFollowUp:        "The firm follows up",
		rules.MatchThreadMapping:   "An earlier email",
		rules.MatchMatterNumber:    "The matter's number",
		rules.MatchSenderAddress:   "address belongs to a contact",
		rules.MatchClientName:      "name the matter's client",
		rules.MatchSenderDomain:    "An email of this conversation was matched",
	} {
		s.exec(t, "update matter_threads set link_method = $1", string(method))
		for _, c := range s.detail(t).Conversations {
			if !strings.Contains(c.How, part) {
				t.Errorf("%s: %q, want %q", method, c.How, part)
			}
		}
	}
}

// Where the new conversation stands, and what a matter nobody decided about says.
func TestWhereTheNewConversationStands(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	for _, c := range []struct{ status, draft, state string }{
		{"consolidation_requested", "", "drafting"},
		{"consolidation_requested", "draft-1", "drafted"},
		{"consolidation_completed", "draft-1", "sent"},
		{"open", "", "none"},
	} {
		s.exec(t, "update matter_conversations set status = $1, new_draft_id = nullif($2, ''), new_to = 'null', context_open = 'null'", c.status, c.draft)
		if got := s.detail(t); got.NewThread.State != c.state || got.Status != c.status || got.NewThread.To == nil || got.Context.OpenPoints == nil {
			t.Errorf("%s with draft %q: %s %+v", c.status, c.draft, got.Status, got.NewThread)
		}
	}
	s.exec(t, "delete from matter_conversations")
	if got := s.detail(t); got.Status != "open" || got.DecidedAt != nil || got.NewThread.State != "none" || got.Context.State != "none" || got.Context.Conversations == nil {
		t.Errorf("never decided: %+v", got)
	}
}

// One conversation that is gone from Gmail hides no other, and only so many are read at once.
func TestAConversationThatIsNotShownSaysWhy(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.exec(t, "update matter_threads set provider_thread_id = 'ffff' where provider_thread_id = $1", s.second)
	got := s.detail(t).Conversations
	if len(got) != 2 || got[0].Unavailable != "This conversation is no longer in the mailbox." || len(got[0].Thread) != 0 || got[1].Unavailable != "" || len(got[1].Thread) != 2 {
		t.Errorf("one is gone: %+v", got)
	}

	for i := range maxThreadsRead - 1 {
		s.link(t, s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: fmt.Sprint("Item ", i), Text: "Please confirm.",
			Labels: []string{"SENT"}, SentAt: morning.Add(-time.Duration(i+1) * time.Minute)}))
	}
	got = s.detail(t).Conversations
	if len(got) != maxThreadsRead+1 {
		t.Fatalf("%d conversations", len(got))
	}
	// Newest first: the oldest is listed without its emails.
	for i, c := range got[:maxThreadsRead-1] {
		if c.Unavailable != "" || len(c.Thread) != 1 {
			t.Errorf("conversation %d: %+v", i, c)
		}
	}
	if last := got[maxThreadsRead]; last.Subject != "Survey" || !strings.Contains(last.Unavailable, "many conversations") || len(last.Thread) != 0 || last.Messages != 2 {
		t.Errorf("the one too many: %+v", last)
	}
}

// The matter whose conversations look like one that was split comes first, however old it is.
func TestTheMattersThatNeedALookComeFirst(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	split := s.matterID
	s.InFirm(t, func(tx pgx.Tx) (err error) {
		s.matterID, err = store.SaveMatter(context.Background(), tx, core.Matter{ProviderID: "9999", DisplayNumber: "2026-0500", Status: "Open"})
		return err
	})
	for _, to := range []string{"title@abstract.example", "loans@bank.example"} {
		s.link(t, s.Mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{{Email: to}}, Subject: "Payoff", Text: "Please send it.",
			Labels: []string{"SENT"}, SentAt: morning.Add(-time.Hour)}))
	}
	got := read[[]conversationAnswer](t, s, testkit.StaffEmail, "/v1/conversations")
	if len(got) != 2 || got[0].MatterID != split || got[0].Confidence != rules.OverlapHigh || got[1].Confidence != rules.OverlapLow || !got[1].LastMessageAt.After(*got[0].LastMessageAt) {
		t.Errorf("the list: %+v", got)
	}
}

func TestTheLimitsOfTheLists(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	thread := s.one(t, "select id::text from matter_threads where provider_thread_id = $1", s.threadID)
	before := s.fingerprint(t)
	ask := func(field string, value any, part string) {
		t.Helper()
		body := map[string]any{"conversations": []string{thread}, "to": []string{dana.Email}, "cc": []string{}, "subject": "One conversation", "text": "Dear Counsel,", "mailboxId": s.MailboxID}
		body[field] = value
		s.want(t, 422, part, testkit.StaffEmail, "POST", "/v1/conversations/"+s.matterID+"/new-thread", body)
	}
	ask("text", strings.Repeat("x", maxOpeningLength+1), `"text":"Use at most 4000 characters."`)
	ask("subject", text(maxSubjectLength+1), `"subject":"Use one line of at most 200 characters."`)
	ask("cc", slices.Repeat([]string{dana.Email}, maxRecipients), `"to":"Choose at most 20 people."`) // with the one in To

	var fields []string
	for i := range 21 {
		fields = append(fields, fmt.Sprint("FIELD ", i))
	}
	path := "/v1/connections/" + s.MailboxID + "/matters"
	s.want(t, 422, `"fields":"Keep it to 20 fields."`, testkit.AdminEmail, "PUT", path, map[string]any{"fields": fields})
	if s.fingerprint(t) != before || s.Jobs(t, "conversation_new_thread", "available") != 0 {
		t.Error("a refused form changed something")
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path, map[string]any{"fields": fields[:20]})

	// Characters are counted, not bytes, as the web app counts them: a name with accents and a
	// text with typographic quotes, as a phone writes them, may be as long as any other.
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/conversations/"+s.matterID+"/new-thread", map[string]any{"conversations": []string{thread},
		"to": []string{dana.Email}, "cc": []string{}, "subject": text(maxSubjectLength), "text": strings.Repeat("“", maxOpeningLength), "mailboxId": s.MailboxID})
	if got := s.one(t, "select concat_ws(' ', length(new_subject), length(new_text)) from matter_conversations"); got != "200 4000" {
		t.Errorf("what was saved is of the lengths %s", got)
	}
}

// busyMailbox always answers "too many requests".
type busyMailbox struct {
	gmail.Client
	asked func()
}

func (b busyMailbox) Thread(context.Context, string) (core.Thread, error) {
	b.asked()
	return core.Thread{}, &gmail.RateLimitError{RetryAfter: time.Second}
}

// A person who leaves the page while it waits for Gmail ends the wait, and Gmail is not asked again.
func TestLeavingThePageEndsTheWaitForGmail(t *testing.T) {
	pauses := gmailPauses
	gmailPauses = []time.Duration{time.Hour}
	t.Cleanup(func() { gmailPauses = pauses })
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	asked := 0
	server := &Server{}
	server.Connectors.Gmail = func(context.Context, string, string) (gmail.Client, error) {
		return busyMailbox{asked: func() { asked++; leave() }}, nil
	}
	if _, err := server.readThread(ctx, "firm", "mailbox", "thread"); !errors.Is(err, context.Canceled) || asked != 1 {
		t.Errorf("%v after %d requests", err, asked)
	}
}

// One conversation that Gmail does not give just now is listed and says so, and hides no other.
// Nothing about it looks like a conversation without emails.
func TestAMattersPageWhenGmailCannotBeRead(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	const says = "Gmail could not be read just now, so the emails of this conversation are not shown."
	s.Mailbox.FailNext(1, gmailfake.Failure{Method: "threads.get", Status: 500})
	got := s.detail(t).Conversations
	if len(got) != 2 || got[0].Unavailable != says || len(got[0].Thread) != 0 || got[0].Messages != 1 || got[1].Unavailable != "" || len(got[1].Thread) != 2 {
		t.Errorf("one failed: %+v", got)
	}
	s.Mailbox.SetRevoked(true)
	for _, c := range s.detail(t).Conversations {
		if c.Unavailable != says || len(c.Thread) != 0 || c.Subject == "" {
			t.Errorf("access withdrawn: %+v", c)
		}
	}
	s.Mailbox.SetRevoked(false)
	if got = s.detail(t).Conversations; got[0].Unavailable != "" || len(got[0].Thread) != 1 {
		t.Errorf("with Gmail back: %+v", got)
	}
	if log := s.log.String(); strings.Contains(log, "Next week") || strings.Contains(log, dana.Email) {
		t.Error("the log holds something of the emails")
	}
}

// The new conversation is written from a mailbox that is connected and that the person may use.
func TestWhichMailboxTheNewConversationIsWrittenFrom(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	mailbox := func(firmID, name, status string) string {
		return s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
			values ($1, 'gmail', $2, $3, lower($2) || '@firm.example') returning id::text`, firmID, name, status)
	}
	bank, old, theirs := mailbox(s.FirmID, "Bank", "connected"), mailbox(s.FirmID, "Old", "needs_reconnecting"), mailbox(s.otherID, "Theirs", "connected")
	page := "/v1/conversations/" + s.matterID
	body := map[string]any{"conversations": []string{s.one(t, "select id::text from matter_threads where provider_thread_id = $1", s.threadID)},
		"to": []string{dana.Email}, "cc": []string{}, "subject": "One conversation", "text": "Dear Counsel,"}
	from := func(status int, email, id string) {
		t.Helper()
		part := ""
		if status != 204 {
			part = `"fields":{"mailboxId":"Choose a connected mailbox."}`
		}
		body["mailboxId"] = id
		s.want(t, status, part, email, "POST", page+"/new-thread", body)
	}
	for _, id := range []string{old, theirs, s.ClioID} {
		from(422, testkit.StaffEmail, id)
	}
	// A person who is limited to the mailbox of the conversation does not write from another one.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/users/"+s.StaffID+"/mailboxes", map[string]any{"all": false, "mailboxes": []string{s.MailboxID}})
	from(422, testkit.StaffEmail, bank)
	if n := s.Jobs(t, "conversation_new_thread", "available"); n != 0 || s.detail(t).Status != "keep_separate" {
		t.Fatalf("%d jobs after refusals only", n)
	}
	from(204, testkit.AdminEmail, bank)
	if got := s.one(t, "select new_mailbox_id::text from matter_conversations"); got != bank {
		t.Errorf("it is written from %s, want %s", got, bank)
	}

	// Two people ask at once for the same matter: there is one request, and one of them is told.
	s.want(t, 204, "", testkit.AdminEmail, "POST", page+"/decision", map[string]any{"action": "reopen"})
	s.exec(t, "delete from river.river_job")
	body["mailboxId"] = s.MailboxID
	statuses := make([]int, 4)
	var requests []func()
	for i := range statuses {
		requests = append(requests, func() { statuses[i], _ = s.call(t, testkit.StaffEmail, "POST", page+"/new-thread", body) })
	}
	s.meanwhile(t, "lock table matter_conversations in access exclusive mode", "select", requests...)
	slices.Sort(statuses)
	if !slices.Equal(statuses, []int{204, 409, 409, 409}) || s.Jobs(t, "conversation_new_thread", "available") != 1 {
		t.Errorf("asked at once: %v, %d jobs", statuses, s.Jobs(t, "conversation_new_thread", "available"))
	}
}

// meanwhile takes a lock, sends the requests at the same moment, waits until every one of them has
// to wait for a lock, makes a change, and lets them go on. So the change falls between two
// statements of a request, and requests that do not take turns are caught at it every time.
func (s *site) meanwhile(t *testing.T, hold, change string, requests ...func()) {
	t.Helper()
	ctx := context.Background()
	tx, err := s.DB.Owner.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	defer group.Wait()
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, hold); err != nil {
		t.Fatal(err)
	}
	for _, request := range requests {
		group.Go(request)
	}
	const waiting = "select count(*)::text from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'"
	for deadline := time.Now().Add(10 * time.Second); s.one(t, waiting) != strconv.Itoa(len(requests)); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s of %d requests wait after %q", s.one(t, waiting), len(requests), hold)
		}
	}
	if _, err := tx.Exec(ctx, change); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// The worker links conversations while people look. A matter that came after the matters were read
// and before their conversations were is left for the next look: the list is not an error.
func TestAMatterThatComesWhileTheListIsRead(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	list := func() (numbers []string) {
		for _, m := range read[[]conversationAnswer](t, s, testkit.StaffEmail, "/v1/conversations") {
			numbers = append(numbers, m.Number)
		}
		slices.Sort(numbers)
		return numbers
	}
	var during []string
	s.meanwhile(t, "lock table matter_threads in access exclusive mode", fmt.Sprintf(`with m as (insert into matters (firm_id, provider_matter_id, display_reference, status) values ('%[1]s', '9999', '2026-0500', 'Open') returning id)
		insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence, subject, message_ids, message_count, last_message_at, summarised_at)
		select '%[1]s', '%[2]s', 'new-' || n, m.id, 'chosen', 1, 'Payoff', array['<' || n || '@bank.example>'], 1, now(), now() from m, generate_series(1, 2) n`, s.FirmID, s.MailboxID),
		func() { during = list() })
	if !slices.Equal(during, []string{"2026-0377"}) {
		t.Errorf("while it came: %v", during)
	}
	if after := list(); !slices.Equal(after, []string{"2026-0377", "2026-0500"}) {
		t.Errorf("at the next look: %v", after)
	}
}

// The database fails between the matter and the rest of its page. The page is an error, and not a
// matter whose conversations all "could not be read" at Gmail.
func TestAMattersPageThatFailsHalfWay(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	page := "/v1/conversations/" + s.matterID
	defer s.exec(t, noSettings.repair)
	s.meanwhile(t, "lock table matter_conversations in access exclusive mode", noSettings.cause, func() {
		s.want(t, 500, `"internal"`, testkit.StaffEmail, "GET", page, nil)
	})
	if log := s.log.String(); !strings.Contains(log, noSettings.logged) || strings.Contains(log, "a conversation could not be read") {
		t.Errorf("the log: %s", log)
	}
	s.exec(t, noSettings.repair)
	s.want(t, 200, "Next week.", testkit.StaffEmail, "GET", page, nil)
}
