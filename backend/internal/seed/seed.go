// Package seed fills a development database with one sample firm, so the API and the web
// app have something to show. The data comes from the contract files, which are the same
// invented sample the web app was built on.
//
// It is for development and demos only. Creating a firm is provisioning: it runs as the
// role that owns the tables, never as the application role.
package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/contract"
)

// FirmName is the sample firm's name. Dev looks for it to avoid seeding twice.
const FirmName = "Sample Law Firm"

type settingsFile struct {
	AI struct {
		Provider       string `json:"provider"`
		Endpoint       string `json:"endpoint"`
		Model          string `json:"model"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
		ContextTokens  int    `json:"contextTokens"`
		ConcurrentJobs int    `json:"concurrentJobs"`
	} `json:"ai"`
	BusinessHours struct {
		Timezone string   `json:"timezone"`
		OpensAt  string   `json:"opensAt"`
		ClosesAt string   `json:"closesAt"`
		Days     []string `json:"days"`
	} `json:"businessHours"`
	EmailFormat struct {
		SignOffLine      string `json:"signOffLine"`
		Footer           string `json:"footer"`
		FollowUpTaskRule string `json:"followUpTaskRule"`
	} `json:"emailFormat"`
	Instructions []struct {
		Version   string    `json:"version"` // "v4"
		CreatedAt time.Time `json:"createdAt"`
		CreatedBy string    `json:"createdBy"`
		Active    bool      `json:"active"`
		Text      string    `json:"text"`
	} `json:"instructions"`
}

type userFile []struct {
	Name         string     `json:"name"`
	Email        string     `json:"email"`
	Role         string     `json:"role"`
	LastSignInAt *time.Time `json:"lastSignInAt"`
}

type connectionsFile struct {
	Connections []struct {
		Provider      string     `json:"provider"` // "Gmail" or "Clio"
		Name          string     `json:"name"`
		Account       *string    `json:"account"`
		Status        string     `json:"status"`
		Note          *string    `json:"note"`
		Permissions   []string   `json:"permissions"`
		LastCheckedAt *time.Time `json:"lastCheckedAt"`
		IsDefault     bool       `json:"isDefault"`
		HandlesFields []string   `json:"handlesFields"`
	} `json:"connections"`
	Labels []struct {
		Label   string `json:"label"`
		Found   bool   `json:"found"`
		Mailbox string `json:"mailbox"`
	} `json:"labels"`
}

func load(name string, into any) error {
	body, err := contract.File(name)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, into)
}

// Dev adds the sample firm and returns its id. If the firm is already there it changes
// nothing and returns the existing id.
func Dev(ctx context.Context, owner *pgxpool.Pool) (string, error) {
	var settings settingsFile
	var users userFile
	var connections connectionsFile
	for name, into := range map[string]any{"settings.json": &settings, "users.json": &users, "connections.json": &connections} {
		if err := load(name, into); err != nil {
			return "", fmt.Errorf("seed: %s: %w", name, err)
		}
	}

	var firmID string
	err := pgx.BeginFunc(ctx, owner, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "select id::text from firms where name = $1", FirmName).Scan(&firmID)
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		// The Clio field and role names are the first firm's, as recorded in the PRD.
		fieldNames := `{"law_firm_name":"LAW FIRM NAME","law_firm_email":"LAW FIRM EMAIL ADDRESS",
			"law_firm_telephone":"LAW FIRM TELEPHONE","title_company":"TITLE COMPANY",
			"lender_attorney":"LENDER ATTORNEY","special_instructions":"SPECIAL INSTRUCTIONS",
			"dead":"DEAD","bank_closing":"BANK CLOSING"}`
		err = tx.QueryRow(ctx, `
			insert into firms (name, timezone, opens_at, closes_at, working_days, sign_off_line, footer,
				follow_up_task_rule, attorney_roles, custom_field_names,
				ai_provider, ai_endpoint, ai_model, ai_timeout_seconds, ai_context_tokens, ai_concurrent_jobs)
			values ($1, $2, $3::time, $4::time, $5, $6, $7, $8, '{Seller Attorney,Buyer Attorney}', $9::jsonb,
				$10, $11, $12, $13, $14, $15)
			returning id::text`,
			FirmName, settings.BusinessHours.Timezone, settings.BusinessHours.OpensAt, settings.BusinessHours.ClosesAt,
			settings.BusinessHours.Days, settings.EmailFormat.SignOffLine, settings.EmailFormat.Footer,
			settings.EmailFormat.FollowUpTaskRule, fieldNames,
			settings.AI.Provider, settings.AI.Endpoint, settings.AI.Model,
			settings.AI.TimeoutSeconds, settings.AI.ContextTokens, settings.AI.ConcurrentJobs).Scan(&firmID)
		if err != nil {
			return err
		}

		for _, u := range users {
			if _, err := tx.Exec(ctx, `insert into users (firm_id, email, name, role, last_sign_in_at, joined_at)
				values ($1, $2, $3, $4, $5, now())`, firmID, u.Email, u.Name, u.Role, u.LastSignInAt); err != nil {
				return err
			}
		}

		for _, v := range settings.Instructions {
			var number int
			if _, err := fmt.Sscanf(v.Version, "v%d", &number); err != nil {
				return fmt.Errorf("instruction version %q: %w", v.Version, err)
			}
			if _, err := tx.Exec(ctx, `insert into instruction_versions
				(firm_id, version, body, created_by_name, active, created_at) values ($1, $2, $3, $4, $5, $6)`,
				firmID, number, v.Text, v.CreatedBy, v.Active, v.CreatedAt); err != nil {
				return err
			}
		}

		mailboxIDs := map[string]string{}
		for _, c := range connections.Connections {
			note := ""
			if c.Note != nil && c.Status == "needs_reconnecting" {
				note = *c.Note
			}
			var id string
			err := tx.QueryRow(ctx, `insert into integrations
				(firm_id, provider, name, account_reference, status, status_note, scopes, is_default, handles_fields, last_successful_sync_at)
				values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) returning id::text`,
				firmID, strings.ToLower(c.Provider), c.Name, c.Account, c.Status, note, c.Permissions,
				c.IsDefault, append([]string{}, c.HandlesFields...), c.LastCheckedAt).Scan(&id)
			if err != nil {
				return err
			}
			if c.Account != nil {
				mailboxIDs[*c.Account] = id
			}
		}
		for _, l := range connections.Labels {
			id, known := mailboxIDs[l.Mailbox]
			if !known {
				return fmt.Errorf("label %q names an unknown mailbox", l.Label)
			}
			if _, err := tx.Exec(ctx, `insert into gmail_labels (firm_id, integration_id, label_name, found, checked_at)
				values ($1, $2, $3, $4, now())`, firmID, id, l.Label, l.Found); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("seed: %w", err)
	}
	return firmID, nil
}
