package seed

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DemoMailbox is the sample firm's mailbox that sends reminders, as in connections.json.
const DemoMailbox = "closings@example.com"

// DemoContacts are the sample firm's lists of contacts. The stand-in mailbox holds an unread
// email of the VIP client and of the lead source (internal/standins), so the email dashboard
// has something to show. Nobody wrote from the priority contact.
//
// The first two were taken from Clio's address book, as every priority contact and VIP client
// is (DECISIONS.md 16.6): ClioID is their id in the stand-in Clio, which holds them. The VIP
// client is a client there, so the reading of Clio makes her a priority contact as well.
var DemoContacts = []struct {
	Kind, Name, Email, ClioID string
	Client                    bool
}{
	{Kind: "priority", Name: "Northgate Title Agency", Email: "orders@northgate-title.example", ClioID: "82"},
	{Kind: "vip", Name: "Morgan Ellis", Email: "morgan.ellis@ellis-family.example", ClioID: "81", Client: true},
	{Kind: "lead", Name: "Website enquiry form", Email: "enquiries@forms.example"},
}

// Demo adds the sample firm and, until the follow-up monitor first looks at it, sets it up for the stand-in
// servers: open around the clock, so the demo works at any hour, and with its AI provider at
// aiEndpoint. After that the settings belong to whoever uses the demo. It returns the firm's
// id and its timezone.
func Demo(ctx context.Context, owner *pgxpool.Pool, aiEndpoint string) (firmID, timezone string, err error) {
	if firmID, err = Dev(ctx, owner); err != nil {
		return "", "", err
	}
	err = pgx.BeginFunc(ctx, owner, func(tx pgx.Tx) error {
		// 23:59 is the latest closing time there is, so work that falls in the last minute of
		// a day waits for that minute to end.
		changed, err := tx.Exec(ctx, `
			update firms set opens_at = '00:00', closes_at = '23:59', working_days = '{mon,tue,wed,thu,fri,sat,sun}',
				ai_provider = 'local', ai_endpoint = $2, ai_model = 'stand-in', ai_concurrent_jobs = 4
			where id = $1 and last_daily_run_on is null`, firmID, aiEndpoint)
		if err != nil {
			return err
		}
		if changed.RowsAffected() > 0 {
			// The sample's connections say they were checked on a fixed day, and its labels
			// what was found then. Nothing has been checked yet.
			if _, err := tx.Exec(ctx, "update integrations set last_successful_sync_at = null where firm_id = $1 and status = 'connected'", firmID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "delete from gmail_labels where firm_id = $1", firmID); err != nil {
				return err
			}
			for _, c := range DemoContacts {
				if _, err := tx.Exec(ctx, `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, $2, $3, $4, $5)
					on conflict do nothing`, firmID, c.Kind, c.Name, c.Email, c.ClioID); err != nil {
					return err
				}
			}
		}
		return tx.QueryRow(ctx, "select timezone from firms where id = $1", firmID).Scan(&timezone)
	})
	if err != nil {
		return "", "", fmt.Errorf("seed: demo: %w", err)
	}
	return firmID, timezone, nil
}
