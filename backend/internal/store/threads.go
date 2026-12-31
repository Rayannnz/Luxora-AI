package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/rules"
)

// Senders is what the firm knows about who sends from one of its mailboxes: what
// rules.Attribution and rules.Summarise need.
type Senders struct {
	Mailbox string        // the mailbox's own address
	Staff   []rules.Staff // everyone who is or was a user of the firm
	// Ours holds the emails of the conversation that the system itself sent, by Gmail's id.
	Ours map[string]*rules.OwnSending
}

// LoadSenders reads who can be named as the sender of the firm's emails in one conversation of
// one mailbox: the firm's users, and what the ledger holds about the emails the system sent.
func LoadSenders(ctx context.Context, tx pgx.Tx, mailboxID string, thread core.Thread) (Senders, error) {
	out := Senders{Ours: map[string]*rules.OwnSending{}}
	if err := tx.QueryRow(ctx, "select coalesce(account_reference, '') from integrations where id = $1", mailboxID).Scan(&out.Mailbox); err != nil {
		return out, fmt.Errorf("store: reading a mailbox's address: %w", err)
	}
	// A removed user keeps their row, so an old email still has its sender's name. Whoever
	// has the address now comes first.
	rows, err := tx.Query(ctx, "select name, email from users order by role = 'none', created_at, id")
	if err != nil {
		return out, fmt.Errorf("store: reading users: %w", err)
	}
	if out.Staff, err = pgx.CollectRows(rows, pgx.RowToStructByPos[rules.Staff]); err != nil {
		return out, fmt.Errorf("store: reading users: %w", err)
	}
	ids := make([]string, len(thread.Messages))
	for i, m := range thread.Messages {
		ids[i] = m.ID
	}
	// The two action types are drafts.Reminder and drafts.Answer: that package imports this one.
	//
	// ponytail: a sending is found by Gmail's ids of the conversation and of the message, which
	// are unique in one mailbox only. Two mailboxes of one firm with the same two ids would
	// share the answer. Gmail's ids are long random numbers; add the mailbox to the ledger's
	// row if that ever happens.
	rows, err = tx.Query(ctx, `
		select x.provider_response_reference, coalesce(u.name, ''), coalesce(u.email, '')
		from action_executions x
		left join approvals a on a.id = x.approval_id
		left join users u on u.id = a.reviewer_id
		where x.action_type in ('gmail.send_reminder', 'gmail.send_answer') and x.execution_status = 'succeeded'
		  and x.target_record_id = $1 and x.provider_response_reference = any($2)`, thread.ID, ids)
	if err != nil {
		return out, fmt.Errorf("store: reading sendings: %w", err)
	}
	var id string
	var by rules.Staff
	if _, err = pgx.ForEachRow(rows, []any{&id, &by.Name, &by.Email}, func() error {
		out.Ours[id] = &rules.OwnSending{ApprovedBy: by}
		return nil
	}); err != nil {
		return out, fmt.Errorf("store: reading sendings: %w", err)
	}
	return out, nil
}

// ThreadLink says that a conversation in a mailbox belongs to a matter, and how we know. Name
// the matter by our id or by Clio's.
type ThreadLink struct {
	IntegrationID, ThreadID    string
	MatterID, MatterProviderID string
	Method                     rules.MatchMethod
	Confidence                 float64
	// ByPerson is true when a person said so. Only that brings back a conversation that a
	// person had called not related, or changes a link that a person or the firm's own words made.
	ByPerson bool
}

// LinkThread records that a conversation is a matter's. A conversation that is already
// linked stays as it is unless a person says otherwise, with one exception (DECISIONS 15.1): a
// link that the rules made from an address alone gives way to the firm's own words, which are
// a matter's number in what the firm wrote, or the conversation of a matter's follow-up. An
// address is a guess, and a wrong one when the firm wrote about a matter that was made in Clio
// minutes before and had not been read yet.
//
// An email that arrives uses the exception only when the reply workflow accepted its match by
// the matter's number: that takes a verified sender whom Clio holds for the matter as well
// (rules.MatchEmail), and a number that a stranger writes is never accepted.
func LinkThread(ctx context.Context, tx pgx.Tx, l ThreadLink) error {
	_, err := tx.Exec(ctx, `
		insert into matter_threads (firm_id, integration_id, provider_thread_id, matter_id, link_method, link_confidence)
		select current_firm(), $1::uuid, $2, m.id, $5, $6 from matters m
		where ($3 <> '' and m.id::text = $3) or ($4 <> '' and m.provider_matter_id = $4)
		limit 1
		on conflict (integration_id, provider_thread_id) do update
		set matter_id = excluded.matter_id, link_method = excluded.link_method, link_confidence = excluded.link_confidence,
		    state = 'linked', updated_at = now()
		where $7::boolean
		   or (matter_threads.state = 'linked' and matter_threads.link_method = 'sender_address'
		       and excluded.link_method in ('matter_number', 'follow_up'))`,
		l.IntegrationID, l.ThreadID, l.MatterID, l.MatterProviderID, string(l.Method), l.Confidence, l.ByPerson)
	if err != nil {
		return fmt.Errorf("store: linking a conversation to a matter: %w", err)
	}
	return nil
}

// SaveThreadSummary keeps who is in a conversation and when. linked is false, and nothing is
// kept, when the conversation belongs to no matter.
func SaveThreadSummary(ctx context.Context, tx pgx.Tx, integrationID, threadID string, s rules.ThreadSummary) (linked bool, err error) {
	when := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	tag, err := tx.Exec(ctx, `
		update matter_threads
		set subject = $3, people = $4, senders = $5, message_ids = $6, message_count = $7,
		    first_message_at = $8, last_message_at = coalesce($9, last_message_at), summarised_at = now(), updated_at = now()
		where integration_id = $1 and provider_thread_id = $2`,
		integrationID, threadID, s.Subject, append([]rules.ThreadPerson{}, s.People...), append([]rules.SentBy{}, s.Senders...),
		append([]string{}, s.MessageIDs...), s.Messages, when(s.First), when(s.Last))
	if err != nil {
		return false, fmt.Errorf("store: saving the summary of a conversation: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// MatterThread is one conversation of a matter, as kept. The ids are ours, but ThreadID,
// which is Gmail's.
type MatterThread struct {
	ID, MatterID, ThreadID string
	Method                 string
	Confidence             float64
	// Summarised is false until the conversation was read once: its summary is then empty.
	Summarised bool
	rules.MatterThread
}

// MatterThreads lists the conversations that are linked to a matter, or to any matter when
// matterID is empty, the latest first.
func MatterThreads(ctx context.Context, tx pgx.Tx, matterID string) ([]MatterThread, error) {
	rows, err := tx.Query(ctx, `
		select id::text, matter_id::text, integration_id::text, provider_thread_id, link_method, link_confidence::float8,
		       subject, people, senders, message_ids, message_count, first_message_at, last_message_at, summarised_at is not null
		from matter_threads
		where state = 'linked' and ($1 = '' or matter_id::text = $1)
		order by last_message_at desc nulls last, id`, matterID)
	if err != nil {
		return nil, fmt.Errorf("store: reading conversations: %w", err)
	}
	var out []MatterThread
	var t MatterThread
	var first, last *time.Time
	_, err = pgx.ForEachRow(rows, []any{&t.ID, &t.MatterID, &t.MailboxID, &t.ThreadID, &t.Method, &t.Confidence,
		&t.Subject, &t.People, &t.Senders, &t.MessageIDs, &t.Messages, &first, &last, &t.Summarised}, func() error {
		row := t
		if first != nil {
			row.First = *first
		}
		if last != nil {
			row.Last = *last
		}
		out = append(out, row)
		t, first, last = MatterThread{}, nil, nil
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: reading conversations: %w", err)
	}
	return out, nil
}
