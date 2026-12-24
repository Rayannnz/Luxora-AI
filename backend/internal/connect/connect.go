// Package connect opens a firm's connections to Gmail, Clio and its AI provider.
//
// Feature code never builds a connector itself. It asks a Connectors value, which the
// program creates once at startup. That keeps credentials in one place, and it lets tests
// and the demo point the same feature code at stand-in servers.
package connect

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/secrets"
)

// Connectors opens connections. Each field is a function so that a test can replace one.
type Connectors struct {
	// Gmail opens one connected mailbox of a firm. integrationID is our id of the mailbox.
	Gmail func(ctx context.Context, firmID, integrationID string) (gmail.Client, error)
	// Clio opens the firm's Clio connection. Calls for the same firm return the same client,
	// because the client paces its requests under Clio's limit.
	Clio func(ctx context.Context, firmID string) (clio.Client, error)
	// AI opens the firm's AI provider, with its settings as saved now.
	AI func(ctx context.Context, firmID string) (ai.Client, core.AISettings, error)
}

// ErrNotConnected means the firm has no usable connection of that kind: it was never
// connected, or it needs reconnecting. Report it as an integration error; retrying will not
// help until an administrator connects it.
var ErrNotConnected = errors.New("connect: not connected")

func aiKeyBinding(firmID string) string { return "firm:" + firmID + ":ai_key" }

// SealAIKey encrypts a firm's AI key for the ai_key_encrypted column.
func SealAIKey(box *secrets.Box, firmID string, key core.Secret) ([]byte, error) {
	return box.Seal([]byte(key.Reveal()), aiKeyBinding(firmID))
}

// UnsealAIKey reads what SealAIKey wrote. Nothing saved is no key.
func UnsealAIKey(box *secrets.Box, firmID string, sealed []byte) (core.Secret, error) {
	if sealed == nil {
		return core.Secret{}, nil
	}
	plain, err := box.Open(sealed, aiKeyBinding(firmID))
	if err != nil {
		return core.Secret{}, errors.New("connect: the saved AI key cannot be read with this installation's secret key")
	}
	return core.NewSecret(string(plain)), nil
}

// AIFromSettings is the AI function for real use: it reads the firm's saved settings and
// its key, and builds the client. options come from whoever runs the installation.
func AIFromSettings(pool *pgxpool.Pool, box *secrets.Box, options ai.Options) func(context.Context, string) (ai.Client, core.AISettings, error) {
	return func(ctx context.Context, firmID string) (ai.Client, core.AISettings, error) {
		var settings core.AISettings
		var sealed []byte
		err := db.WithFirm(ctx, pool, firmID, func(tx pgx.Tx) error {
			firm, err := db.LoadFirm(ctx, tx)
			if err != nil {
				return err
			}
			settings = firm.AI
			if options.MaxJobsPerFirm > 0 {
				settings.ConcurrentJobs = min(settings.ConcurrentJobs, options.MaxJobsPerFirm)
			}
			return tx.QueryRow(ctx, "select ai_key_encrypted from firms where id = current_firm()").Scan(&sealed)
		})
		if err != nil {
			return nil, settings, fmt.Errorf("connect: %w", err)
		}
		key, err := UnsealAIKey(box, firmID, sealed)
		if err != nil {
			return nil, settings, err
		}
		client, err := ai.New(settings, key, options)
		return client, settings, err
	}
}
