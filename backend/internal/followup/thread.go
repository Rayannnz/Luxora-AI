package followup

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

// maxThreads is how many conversations with one person are read to find the right one. With
// more, the search is narrowed to those that name the matter.
const maxThreads = 25

// How strongly a conversation is tied to a matter by what the firm wrote in it.
const (
	tieNone   = iota
	tieItem   // it names what a task waits for
	tieClient // it names the matter's client
	tieNumber // it names the matter's number
)

func tieOf(m rules.Match) int {
	switch m.Method {
	case rules.MatchMatterNumber:
		return tieNumber
	case rules.MatchClientName:
		return tieClient
	case rules.MatchTaskItem:
		return tieItem
	}
	return tieNone
}

// findThread looks for the one conversation in which the firm asked this person for the
// outstanding items (section 6A, step 4). It returns a *rules.ReviewError when there is none, or
// when more than one could be right. tied says that what the firm wrote there names the matter's
// number or its client.
//
// The candidates are the conversations in which the firm really wrote to the person. What the
// firm wrote there must point to this matter: its number, its client, or, when we know the
// person from no other matter, what the task waits for or simply that it is the only
// conversation with them. One that points more clearly to another matter is dropped.
func (g *group) findThread(ctx context.Context, mailbox gmail.Client) (thread core.Thread, tied bool, err error) {
	var recipients []string
	for _, e := range g.person.Emails {
		recipients = append(recipients, "to:"+e)
	}
	if len(recipients) == 0 {
		recipients = []string{`to:` + quoted(g.person.Name)}
	}
	ids, err := search(ctx, mailbox, recipients, []string{""})
	if err != nil {
		return core.Thread{}, false, err
	}
	narrowed := len(ids) > maxThreads
	if narrowed {
		ties := []string{quoted(g.matter.DisplayNumber)}
		for _, c := range g.contacts {
			if c.IsClient {
				ties = append(ties, quoted(c.Name))
			}
		}
		for _, t := range g.tasks {
			ties = append(ties, quoted(rules.TaskReason(t)))
		}
		ties = slices.DeleteFunc(ties, func(s string) bool { return s == `""` })
		if ids, err = search(ctx, mailbox, recipients, ties); err != nil {
			return core.Thread{}, false, err
		}
		if len(ids) > maxThreads {
			return core.Thread{}, false, &rules.ReviewError{Reason: "Too many email conversations with this person could be the right one."}
		}
	}

	type candidate struct {
		thread     core.Thread
		own, other int
		namesItem  bool
	}
	var candidates, untied []candidate
	var matters []core.Thread
	var how []int
	unclear := false
	for _, id := range ids {
		thread, err := mailbox.Thread(ctx, id)
		if err != nil {
			return core.Thread{}, false, failed("Gmail", err)
		}
		c := candidate{thread: thread}
		c.own, c.other, c.namesItem = g.ties(thread)
		if c.own > tieItem && c.other < c.own {
			matters, how = append(matters, thread), append(how, c.own)
		}
		switch {
		case c.other > c.own:
		case c.own <= tieItem && (g.knownElsewhere || narrowed && c.own == tieNone):
			unclear = true
		case c.own == tieNone:
			untied = append(untied, c)
		default:
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		candidates = untied
	}
	if err := g.noteConversations(ctx, matters, how); err != nil {
		return core.Thread{}, false, err
	}
	// Several conversations fit. On a real firm's mail that is the usual case, not the odd
	// one: the firm writes to the same attorney about the same matter many times, and with the
	// first real mailbox 20 of 33 follow-ups ended here with no reminder (28 December 2026).
	// So the choice is narrowed as a person would: the conversations that point to the matter
	// most clearly, of those the ones that name what the task waits for, and of those the one
	// in which the firm wrote last, since a reminder follows the firm's latest request. A
	// conversation picked that way is never sent in by itself (mayBeSent).
	//
	// Conversations that are tied to the matter by nothing stay a question for a person.
	if len(candidates) > 1 && candidates[0].own > tieNone {
		best := tieNone
		for _, c := range candidates {
			best = max(best, c.own)
		}
		candidates = slices.DeleteFunc(candidates, func(c candidate) bool { return c.own < best })
		if naming := slices.DeleteFunc(slices.Clone(candidates), func(c candidate) bool { return !c.namesItem }); len(naming) > 0 {
			candidates = naming
		}
		if len(candidates) > 1 {
			g.severalFit = true
			candidates = []candidate{slices.MaxFunc(candidates, func(a, b candidate) int {
				return g.lastAsked(a.thread).Compare(g.lastAsked(b.thread))
			})}
		}
	}
	if len(candidates) == 0 && unclear {
		return core.Thread{}, false, &rules.ReviewError{Reason: "Email conversations with this person were found, but none could be tied to this matter."}
	}
	if len(candidates) == 1 && candidates[0].own > tieItem && candidates[0].other == candidates[0].own {
		return core.Thread{}, false, &rules.ReviewError{Reason: "The email conversation that was found could belong to more than one matter."}
	}
	threads := make([]core.Thread, len(candidates))
	for i, c := range candidates {
		threads[i] = c.thread
	}
	if thread, err = rules.ChooseThread(threads, g.addresses); err != nil {
		return core.Thread{}, false, err
	}
	i := slices.IndexFunc(candidates, func(c candidate) bool { return c.thread.ID == thread.ID })
	return thread, i >= 0 && candidates[i].own >= tieClient, nil
}

// lastAsked is when the firm last wrote to somebody outside in a conversation.
func (g *group) lastAsked(thread core.Thread) time.Time {
	var last time.Time
	for _, m := range thread.Messages {
		if g.sentOutside(m) && m.SentAt.After(last) {
			last = m.SentAt
		}
	}
	return last
}

// search returns the conversations that hold a message the mailbox sent to one of the
// recipients, with one of the terms in it.
func search(ctx context.Context, mailbox gmail.Client, recipients, terms []string) ([]string, error) {
	var ids []string
	for _, to := range recipients {
		for _, term := range terms {
			found, err := mailbox.SearchThreads(ctx, strings.TrimSpace("in:sent "+to+" "+term), maxThreads+1)
			if err != nil {
				return nil, failed("Gmail", err)
			}
			for _, id := range found {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids, nil
}

// noteConversations records that these conversations are the matter's (PRD FR-17): the firm
// wrote in each to this person and named the matter's number or its client, and no other matter
// as clearly. The follow-up is about one of them, but a firm writes to the same attorney about
// the same matter many times, and the Conversations screen lists them all. Each was just read
// for the choice, so this asks Gmail for nothing.
func (g *group) noteConversations(ctx context.Context, threads []core.Thread, ties []int) error {
	if len(threads) == 0 {
		return nil
	}
	return g.inFirm(ctx, g.firm.ID, func(tx pgx.Tx) error {
		for i, thread := range threads {
			link := store.ThreadLink{IntegrationID: g.mailboxID, ThreadID: thread.ID, MatterProviderID: g.matter.ProviderID,
				Method: rules.MatchClientName, Confidence: 0.8}
			if ties[i] == tieNumber {
				link.Method, link.Confidence = rules.MatchMatterNumber, 0.95
			}
			if err := store.LinkThread(ctx, tx, link); err != nil {
				return err
			}
			who, err := store.LoadSenders(ctx, tx, g.mailboxID, thread)
			if err != nil {
				return err
			}
			summary := rules.Summarise(thread, who.Mailbox, g.addresses, who.Staff, who.Ours)
			if _, err := store.SaveThreadSummary(ctx, tx, g.mailboxID, thread.ID, summary); err != nil {
				return err
			}
		}
		return nil
	})
}

// quoted makes a search phrase of text from Clio. Only what cannot be a search operator stays.
func quoted(text string) string {
	return `"` + oneLine(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(".,'&-", r) {
			return r
		}
		return ' '
	}, text)) + `"`
}

// ties compares what the firm wrote in a conversation with this matter and with every other
// matter we know, by the matching rules of the rules package.
func (g *group) ties(thread core.Thread) (own, other int, namesItem bool) {
	var asked core.Message
	for _, m := range thread.Messages {
		if g.sentOutside(m) {
			asked.Subject += m.Subject + "\n"
			asked.Body += m.Body + "\n"
		}
	}
	this := rules.MatchCandidate{Matter: g.matter, Contacts: g.contacts}
	for _, m := range rules.MatchEmail(g.firm, asked, append([]rules.MatchCandidate{this}, g.others...), nil) {
		if m.MatterID == g.matter.ProviderID {
			own = tieOf(m)
		} else {
			other = max(other, tieOf(m))
		}
	}
	for _, t := range g.tasks {
		this.Tasks = []core.Task{t}
		for _, m := range rules.MatchEmail(g.firm, asked, []rules.MatchCandidate{this}, nil) {
			namesItem = namesItem || m.TaskID != ""
		}
	}
	if namesItem {
		own = max(own, tieItem)
	}
	return own, other, namesItem
}

// The rules package decides who sent a message, and exports that only as part of its thread
// functions. These two ask it about a single message.

// sentOutside reports whether the firm really sent this message to somebody outside.
func (g *group) sentOutside(m core.Message) bool {
	return rules.SentOutsideByFirm(m, g.addresses)
}

// fromFirm reports whether the firm really sent this message, to anyone.
func (g *group) fromFirm(m core.Message) bool {
	return rules.SentByFirm(m, g.addresses)
}

// reaches reports whether a message went to the person or someone of their office. When Clio
// holds no address for the person, no recipient can be tied to them and the answer is no: a
// reminder is addressed to the recipients of this message, so a person must look first.
func (g *group) reaches(sent core.Message) bool {
	return slices.ContainsFunc(slices.Concat(sent.To, sent.Cc), func(a core.Address) bool {
		return rules.IsPersonAddress(g.person, a.Email)
	})
}

// forAI returns the conversation as the AI may see it, and the ids of the firm's messages in it.
// Left out are drafts, mail between colleagues, which holds internal notes and would hide a
// reply that came before it, and outside mail that cannot be relied on.
func (g *group) forAI(thread core.Thread) (core.Thread, []string) {
	out, firmIDs := core.Thread{ID: thread.ID}, []string{}
	for _, m := range thread.Messages {
		switch {
		case m.IsDraft:
		case g.sentOutside(m):
			out.Messages = append(out.Messages, m)
			firmIDs = append(firmIDs, m.ID)
		case !g.fromFirm(m) && m.SenderAuthenticated && !m.BodyUncertain:
			out.Messages = append(out.Messages, m)
		}
	}
	return out, firmIDs
}

// messageIDs lists the messages that were really sent or received.
func messageIDs(messages []core.Message) []string {
	var ids []string
	for _, m := range messages {
		if !m.IsDraft {
			ids = append(ids, m.ID)
		}
	}
	return ids
}
