package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/conversations"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// conversationAnswer is one matter with more than one email conversation (PRD FR-17). It
// holds who is in the conversations and when, and no email text.
type conversationAnswer struct {
	MatterID string `json:"matterId"` // ours
	Matter   string `json:"matter"`
	Number   string `json:"matterNumber"`
	// Client names the matter's clients as Clio holds them. Empty when Clio names none.
	Client string `json:"client"`
	// Threads counts the conversations the person may see, the same conversation in two
	// mailboxes once. Hidden counts the ones in other mailboxes: the ones that were not asked
	// for, or that the person may not see. Nothing else is said about those.
	Threads      int            `json:"threads"`
	Hidden       int            `json:"hidden"`
	Subjects     []string       `json:"subjects"`
	Participants []string       `json:"participants"` // addresses outside the firm
	Senders      []sentByAnswer `json:"senders"`      // who of the firm wrote, as far as that is proven
	// LastMessageAt is null until the conversations were read once.
	LastMessageAt *time.Time `json:"lastMessageAt"`
	// Confidence is "high", "medium" or "low": how much the conversations look like one that
	// was split (rules.Overlap). Reason says why, in a sentence our code wrote.
	Confidence string `json:"confidence"`
	Reason     string `json:"reason"`
	// Status is "open", "reviewed", "keep_separate", "consolidation_requested" or
	// "consolidation_completed". A matter that was reviewed or kept separate is open again
	// when it has more conversations than at the decision.
	Status string `json:"status"`
}

// matterView is one matter and its conversations, as far as one person may see them.
type matterView struct {
	matter store.KnownMatter
	// groups holds the conversations, each with its copies in the mailboxes the person may
	// see: the same conversation can lie in two mailboxes of the firm.
	groups    [][]store.MatterThread
	hidden    int
	status    string
	decidedBy string
	decidedAt *time.Time
}

func (v matterView) total() int { return len(v.groups) + v.hidden }

// sees reports whether every one of these conversations, by our ids, is among those the person
// may see.
func (v matterView) sees(ids []string) bool {
	for _, id := range ids {
		if !slices.ContainsFunc(v.groups, func(copies []store.MatterThread) bool {
			return slices.ContainsFunc(copies, func(t store.MatterThread) bool { return t.ID == id })
		}) {
			return false
		}
	}
	return true
}

// loadConversations reads the matters with two or more conversations, or the one matter that
// is named. Closed and dead matters are left out. allowed says whose mailboxes count as seen.
func loadConversations(ctx context.Context, tx pgx.Tx, allowed chosen, matterID string) ([]matterView, error) {
	firm, err := db.LoadFirm(ctx, tx)
	if err != nil {
		return nil, err
	}
	matters, err := store.KnownMatters(ctx, tx)
	if err != nil {
		return nil, err
	}
	threads, err := store.MatterThreads(ctx, tx, matterID)
	if err != nil {
		return nil, err
	}
	type decision struct {
		status string
		count  int
		by     string
		at     *time.Time
	}
	decisions := map[string]decision{}
	rows, err := tx.Query(ctx, `
		select c.matter_id::text, c.status, c.conversations_at_decision, coalesce(u.name, ''), c.decided_at
		from matter_conversations c left join users u on u.id = c.decided_by`)
	if err != nil {
		return nil, err
	}
	var id string
	var d decision
	if _, err := pgx.ForEachRow(rows, []any{&id, &d.status, &d.count, &d.by, &d.at}, func() error {
		decisions[id] = d
		return nil
	}); err != nil {
		return nil, err
	}

	var order []string
	byMatter := map[string][]store.MatterThread{}
	for _, t := range threads {
		if _, seen := byMatter[t.MatterID]; !seen {
			order = append(order, t.MatterID)
		}
		byMatter[t.MatterID] = append(byMatter[t.MatterID], t)
	}
	var out []matterView
	for _, id := range order {
		at := slices.IndexFunc(matters, func(m store.KnownMatter) bool { return m.ID == id })
		if at < 0 {
			continue
		}
		view := matterView{matter: matters[at], status: "open"}
		if why := rules.MatterExclusion(firm, view.matter.Matter); why == rules.ExcludedClosed || why == rules.ExcludedDead {
			continue
		}
		all := byMatter[id]
		plain := make([]rules.MatterThread, len(all))
		for i, t := range all {
			plain[i] = t.MatterThread
		}
		for _, group := range rules.Conversations(plain) {
			var seen []store.MatterThread
			for _, i := range group {
				if allowed.has(all[i].MailboxID) {
					seen = append(seen, all[i])
				}
			}
			if len(seen) == 0 {
				view.hidden++
				continue
			}
			view.groups = append(view.groups, seen)
		}
		if view.total() < 2 || len(view.groups) == 0 {
			continue
		}
		if d, ok := decisions[id]; ok {
			view.status, view.decidedBy, view.decidedAt = d.status, d.by, utc(d.at)
			// One more conversation than the person saw, and the matter needs a look again.
			if (d.status == "reviewed" || d.status == "keep_separate") && view.total() > d.count {
				view.status = "open"
			}
		}
		out = append(out, view)
	}
	return out, nil
}

// answer is the matter's line in the list.
func (v matterView) answer(now time.Time) conversationAnswer {
	m := v.matter.Matter
	a := conversationAnswer{MatterID: v.matter.ID, Matter: matterLabel(m), Number: oneLine(m.DisplayNumber),
		Threads: len(v.groups), Hidden: v.hidden, Subjects: []string{}, Participants: []string{}, Senders: []sentByAnswer{}, Status: v.status}
	var clients []string
	for _, c := range v.matter.Contacts {
		if name := oneLine(c.Name); c.IsClient && name != "" && !slices.Contains(clients, name) {
			clients = append(clients, name)
		}
	}
	a.Client = strings.Join(clients, ", ")
	reps := make([]rules.MatterThread, len(v.groups))
	for i, group := range v.groups {
		reps[i] = group[0].MatterThread
		if s := group[0].Subject; s != "" && len(a.Subjects) < 10 {
			a.Subjects = append(a.Subjects, s)
		}
		for _, t := range group {
			for _, address := range t.Outside() {
				if !slices.Contains(a.Participants, address) && len(a.Participants) < 20 {
					a.Participants = append(a.Participants, address)
				}
			}
			for _, by := range t.Senders {
				if sender := sentByAnswer(by); !slices.Contains(a.Senders, sender) {
					a.Senders = append(a.Senders, sender)
				}
			}
			if last := t.Last; !last.IsZero() && (a.LastMessageAt == nil || last.After(*a.LastMessageAt)) {
				last = last.UTC()
				a.LastMessageAt = &last
			}
		}
	}
	a.Confidence, a.Reason = rules.Overlap(reps, now)
	return a
}

func matterLabel(m core.Matter) string {
	number, description := oneLine(m.DisplayNumber), oneLine(m.Description)
	switch {
	case number == "" && description == "":
		return "Unknown matter"
	case number == "" || description == "":
		return number + description
	}
	return number + " · " + description
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func (s *Server) conversations(r *http.Request) (any, error) {
	out := []conversationAnswer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		allowed, err := chosenMailbox(ctx, tx, r, user)
		if err != nil {
			return err
		}
		views, err := loadConversations(ctx, tx, allowed, "")
		if err != nil {
			return err
		}
		now := s.Clock.Now()
		for _, v := range views {
			out = append(out, v.answer(now))
		}
		return nil
	})
	// The ones that most look like one conversation that was split come first.
	rank := map[string]int{rules.OverlapHigh: 0, rules.OverlapMedium: 1, rules.OverlapLow: 2}
	slices.SortStableFunc(out, func(a, b conversationAnswer) int { return rank[a.Confidence] - rank[b.Confidence] })
	return out, err
}

// conversationDetail is one matter with its conversations and what was said in them.
type conversationDetail struct {
	conversationAnswer
	// DecidedBy names who last decided about the matter's conversations. Empty when nobody did.
	DecidedBy     string             `json:"decidedBy"`
	DecidedAt     *time.Time         `json:"decidedAt"`
	Conversations []matterThreadView `json:"conversations"`
	Context       contextAnswer      `json:"context"`
	NewThread     newThreadAnswer    `json:"newThread"`
}

// contextAnswer is what the firm's AI wrote about the conversations a person picked, for the
// firm's own staff. State is "none", "writing", "ready" or "failed". Text and OpenPoints are
// the model's words: untrusted, shown as plain text, and sent to nobody. Note is a sentence of
// ours: why it failed, or what was left out.
type contextAnswer struct {
	State         string   `json:"state"`
	Text          string   `json:"text"`
	OpenPoints    []string `json:"openPoints"`
	Model         string   `json:"model"`
	Note          string   `json:"note"`
	Conversations []string `json:"conversations"` // our ids of the conversations it is about
}

// newThreadAnswer is the one new conversation a person asked for. State is "none", "drafting"
// (the draft is being created), "drafted" (it waits in Gmail for a person to send it) or
// "sent". Problem says why the last request came to nothing.
type newThreadAnswer struct {
	State         string   `json:"state"`
	Mailbox       string   `json:"mailbox"` // the mailbox's name
	Subject       string   `json:"subject"`
	To            []string `json:"to"`
	Cc            []string `json:"cc"`
	Conversations []string `json:"conversations"` // our ids of the conversations it follows
	RequestedBy   string   `json:"requestedBy"`
	Problem       string   `json:"problem"`
}

// matterThreadView is one conversation of the matter. Thread holds its emails, read from Gmail
// for this answer: email text is untrusted and is shown as plain text only.
type matterThreadView struct {
	ID        string `json:"id"` // ours
	MailboxID string `json:"mailboxId"`
	Mailbox   string `json:"mailbox"`
	// AlsoIn names the other mailboxes of the firm in which the same conversation lies.
	AlsoIn  []string `json:"alsoIn"`
	Subject string   `json:"subject"`
	// How says why the conversation is this matter's, in a sentence our code wrote.
	How            string              `json:"how"`
	LinkConfidence float64             `json:"linkConfidence"`
	Participants   []participantAnswer `json:"participants"`
	Senders        []sentByAnswer      `json:"senders"`
	Messages       int                 `json:"messages"`
	FirstMessageAt *time.Time          `json:"firstMessageAt"`
	LastMessageAt  *time.Time          `json:"lastMessageAt"`
	Thread         []messageAnswer     `json:"thread"`
	// Unavailable says why the emails are not shown. Empty when they are.
	Unavailable string `json:"unavailable"`
}

// participantAnswer is one address of a conversation. Name and Role come from Clio's contacts
// of the matter, or from the firm's users: never from the email, where anyone can write a name.
type participantAnswer struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  string `json:"role"` // "" when the address is no contact of this matter
	Firm  bool   `json:"firm"`
}

// howLinked says why a conversation is a matter's.
func howLinked(method string) string {
	switch rules.MatchMethod(method) {
	case rules.MatchChosen:
		return "A person chose this matter for an email of this conversation."
	case rules.MatchNewConversation:
		return "A person began this conversation for the matter, from Lexora."
	case rules.MatchFollowUp:
		return "The firm follows up on this matter in this conversation."
	case rules.MatchThreadMapping:
		return "An earlier email of this conversation was matched to the matter."
	case rules.MatchMatterNumber:
		return "The matter's number is in the subject or the text."
	case rules.MatchSenderAddress:
		return "The other side's address belongs to a contact on the matter."
	case rules.MatchClientName:
		return "The firm's own emails in this conversation name the matter's client."
	}
	return "An email of this conversation was matched to the matter."
}

// maxThreadsRead is how many conversations of one matter are read from Gmail for one answer.
//
// ponytail: they are read one after the other, each a request to Gmail. The rest is listed
// without its emails. Read in parallel, or page, if matters with many conversations are common.
const maxThreadsRead = 15

func (s *Server) conversation(r *http.Request) (any, error) {
	matterID, err := uuidIn(r, "id")
	if err != nil {
		return nil, err
	}
	var view matterView
	var firm core.Firm
	var firmAddresses []string
	mailboxes := map[string]string{}
	staff := map[string]string{}
	var extra matterExtra
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		allowed, err := mayUse(ctx, tx, user)
		if err != nil {
			return err
		}
		views, err := loadConversations(ctx, tx, allowed, matterID)
		if err != nil {
			return err
		}
		if len(views) == 0 {
			return errNotFound
		}
		view = views[0]
		if firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		if firmAddresses, err = store.FirmAddresses(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "select id::text, name from integrations where provider = 'gmail'")
		if err != nil {
			return err
		}
		var id, name string
		if _, err := pgx.ForEachRow(rows, []any{&id, &name}, func() error { mailboxes[id] = name; return nil }); err != nil {
			return err
		}
		// Whoever has the address now comes last, and so wins.
		rows, err = tx.Query(ctx, "select lower(email), name from users order by role <> 'none', created_at, id")
		if err != nil {
			return err
		}
		if _, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error { staff[id] = name; return nil }); err != nil {
			return err
		}
		extra, err = loadNewThread(ctx, tx, matterID, view.status)
		return err
	})
	if err != nil {
		return nil, err
	}

	// The context says what its conversations say, and the new conversation names people of its
	// own. Neither is told to a person who may not see every one of those conversations
	// (DECISIONS 15.7): they learn that a new conversation was asked for, and no more.
	if !view.sees(extra.context.Conversations) {
		extra.context = contextAnswer{State: "none", OpenPoints: []string{}, Conversations: []string{}}
	}
	if n := &extra.newThread; !view.sees(n.Conversations) {
		*n = newThreadAnswer{State: n.State, To: []string{}, Cc: []string{}, Conversations: []string{}}
	}
	out := conversationDetail{conversationAnswer: view.answer(s.Clock.Now()), DecidedBy: view.decidedBy, DecidedAt: view.decidedAt,
		Conversations: []matterThreadView{}, Context: extra.context, NewThread: extra.newThread}
	for i, group := range view.groups {
		t := group[0]
		c := matterThreadView{ID: t.ID, MailboxID: t.MailboxID, Mailbox: mailboxes[t.MailboxID], AlsoIn: []string{}, Subject: t.Subject,
			How: howLinked(t.Method), LinkConfidence: t.Confidence, Participants: []participantAnswer{}, Senders: []sentByAnswer{},
			Messages: t.Messages, Thread: []messageAnswer{}}
		for _, other := range group[1:] {
			c.AlsoIn = append(c.AlsoIn, mailboxes[other.MailboxID])
		}
		if !t.First.IsZero() {
			first, last := t.First.UTC(), t.Last.UTC()
			c.FirstMessageAt, c.LastMessageAt = &first, &last
		}
		for _, p := range t.People {
			who := participantAnswer{Email: p.Email, Firm: p.Firm, Name: staff[p.Email]}
			if at := slices.IndexFunc(view.matter.Contacts, func(k core.Contact) bool { return strings.EqualFold(strings.TrimSpace(k.Email), p.Email) }); at >= 0 {
				who.Name, who.Role = oneLine(view.matter.Contacts[at].Name), oneLine(view.matter.Contacts[at].Role)
				if who.Role == "" && view.matter.Contacts[at].IsClient {
					who.Role = "Client"
				}
			}
			c.Participants = append(c.Participants, who)
		}
		for _, by := range t.Senders {
			c.Senders = append(c.Senders, sentByAnswer(by))
		}
		if i >= maxThreadsRead {
			c.Unavailable = "This matter has many conversations. Open this one in Gmail to read it."
			out.Conversations = append(out.Conversations, c)
			continue
		}
		thread, err := s.readThread(r.Context(), firm.ID, t.MailboxID, t.ThreadID)
		switch {
		case errors.Is(err, gmail.ErrNotFound):
			c.Unavailable = "This conversation is no longer in the mailbox."
		case err != nil:
			// The page still lists the conversation: one mailbox that is down hides no other.
			s.Log.Warn("a conversation could not be read", "matter", matterID, "error", err.Error())
			c.Unavailable = "Gmail could not be read just now, so the emails of this conversation are not shown."
		default:
			var who store.Senders
			err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) (err error) {
				who, err = store.LoadSenders(ctx, tx, t.MailboxID, thread)
				return err
			})
			if err != nil {
				return nil, err
			}
			for _, m := range thread.Messages {
				if !m.IsDraft {
					c.Thread = append(c.Thread, shown(who, m, firmAddresses))
				}
			}
		}
		out.Conversations = append(out.Conversations, c)
	}
	return out, nil
}

// decideConversation records what a person decided about a matter's conversations.
func (s *Server) decideConversation(r *http.Request) error {
	matterID, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		Action        string   `json:"action"`
		Conversations []string `json:"conversations"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	statuses := map[string]string{"reviewed": "reviewed", "keep_separate": "keep_separate", "reopen": "open"}
	if _, ok := statuses[body.Action]; !ok && body.Action != "not_related" {
		return invalid(map[string]string{"action": "Choose what to do with these conversations."})
	}
	if body.Action == "not_related" && len(body.Conversations) == 0 {
		return invalid(map[string]string{"conversations": "Choose the conversations that are not this matter's."})
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		allowed, err := mayUse(ctx, tx, user)
		if err != nil {
			return err
		}
		// A matter whose conversations the person may not see is not there for them.
		views, err := loadConversations(ctx, tx, allowed, matterID)
		if err != nil {
			return err
		}
		if len(views) == 0 {
			return errNotFound
		}
		view := views[0]
		number := cmp.Or(oneLine(view.matter.Matter.DisplayNumber), "without a number")

		if body.Action == "not_related" {
			var ids []string
			for _, id := range body.Conversations {
				at := slices.IndexFunc(view.groups, func(g []store.MatterThread) bool {
					return slices.ContainsFunc(g, func(t store.MatterThread) bool { return t.ID == id })
				})
				if at < 0 {
					return invalid(map[string]string{"conversations": "Choose conversations of this matter."})
				}
				// The same conversation in another mailbox the person sees goes with it.
				for _, t := range view.groups[at] {
					ids = append(ids, t.ID)
				}
			}
			if _, err := tx.Exec(ctx, "update matter_threads set state = 'not_related', updated_at = now() where id::text = any($1)", ids); err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "conversation.not_related",
				ResourceType: "matter", ResourceID: matterID,
				Summary: fmt.Sprintf("%s taken off matter %s: not this matter's.", plural(len(body.Conversations), "conversation"), number)})
		}

		_, err = tx.Exec(ctx, `
			insert into matter_conversations (firm_id, matter_id, status, decided_by, decided_at, conversations_at_decision)
			values (current_firm(), $1, $2, $3, $4, $5)
			on conflict (firm_id, matter_id) do update
			set status = excluded.status, decided_by = excluded.decided_by, decided_at = excluded.decided_at,
			    conversations_at_decision = excluded.conversations_at_decision, updated_at = now()`,
			matterID, statuses[body.Action], user.ID, s.Clock.Now(), view.total())
		if err != nil {
			return err
		}
		said := map[string]string{"reviewed": "marked as reviewed", "keep_separate": "kept separate", "reopen": "opened again"}[body.Action]
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "conversation.decided",
			ResourceType: "matter", ResourceID: matterID,
			Summary: fmt.Sprintf("The %d conversations of matter %s were %s.", view.total(), number, said)})
	})
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// matterExtra is the context and the new conversation of one matter.
type matterExtra struct {
	context   contextAnswer
	newThread newThreadAnswer
}

func loadNewThread(ctx context.Context, tx pgx.Tx, matterID, status string) (matterExtra, error) {
	out := matterExtra{
		context:   contextAnswer{State: "none", OpenPoints: []string{}, Conversations: []string{}},
		newThread: newThreadAnswer{State: "none", To: []string{}, Cc: []string{}, Conversations: []string{}},
	}
	var drafted bool
	c, n := &out.context, &out.newThread
	err := tx.QueryRow(ctx, `
		select c.context_state, c.context_text, c.context_open, c.context_model, c.context_problem, c.context_threads,
		       coalesce(i.name, ''), c.new_subject, c.new_to, c.new_cc, c.new_threads, coalesce(u.name, ''), c.new_problem,
		       c.new_draft_id is not null
		from matter_conversations c
		left join integrations i on i.id = c.new_mailbox_id
		left join users u on u.id = c.new_requested_by
		where c.matter_id = $1`, matterID).
		Scan(&c.State, &c.Text, &c.OpenPoints, &c.Model, &c.Note, &c.Conversations,
			&n.Mailbox, &n.Subject, &n.To, &n.Cc, &n.Conversations, &n.RequestedBy, &n.Problem, &drafted)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	// An empty list is told as [], never as null.
	for _, list := range []*[]string{&c.OpenPoints, &c.Conversations, &n.To, &n.Cc, &n.Conversations} {
		if *list == nil {
			*list = []string{}
		}
	}
	switch {
	case status == "consolidation_completed":
		n.State = "sent"
	case status == "consolidation_requested" && drafted:
		n.State = "drafted"
	case status == "consolidation_requested":
		n.State = "drafting"
	}
	return out, nil
}

// picked checks the conversations a person named: each must be one of the matter's that they
// may see. It returns them, the same conversation in two mailboxes once.
func picked(view matterView, ids []string) ([]store.MatterThread, error) {
	var out []store.MatterThread
	for _, id := range ids {
		at := slices.IndexFunc(view.groups, func(g []store.MatterThread) bool {
			return slices.ContainsFunc(g, func(t store.MatterThread) bool { return t.ID == id })
		})
		if at < 0 {
			return nil, invalid(map[string]string{"conversations": "Choose conversations of this matter."})
		}
		if t := view.groups[at][0]; !slices.ContainsFunc(out, func(o store.MatterThread) bool { return o.ID == t.ID }) {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil, invalid(map[string]string{"conversations": "Choose at least one conversation."})
	}
	return out, nil
}

// askForContext has the firm's AI write what the picked conversations say. The answer comes
// later, on the matter's page: a slow model needs minutes.
func (s *Server) askForContext(r *http.Request) error {
	matterID, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		Conversations []string `json:"conversations"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		allowed, err := mayUse(ctx, tx, user)
		if err != nil {
			return err
		}
		views, err := loadConversations(ctx, tx, allowed, matterID)
		if err != nil {
			return err
		}
		if len(views) == 0 {
			return errNotFound
		}
		threads, err := picked(views[0], body.Conversations)
		if err != nil {
			return err
		}
		ids := make([]string, len(threads))
		for i, t := range threads {
			ids[i] = t.ID
		}
		_, err = tx.Exec(ctx, `
			insert into matter_conversations (firm_id, matter_id, context_state, context_threads)
			values (current_firm(), $1, 'writing', $2)
			on conflict (firm_id, matter_id) do update
			set context_state = 'writing', context_threads = excluded.context_threads, context_text = '', context_open = '[]',
			    context_model = '', context_problem = '', updated_at = now()`, matterID, ids)
		if err != nil {
			return err
		}
		_, err = queue.Insert(ctx, tx, conversations.ContextArgs{FirmID: user.FirmID, MatterID: matterID, Conversations: ids}, nil)
		return err
	})
}

// Limits of the one email a person writes for a new conversation. Characters count, not bytes.
const (
	maxSubjectLength = 200
	maxOpeningLength = 4000
	maxRecipients    = 20
)

// startNewThread records that a person asked for one new conversation with people of the
// matter's conversations, and has its draft created in Gmail. Nothing is sent.
func (s *Server) startNewThread(r *http.Request) error {
	matterID, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		Conversations []string `json:"conversations"`
		To            []string `json:"to"`
		Cc            []string `json:"cc"`
		Subject       string   `json:"subject"`
		Text          string   `json:"text"`
		MailboxID     string   `json:"mailboxId"`
	}
	files, refused, err := readWithFiles(r, &body)
	if err != nil {
		return err
	}
	subject, text := strings.TrimSpace(body.Subject), strings.TrimSpace(body.Text)
	fields := map[string]string{}
	if refused != "" {
		fields["files"] = refused
	}
	switch {
	case subject == "":
		fields["subject"] = "Enter a subject."
	case utf8.RuneCountInString(subject) > maxSubjectLength || strings.ContainsAny(subject, "\r\n\x00"):
		fields["subject"] = fmt.Sprintf("Use one line of at most %d characters.", maxSubjectLength)
	}
	switch {
	case text == "":
		fields["text"] = "Enter the text of the email."
	case utf8.RuneCountInString(text) > maxOpeningLength || strings.ContainsRune(text, 0):
		fields["text"] = fmt.Sprintf("Use at most %d characters.", maxOpeningLength)
	}
	if len(body.To) == 0 {
		fields["to"] = "Choose at least one person to write to."
	}
	if len(body.To)+len(body.Cc) > maxRecipients {
		fields["to"] = fmt.Sprintf("Choose at most %d people.", maxRecipients)
	}
	if len(body.Conversations) == 0 {
		fields["conversations"] = "Choose at least one conversation."
	}
	if !uuidPattern.MatchString(body.MailboxID) {
		fields["mailboxId"] = "Choose the mailbox to write from."
	}
	if len(fields) > 0 {
		return invalid(fields)
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		allowed, err := mayUse(ctx, tx, user)
		if err != nil {
			return err
		}
		views, err := loadConversations(ctx, tx, allowed, matterID)
		if err != nil {
			return err
		}
		if len(views) == 0 {
			return errNotFound
		}
		view := views[0]
		if view.status == "consolidation_requested" {
			return &apiError{status: http.StatusConflict, code: "already_requested",
				message: "A new conversation was already asked for and its draft waits in Gmail. Send it there, or delete it there to start again."}
		}
		threads, err := picked(view, body.Conversations)
		if err != nil {
			return err
		}
		// Only people who are in the picked conversations already. Nobody is added by a typing
		// mistake, or by a request that did not come from the screen.
		var known []string
		for _, t := range threads {
			for _, p := range t.People {
				known = append(known, p.Email)
			}
		}
		clean := func(list []string, field string, seen *[]string) ([]string, error) {
			out := []string{}
			for _, address := range list {
				address = strings.ToLower(strings.TrimSpace(address))
				if !slices.Contains(known, address) {
					return nil, invalid(map[string]string{field: "Choose people who are in the chosen conversations."})
				}
				if !slices.Contains(*seen, address) {
					*seen, out = append(*seen, address), append(out, address)
				}
			}
			return out, nil
		}
		var seen []string
		to, err := clean(body.To, "to", &seen)
		if err != nil {
			return err
		}
		cc, err := clean(body.Cc, "cc", &seen)
		if err != nil {
			return err
		}
		var mailbox, address string
		err = tx.QueryRow(ctx, "select name, lower(coalesce(account_reference, '')) from integrations where id = $1 and provider = 'gmail' and status = 'connected'",
			body.MailboxID).Scan(&mailbox, &address)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !allowed.has(body.MailboxID) {
			return invalid(map[string]string{"mailboxId": "Choose a connected mailbox."})
		}
		if err != nil {
			return err
		}
		// The mailbox does not write to itself.
		to, cc = slices.DeleteFunc(to, func(a string) bool { return a == address }), slices.DeleteFunc(cc, func(a string) bool { return a == address })
		if len(to) == 0 {
			return invalid(map[string]string{"to": "Choose at least one person to write to."})
		}
		ids := make([]string, len(threads))
		for i, t := range threads {
			ids[i] = t.ID
		}
		now := s.Clock.Now()
		_, err = tx.Exec(ctx, `
			insert into matter_conversations (firm_id, matter_id, status, decided_by, decided_at, conversations_at_decision,
				new_mailbox_id, new_subject, new_text, new_to, new_cc, new_threads, new_requested_by, new_requested_at)
			values (current_firm(), $1, 'consolidation_requested', $2, $3, $4, $5, $6, $7, $8, $9, $10, $2, $3)
			on conflict (firm_id, matter_id) do update
			set status = excluded.status, decided_by = excluded.decided_by, decided_at = excluded.decided_at,
			    conversations_at_decision = excluded.conversations_at_decision, new_mailbox_id = excluded.new_mailbox_id,
			    new_subject = excluded.new_subject, new_text = excluded.new_text, new_to = excluded.new_to, new_cc = excluded.new_cc,
			    new_threads = excluded.new_threads, new_requested_by = excluded.new_requested_by, new_requested_at = excluded.new_requested_at,
			    new_draft_id = null, new_thread_id = null, new_problem = '', updated_at = now()`,
			matterID, user.ID, now, view.total(), body.MailboxID, subject, text, to, cc, ids)
		if err != nil {
			return err
		}
		if err := conversations.SaveFiles(ctx, tx, s.Box, user.FirmID, matterID, files); err != nil {
			return err
		}
		if _, err := queue.Insert(ctx, tx, conversations.NewThreadArgs{FirmID: user.FirmID, MatterID: matterID}, nil); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "conversation.new_requested",
			ResourceType: "matter", ResourceID: matterID,
			Summary: fmt.Sprintf("One new conversation was asked for matter %s, in place of %s, to %s, as a draft in the mailbox %s%s.",
				cmp.Or(oneLine(view.matter.Matter.DisplayNumber), "without a number"), plural(len(threads), "conversation"),
				plural(len(to)+len(cc), "recipient"), mailbox, named(files))})
	})
}
