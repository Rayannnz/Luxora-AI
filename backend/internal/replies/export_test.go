package replies

import (
	"context"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// Work runs one attempt of the job without the queue, so that a test sees what it returns and
// can choose what the attempt meets.
func Work(ctx context.Context, deps Deps, args Args, attempt int) error {
	return (&worker{Deps: deps}).Work(ctx, &river.Job[Args]{JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: 5}, Args: args})
}
