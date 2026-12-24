package connect

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
)

// FormerStaff makes later mail from a removed user's address unverified. The address stays one
// of the firm's, so that what they wrote while employed still counts, but they may still control
// it. By the rules such a message claims the firm without proof, and a person must look.
func FormerStaff(pool *pgxpool.Pool, c Connectors) Connectors {
	open := c.Gmail
	c.Gmail = func(ctx context.Context, firmID, integrationID string) (gmail.Client, error) {
		client, err := open(ctx, firmID, integrationID)
		if err != nil {
			return nil, err
		}
		return &formerStaff{Client: client, pool: pool, firmID: firmID}, nil
	}
	return c
}

// formerStaff is a mailbox. Thread and Draft are the methods of gmail.Client that return
// messages; a test fails when another one is added.
type formerStaff struct {
	gmail.Client
	pool   *pgxpool.Pool
	firmID string
}

func (f *formerStaff) Thread(ctx context.Context, threadID string) (core.Thread, error) {
	thread, err := f.Client.Thread(ctx, threadID)
	if err != nil {
		return core.Thread{}, err
	}
	if err := f.check(ctx, thread.Messages); err != nil {
		return core.Thread{}, err
	}
	return thread, nil
}

func (f *formerStaff) Draft(ctx context.Context, draftID string) (core.Message, error) {
	draft, err := f.Client.Draft(ctx, draftID)
	if err != nil {
		return core.Message{}, err
	}
	messages := []core.Message{draft}
	if err := f.check(ctx, messages); err != nil {
		return core.Message{}, err
	}
	return messages[0], nil
}

// check takes the trust from the messages of people who were removed from the firm.
func (f *formerStaff) check(ctx context.Context, messages []core.Message) error {
	// Read every time, and after the messages: a client can outlive a removal.
	removed, err := f.removed(ctx)
	if err != nil {
		return err
	}
	for i := range messages {
		m := &messages[i]
		at, former := removed[strings.ToLower(strings.TrimSpace(m.From.Email))]
		if !former || slices.Contains(m.LabelIDs, "SENT") {
			continue
		}
		// SentAt is Gmail's own time of receipt, not the Date header. A message without one
		// (1970) is not known to be from before.
		if m.SentAt.Unix() <= 0 || !m.SentAt.Before(at) {
			m.SenderAuthenticated = false
		}
	}
	return nil
}

// removed gives the time of removal for each address that no current user of the firm has. One
// whose time is not known counts as removed from the start.
func (f *formerStaff) removed(ctx context.Context) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	err := db.WithFirm(ctx, f.pool, f.firmID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select lower(trim(email)), coalesce(max(removed_at), to_timestamp(0)) from users
			group by 1 having bool_and(role = 'none')`)
		if err != nil {
			return err
		}
		var address string
		var at time.Time
		_, err = pgx.ForEachRow(rows, []any{&address, &at}, func() error { out[address] = at; return nil })
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("connect: reading the removed users: %w", err)
	}
	return out, nil
}
