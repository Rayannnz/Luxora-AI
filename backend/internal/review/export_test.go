package review

import (
	"context"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// Work runs one attempt of the job without the queue, so that a test sees what it returns.
func Work(ctx context.Context, deps Deps, args Args) error {
	return (&worker{Deps: deps}).Work(ctx, &river.Job[Args]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: maxAttempts}, Args: args})
}
