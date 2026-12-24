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

// formerStaff is a mailbox. Thread is the only method of gmail.Client that returns messages; a
// test fails when another one is added.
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
	// Read every time, and after the thread: a client can outlive a removal.
	removed, err := f.removed(ctx)
	if err != nil {
		return core.Thread{}, err
	}
	for i := range thread.Messages {
		m := &thread.Messages[i]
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
	return thread, nil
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
