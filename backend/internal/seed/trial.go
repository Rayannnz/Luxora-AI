package seed

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/core"
)

// TrialFirmName is the firm of a trial with a real mailbox. Trial looks for it to avoid adding
// it twice.
const TrialFirmName = "Trial Law Firm"

const trialAdminName = "Trial Administrator"

// Trial adds the firm for a trial with a real Gmail mailbox and returns its id and timezone.
//
// The firm is set up as `luxora add-firm` does it: its administrator signs in with Google as
// adminEmail, and its one mailbox waits to be connected on the Connections page. Two things
// differ, because Clio is a stand-in here: the Clio connection is marked as connected, and
// until the follow-up monitor first looks at the firm it is open around the clock, with the
// stand-in at aiEndpoint as its AI provider. After that the settings belong to whoever runs
// the trial, who may choose a real provider. The firm also starts with the sample firm's
// instructions as its active version, because the AI is not used without one.
func Trial(ctx context.Context, owner *pgxpool.Pool, adminEmail, aiEndpoint string) (firmID, timezone string, err error) {
	admin := auth.NewUser{Name: trialAdminName, Email: adminEmail, Role: core.RoleAdministrator}
	err = owner.QueryRow(ctx, "select id::text from firms where name = $1", TrialFirmName).Scan(&firmID)
	if errors.Is(err, pgx.ErrNoRows) {
		// The sign-off line is the first firm's, as in the PRD.
		firmID, err = auth.AddFirm(ctx, owner, auth.NewFirm{Name: TrialFirmName, AdminName: admin.Name, AdminEmail: admin.Email,
			SignOffLine: "Baksh Law Closing", Mailboxes: []string{"Closings mailbox"}})
	}
	if err != nil {
		return "", "", fmt.Errorf("seed: trial: %w", err)
	}
	err = pgx.BeginFunc(ctx, owner, func(tx pgx.Tx) error {
		// The address in the settings may have been corrected since the firm was added.
		var known bool
		if err := tx.QueryRow(ctx, "select exists (select from users where firm_id = $1 and lower(email) = lower($2))", firmID, admin.Email).
			Scan(&known); err != nil {
			return err
		}
		if !known {
			if len(admin.Check()) > 0 {
				return errors.New("the administrator's address is not an email address")
			}
			if _, err := auth.AddUser(ctx, tx, firmID, admin); err != nil {
				return err
			}
		}
		// A new firm has no instructions, and without an active version the AI is not used. These
		// are the sample firm's, to begin with.
		var sample settingsFile
		if err := load("settings.json", &sample); err != nil {
			return err
		}
		for _, v := range sample.Instructions {
			if !v.Active {
				continue
			}
			if _, err := tx.Exec(ctx, `
				insert into instruction_versions (firm_id, version, body, created_by_name, active)
				select $1, 1, $2, $3, true where not exists (select from instruction_versions where firm_id = $1)`,
				firmID, v.Text, trialAdminName); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			update firms set opens_at = '00:00', closes_at = '23:59', working_days = '{mon,tue,wed,thu,fri,sat,sun}',
				ai_provider = 'local', ai_endpoint = $2, ai_model = 'stand-in', ai_concurrent_jobs = 4
			where id = $1 and last_daily_run_on is null`, firmID, aiEndpoint); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			update integrations set status = 'connected', account_reference = 'Stand-in Clio', updated_at = now(),
				scopes = '{"This is the stand-in Clio of a trial. It holds one invented matter, and nothing in it leaves this machine."}'
			where firm_id = $1 and provider = 'clio' and status = 'not_connected'`, firmID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, "select timezone from firms where id = $1", firmID).Scan(&timezone)
	})
	if err != nil {
		return "", "", fmt.Errorf("seed: trial: %w", err)
	}
	return firmID, timezone, nil
}
