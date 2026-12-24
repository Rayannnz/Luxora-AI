package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
	"luxora/backend/internal/ledger"
	"luxora/backend/internal/rules"
)

func (s *Server) disconnect(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var name, provider string
	check := func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		var status string
		err := tx.QueryRow(ctx, "select name, provider, status from integrations where id = $1 for update", id).Scan(&name, &provider, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err == nil && s.standIn(provider) {
			return errStandIn
		}
		if err == nil && status == "not_connected" {
			return &apiError{status: http.StatusConflict, code: "not_connected", message: "This account is already disconnected."}
		}
		return err
	}
	if err := s.inFirm(r, check); err != nil {
		return err
	}
	// Before the tokens are erased, because withdrawing needs them. Outside a transaction,
	// because it asks Google or Clio. They are erased whatever the answer is.
	withdrawn := s.Auth.Withdraw(r.Context(), UserFrom(r.Context()).FirmID, id)
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := check(ctx, tx, user); err != nil {
			return err
		}
		// The account's address stays: the rules need it to recognise the firm's own messages.
		if _, err := tx.Exec(ctx, `update integrations set status = 'not_connected', status_note = '', scopes = '{}',
			credentials_encrypted = null, updated_at = now() where id = $1`, id); err != nil {
			return err
		}
		summary := name + " was disconnected and its saved access was erased."
		switch {
		case !withdrawn:
			summary += " The provider did not confirm that the access was withdrawn there."
		case provider == "clio":
			// Clio offers no way to withdraw the whole grant from here.
			summary += " The access in use was withdrawn at Clio. The app stays listed in Clio until a person removes it there."
		default:
			summary += " The access was withdrawn at Google."
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "integration.disconnected",
			ResourceType: "integration", ResourceID: id, Summary: summary})
	})
}

// removable is an SQL condition on integrations. A mailbox that was ever connected stays: the
// rules recognise the firm's own old messages by its address, and its emails hang on its row.
const removable = `(provider = 'gmail' and status = 'not_connected' and coalesce(account_reference, '') = '' and not sends_reminders)`

// mailboxName reads the form that names a mailbox.
func mailboxName(r *http.Request) (string, error) {
	var body struct {
		Name string `json:"name"`
	}
	if err := readBody(r, &body); err != nil {
		return "", err
	}
	name := strings.TrimSpace(body.Name)
	switch {
	case name == "":
		return "", invalid(map[string]string{"name": "Enter a name for the mailbox."})
	case utf8.RuneCountInString(name) > 100:
		return "", invalid(map[string]string{"name": "Keep it under 100 characters."})
	}
	return name, nil
}

// nameIsFree refuses a name that another mailbox has. except is the mailbox being renamed, or "".
func nameIsFree(ctx context.Context, tx pgx.Tx, name, except string) error {
	var taken bool
	err := tx.QueryRow(ctx, `select exists (select from integrations
		where provider = 'gmail' and lower(name) = lower($1) and id::text <> lower($2))`, name, except).Scan(&taken)
	if err == nil && taken {
		return invalid(map[string]string{"name": "Another mailbox has this name."})
	}
	return err
}

// lockMailbox reads one of the firm's mailboxes for a change. It locks the firm, as connecting an
// account does, because the changes look at the firm's other mailboxes too.
func lockMailbox(ctx context.Context, tx pgx.Tx, id string) (name, status string, sendsReminders, canRemove bool, err error) {
	if err = lockFirm(ctx, tx); err != nil {
		return
	}
	err = tx.QueryRow(ctx, "select name, status, sends_reminders, "+removable+" from integrations where id = $1 and provider = 'gmail' for update", id).
		Scan(&name, &status, &sendsReminders, &canRemove)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNotFound
	}
	return
}

func recordMailbox(ctx context.Context, tx pgx.Tx, user core.User, id, event, summary string) error {
	return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: event,
		ResourceType: "integration", ResourceID: id, Summary: summary})
}

func (s *Server) addMailbox(r *http.Request) error {
	name, err := mailboxName(r)
	if err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		if err := nameIsFree(ctx, tx, name, ""); err != nil {
			return err
		}
		var id string
		// A firm's first mailbox sends its reminders.
		if err := tx.QueryRow(ctx, `insert into integrations (firm_id, provider, name, sends_reminders)
			values (current_firm(), 'gmail', $1, not exists (select from integrations where provider = 'gmail' and sends_reminders))
			returning id::text`, name).Scan(&id); err != nil {
			return err
		}
		return recordMailbox(ctx, tx, user, id, "mailbox.added", name+" was added. It is not connected yet.")
	})
}

func (s *Server) renameMailbox(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	name, err := mailboxName(r)
	if err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		before, _, _, _, err := lockMailbox(ctx, tx, id)
		if err != nil || before == name {
			return err
		}
		if err := nameIsFree(ctx, tx, name, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "update integrations set name = $2, updated_at = now() where id = $1", id, name); err != nil {
			return err
		}
		return recordMailbox(ctx, tx, user, id, "mailbox.renamed", fmt.Sprintf("%s was renamed to %s.", before, name))
	})
}

func (s *Server) sendRemindersFrom(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		name, status, already, _, err := lockMailbox(ctx, tx, id)
		if err != nil || already {
			return err
		}
		if status != "connected" {
			return &apiError{status: http.StatusConflict, code: "not_connected", message: "Connect this mailbox first. Reminders cannot be drafted in it until then."}
		}
		if _, err := tx.Exec(ctx, `update integrations set sends_reminders = (id = $1), updated_at = now()
			where provider = 'gmail' and sends_reminders <> (id = $1)`, id); err != nil {
			return err
		}
		return recordMailbox(ctx, tx, user, id, "mailbox.reminders_chosen", "Reminders are sent from "+name+" from now on.")
	})
}

func (s *Server) removeMailbox(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		name, status, reminders, canRemove, err := lockMailbox(ctx, tx, id)
		if err != nil {
			return err
		}
		switch {
		case status != "not_connected":
			return &apiError{status: http.StatusConflict, code: "connected", message: "Disconnect this mailbox first."}
		case reminders:
			return &apiError{status: http.StatusConflict, code: "sends_reminders", message: "Reminders are sent from this mailbox. Choose another mailbox for them first."}
		case !canRemove:
			return &apiError{status: http.StatusConflict, code: "was_connected",
				message: "This mailbox was connected before. It stays in the list, because the system recognises the firm's own older messages by its address."}
		}
		if _, err := tx.Exec(ctx, "delete from integrations where id = $1", id); err != nil {
			return err
		}
		return recordMailbox(ctx, tx, user, id, "mailbox.removed", name+" was removed. It had never been connected.")
	})
}

func (s *Server) createLabel(r *http.Request) error {
	var body struct {
		Mailbox string          `json:"mailbox"`
		Label   core.GmailLabel `json:"label"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if body.Label != core.LabelTaskDraft && body.Label != core.LabelEmailReplies {
		return invalid(map[string]string{"label": "Choose one of the two labels the system uses."})
	}
	ctx, user := r.Context(), UserFrom(r.Context())
	var mailboxID string
	var made int
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		err := tx.QueryRow(ctx, `select id::text from integrations
			where provider = 'gmail' and lower(account_reference) = lower($1)
			order by status = 'connected' desc, created_at limit 1`, strings.TrimSpace(body.Mailbox)).Scan(&mailboxID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `select count(*) from action_executions
			where action_type = 'gmail.create_label' and target_record_id = $1 and execution_status = 'succeeded'`,
			mailboxID+"/"+string(body.Label)).Scan(&made)
	})
	if err != nil {
		return err
	}

	const consequence = "the label was not created"
	client, err := s.Connectors.Gmail(ctx, user.FirmID, mailboxID)
	if err != nil {
		return gmailUnavailable(err, consequence)
	}
	labelID, found, err := client.FindLabel(ctx, body.Label)
	if err != nil {
		return gmailUnavailable(err, consequence)
	}
	if !found {
		// The number of times it was made before is part of the key, so that a label someone
		// deleted in Gmail can be made again, while a double click makes one.
		key, err := rules.Key("create_label", map[string]string{
			"firm": user.FirmID, "mailbox": mailboxID, "label": string(body.Label), "made_before": strconv.Itoa(made)})
		if err != nil {
			return err
		}
		labelID, _, err = ledger.Do(ctx, s.Pool, user.FirmID, ledger.Action{
			Key: key, Type: "gmail.create_label", TargetID: mailboxID + "/" + string(body.Label),
			Summary: fmt.Sprintf("Created the %s label.", body.Label), ActorID: user.ID, ActorName: user.Name,
		}, func(ctx context.Context) (string, bool, error) {
			return client.FindLabel(ctx, body.Label)
		}, func(ctx context.Context) (string, error) {
			return client.CreateLabel(ctx, body.Label)
		})
		if errors.Is(err, ledger.ErrInProgress) {
			return &apiError{status: http.StatusConflict, code: "in_progress", message: "The label is being created now. Reload the page in a moment."}
		}
		if err != nil {
			s.Log.Warn("a Gmail label could not be created", "integration", mailboxID, "error", err.Error())
			return gmailUnavailable(err, consequence)
		}
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		if _, err := tx.Exec(ctx, `
			insert into gmail_labels (firm_id, integration_id, label_name, label_id, found, checked_at)
			values (current_firm(), $1, $2, $3, true, $4)
			on conflict (integration_id, label_name) do update set label_id = excluded.label_id, found = true, checked_at = excluded.checked_at`,
			mailboxID, string(body.Label), labelID, s.Clock.Now()); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "gmail.label_confirmed",
			ResourceType: "integration", ResourceID: mailboxID, Summary: fmt.Sprintf("The %s label is in the mailbox.", body.Label)})
	})
}

func (s *Server) replayJob(r *http.Request) error {
	id, err := numberIn(r, "id", "J-")
	if err != nil {
		return err
	}
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		// River's tables have no row-level security: the firm_id condition is the separation.
		var state string
		err := tx.QueryRow(ctx, "select state::text from "+riverJobs+" where id = $1 and args->>'firm_id' = $2 for update",
			id, user.FirmID).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		// A job that gave up is discarded. One that needs a person's fix first is cancelled.
		if state != "discarded" && state != "cancelled" {
			return &apiError{status: http.StatusConflict, code: "not_failed", message: "This job is no longer in the failed list."}
		}
		if _, err := s.Queue.JobRetryTx(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "job.replayed",
			ResourceType: "job", ResourceID: fmt.Sprintf("J-%d", id), Summary: "Replayed a failed job."})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return &apiError{status: http.StatusConflict, code: "already_queued", message: "The same job is already waiting to run."}
	}
	return err
}
