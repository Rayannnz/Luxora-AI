package evaluation

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"luxora/backend/internal/testkit"
)

// The program stops while the model works on a case. The case is asked again after the start: it
// is not counted as failed, uses up no attempt, and its slot is free.
func TestStoppingInTheMiddleOfACase(t *testing.T) {
	w := testkit.New(t, time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC))
	ctx, stop := context.WithCancel(context.Background())
	model := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the server notices that the caller is gone only after this
		stop()
		<-r.Context().Done()
	}))
	t.Cleanup(model.Close)
	var id string
	if err := w.DB.Owner.QueryRow(context.Background(), `with changed as (update firms set ai_endpoint = $1 returning *)
		insert into ai_evaluations (firm_id, provider, endpoint, model, total, started_at)
		select id, ai_provider, ai_endpoint, ai_model, 12, now() from changed returning id::text`, model.URL+"/v1").Scan(&id); err != nil {
		t.Fatal(err)
	}
	job := &river.Job[Args]{Args: Args{FirmID: w.FirmID, EvaluationID: id}}
	err := (&worker{Deps: Deps{Pool: w.DB.App, Connectors: w.Connectors, Clock: w.Clock, Log: slog.New(slog.DiscardHandler)}}).Work(ctx, job)
	var snoozed *river.JobSnoozeError
	if !errors.As(err, &snoozed) || snoozed.Duration != 0 {
		t.Errorf("got %v, want the job back in the queue at once", err)
	}
	var got string
	if err := w.DB.Owner.QueryRow(context.Background(), `select concat_ws(' ', status, answered, (select count(*) from ai_leases)) from ai_evaluations`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "running 0 0" {
		t.Errorf("status, answers and slots in use: %s, want running 0 0", got)
	}
}
