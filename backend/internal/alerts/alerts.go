// Package alerts tells administrators when something needs them (PRD FR-11): a connection that
// needs reconnecting, a mailbox that is no longer checked, a queue that is backing up, and jobs
// that keep failing.
//
//	alerts_check   looks at every firm, every five minutes, around the clock: an alert is not a
//	               business action, so business hours do not apply (PRD FR-10).
//	alert_webhook  posts one alert to the address set by whoever runs the installation.
//
// An alert is written to the firm's audit log and to the program's log at error level, once per
// condition per day of the firm. It holds names from our own settings, ids and counts. It never
// holds email text, a subject, a job's error, a token or a key.
//
// These jobs run in the worker, so nothing here can tell that no worker is running. The
// container's own health check and restart policy are for that.
package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
	"luxora/backend/migrations"
)

const (
	checkEvery = 5 * time.Minute
	// A mailbox is late after three missed checks, and never before staleAfter: a check may
	// take 15 minutes and wait 5 more for its next attempt.
	staleAfter = 30 * time.Minute
	// backlogAfter is how long a job may wait for a free worker. PRD section 8 aims at two minutes.
	backlogAfter = 15 * time.Minute
	// failingAttempts is how many failed attempts make a job that still tries "keep failing".
	failingAttempts = 4
	// gaveUpWithin is how far back a check looks for jobs that gave up. It is longer than
	// checkEvery, so none is missed, and short, so yesterday's are not reported again today.
	gaveUpWithin = time.Hour
)

// The event types in the audit log.
const (
	NeedsReconnecting  = "alert.needs_reconnecting"
	MailboxNotChecked  = "alert.mailbox_not_checked"
	QueueBacklog       = "alert.queue_backlog"
	JobsFailing        = "alert.jobs_failing"
	ProgramJobsFailing = "alert.program_jobs_failing"
)

// Deps is what the jobs need from the program.
type Deps struct {
	Pool  *pgxpool.Pool
	Clock core.Clock
	Log   *slog.Logger
	// WebhookURL receives every alert as JSON. Empty means none. It can hold a secret, as the
	// addresses of chat services do, so it is never logged.
	WebhookURL string
}

// Register adds the workers of this package. The program must also pass PeriodicJobs to the queue.
func Register(workers *river.Workers, deps Deps) error {
	if deps.WebhookURL != "" {
		u, err := url.Parse(deps.WebhookURL)
		if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			return errors.New("alerts: LUXORA_ALERT_WEBHOOK_URL must be a full http or https address")
		}
	}
	river.AddWorker(workers, &checkWorker{Deps: deps})
	river.AddWorker(workers, &webhookWorker{Deps: deps})
	return nil
}

// PeriodicJobs returns the check. It does not run at start: after a night switched off, every
// mailbox is late for the minute it takes to check it.
func PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(
		river.PeriodicInterval(checkEvery),
		func() (river.JobArgs, *river.InsertOpts) { return CheckArgs{}, nil },
		&river.PeriodicJobOpts{ID: "alerts_check"},
	)}
}

// CheckArgs has no firm: the job looks at every firm.
type CheckArgs struct{}

func (CheckArgs) Kind() string { return "alerts_check" }

// InsertOpts: one check at a time. A failed one is not tried again, because the next one looks at
// the same things.
func (CheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
		rivertype.JobStateRetryable, rivertype.JobStateScheduled,
	}}}
}

type checkWorker struct {
	river.WorkerDefaults[CheckArgs]
	Deps
}

func (w *checkWorker) Work(ctx context.Context, _ *river.Job[CheckArgs]) error {
	firms, err := db.SystemFirms(ctx, w.Pool)
	if err != nil {
		return fmt.Errorf("alerts: %w", err)
	}
	var problems []error
	for _, firm := range firms {
		if err := w.firm(ctx, firm); err != nil {
			problems = append(problems, fmt.Errorf("alerts: firm %s: %w", firm.ID, err))
		}
	}
	return errors.Join(problems...)
}

// alert is one condition of one firm. Its type and resource say which condition it is.
type alert struct{ kind, resourceType, resourceID, text string }

func (w *checkWorker) firm(ctx context.Context, f db.FirmSchedule) error {
	now := w.Clock.Now()
	// A firm whose timezone is wrong needs its alerts more than most.
	loc, err := (core.Firm{Timezone: f.Timezone}).Location()
	if err != nil {
		loc = time.UTC
	}
	day := core.On(now, loc).String()

	var added []alert
	err = db.WithFirm(ctx, w.Pool, f.ID, func(tx pgx.Tx) error {
		// Two checks at once would each find that the other's alert is not there.
		if _, err := tx.Exec(ctx, "select from firms where id = current_firm() for update"); err != nil {
			return err
		}
		connections, err := lookAtConnections(ctx, tx, now, max(staleAfter, 3*time.Duration(f.GmailPollSeconds)*time.Second))
		if err != nil {
			return err
		}
		jobs, err := lookAtJobs(ctx, tx, f.ID)
		if err != nil {
			return err
		}
		for _, a := range append(connections, jobs...) {
			var known bool
			if err := tx.QueryRow(ctx, `
				select exists (select from audit_events
				where event_type = $1 and resource_id = $2 and metadata_redacted ->> 'day' = $3)`,
				a.kind, a.resourceID, day).Scan(&known); err != nil {
				return err
			}
			if known {
				continue
			}
			if err := w.add(ctx, tx, f.ID, a, day); err != nil {
				return err
			}
			added = append(added, a)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, a := range added {
		w.Log.Error("alert", "type", a.kind, "firm_id", f.ID, "resource_id", a.resourceID, "message", a.text)
	}
	return nil
}

// add writes the alert to the audit log and, in the same transaction, queues its webhook call.
func (w *checkWorker) add(ctx context.Context, tx pgx.Tx, firmID string, a alert, day string) error {
	err := audit.Record(ctx, tx, audit.Event{Type: a.kind, ResourceType: a.resourceType, ResourceID: a.resourceID,
		Summary: a.text, Metadata: map[string]any{"day": day}})
	if err != nil || w.WebhookURL == "" {
		return err
	}
	args := WebhookArgs{FirmID: firmID}
	if err := tx.QueryRow(ctx, `select id::text from audit_events
		where event_type = $1 and resource_id = $2 and metadata_redacted ->> 'day' = $3`,
		a.kind, a.resourceID, day).Scan(&args.EventID); err != nil {
		return err
	}
	args.Once = args.EventID
	if a.kind == ProgramJobsFailing { // in the audit log of every firm, but posted once
		args.Once = a.kind + ":" + a.resourceID + ":" + day
	}
	_, err = queue.Insert(ctx, tx, args, nil)
	return err
}

func lookAtConnections(ctx context.Context, tx pgx.Tx, now time.Time, stale time.Duration) ([]alert, error) {
	// updated_at: a mailbox that was just connected again has not been late since its last check.
	rows, err := tx.Query(ctx, `
		select id::text, name, provider, status, seen from (
			select *, greatest(coalesce(last_successful_sync_at, created_at), updated_at) as seen from integrations) i
		where status = 'needs_reconnecting' or provider = 'gmail' and status = 'connected' and seen <= $1
		order by created_at, id`, now.Add(-stale))
	if err != nil {
		return nil, err
	}
	var out []alert
	var id, name, provider, status string
	var seen time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &name, &provider, &status, &seen}, func() error {
		a := alert{resourceType: "integration", resourceID: id}
		if status == "needs_reconnecting" {
			service := map[string]string{"gmail": "Gmail", "clio": "Clio"}[provider]
			a.kind = NeedsReconnecting
			a.text = fmt.Sprintf("The %s connection %q needs reconnecting. Its work has stopped. An administrator must reconnect it on the Connections page.", service, name)
		} else {
			a.kind = MailboxNotChecked
			a.text = fmt.Sprintf("The mailbox %q has not been checked for %s. New email in it is not seen. Look for its check on the Failed jobs page, and ask whoever runs this installation whether the worker is running and can reach Google.", name, span(now.Sub(seen)))
		}
		out = append(out, a)
		return nil
	})
	return out, err
}

var riverJobs = pgx.Identifier{migrations.QueueSchema, "river_job"}.Sanitize()

// lookAtJobs reads the queue. It keeps the database's time, not the Clock's. River's tables have
// no row-level security: the firm_id condition is the separation.
//
// ponytail: reads every waiting job of the firm each time. Add an index on args->>'firm_id' if
// the queue ever holds hundreds of thousands of jobs.
func lookAtJobs(ctx context.Context, tx pgx.Tx, firmID string) ([]alert, error) {
	var out []alert
	rows, err := tx.Query(ctx, `
		select queue, count(*), extract(epoch from now() - min(scheduled_at))::bigint from `+riverJobs+`
		where state = 'available' and scheduled_at <= now() - make_interval(secs => $2) and args ->> 'firm_id' = $1
		group by queue order by queue`, firmID, backlogAfter.Seconds())
	if err != nil {
		return nil, err
	}
	var name string
	var count, seconds int64
	if _, err := pgx.ForEachRow(rows, []any{&name, &count, &seconds}, func() error {
		out = append(out, alert{QueueBacklog, "queue", name, fmt.Sprintf(
			"The queue %q is backing up: jobs waiting too long: %d, the oldest for %s. Ask whoever runs this installation to check the worker's log, or to run more workers. For the queue \"ai\", check that the AI provider answers.",
			name, count, span(time.Duration(seconds)*time.Second))})
		return nil
	}); err != nil {
		return nil, err
	}

	// A job without a firm, such as the scheduler's tick, concerns every firm.
	rows, err = tx.Query(ctx, `
		select kind, args ? 'firm_id', count(*) from `+riverJobs+`
		where coalesce(args ->> 'firm_id', $1) = $1 and (
			state in ('discarded', 'cancelled') and cardinality(errors) > 0 and finalized_at > now() - make_interval(secs => $2)
			or state in ('available', 'running', 'retryable') and cardinality(errors) >= $3)
		group by 1, 2 order by 1, 2`, firmID, gaveUpWithin.Seconds(), failingAttempts)
	if err != nil {
		return nil, err
	}
	var ofFirm bool
	_, err = pgx.ForEachRow(rows, []any{&name, &ofFirm, &count}, func() error {
		a := alert{JobsFailing, "job", name, fmt.Sprintf(
			"Jobs of the kind %q keep failing: %d now. Open the Failed jobs page to see why, correct the cause, then replay them.", name, count)}
		if !ofFirm {
			a.kind = ProgramJobsFailing
			a.text = fmt.Sprintf("The program's own job %q keeps failing, so scheduled work may not start. Ask whoever runs this installation to read the worker's log.", name)
		}
		out = append(out, a)
		return nil
	})
	return out, err
}

func span(d time.Duration) string {
	if d >= 2*time.Hour {
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	return fmt.Sprintf("%d minutes", int(d.Minutes()))
}

// WebhookArgs posts one alert. Once is what makes two of these jobs the same call.
type WebhookArgs struct {
	FirmID  string `json:"firm_id"`
	EventID string `json:"event_id"`
	Once    string `json:"once" river:"unique"`
}

func (WebhookArgs) Kind() string { return "alert_webhook" }

// InsertOpts: ten attempts with River's own waits last about seven hours.
func (WebhookArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

type webhookWorker struct {
	river.WorkerDefaults[WebhookArgs]
	Deps
}

// webhookClient does not follow a redirect: it would turn the POST into a GET that says nothing.
var webhookClient = &http.Client{Timeout: 15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// errWebhook is all that a failed job says. A firm's administrator can read it, and the address of
// the webhook, its host included, belongs to whoever runs the installation.
var errWebhook = errors.New("alerts: the alert could not be posted to the webhook; the worker's log says why")

func (w *webhookWorker) Work(ctx context.Context, job *river.Job[WebhookArgs]) error {
	if w.WebhookURL == "" {
		return nil // taken out of the settings since
	}
	if err := w.post(ctx, job); err != nil {
		w.Log.Error("alerts: the webhook call failed", "firm_id", job.Args.FirmID, "event_id", job.Args.EventID, "error", w.withoutSecrets(err))
		return errWebhook
	}
	return nil
}

// withoutSecrets is the error's text without the webhook's path and query, which can hold a token.
func (w *webhookWorker) withoutSecrets(err error) string {
	// The text of a url.Error repeats the whole address.
	var withAddress *url.Error
	if errors.As(err, &withAddress) {
		err = withAddress.Err
	}
	text := err.Error()
	if u, bad := url.Parse(w.WebhookURL); bad == nil {
		// An answer can repeat them too, and some errors quote the answer.
		for _, secret := range []string{u.RawQuery, u.EscapedPath(), u.Path} {
			if strings.Trim(secret, "/") != "" {
				text = strings.ReplaceAll(text, secret, "[hidden]")
			}
		}
	}
	return text
}

func (w *webhookWorker) post(ctx context.Context, job *river.Job[WebhookArgs]) error {
	var body struct {
		Text   string `json:"text"`
		Type   string `json:"type"`
		FirmID string `json:"firm_id,omitempty"`
		Day    string `json:"day"`
	}
	err := db.WithFirm(ctx, w.Pool, job.Args.FirmID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "select summary, event_type, metadata_redacted ->> 'day' from audit_events where id = $1",
			job.Args.EventID).Scan(&body.Text, &body.Type, &body.Day)
	})
	if err != nil {
		return fmt.Errorf("alerts: %w", err)
	}
	if body.Type != ProgramJobsFailing {
		body.FirmID = job.Args.FirmID
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("alerts: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, w.WebhookURL, bytes.NewReader(encoded))
	if err != nil {
		return errors.New("alerts: the webhook address cannot be used")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := webhookClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("alerts: the webhook answered with HTTP status %d", response.StatusCode)
	}
	return nil
}
