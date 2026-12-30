package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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
