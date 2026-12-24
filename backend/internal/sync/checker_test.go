package sync

import (
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
)

// The firm with the bad settings is read first here. The one after it still gets its checks.
func TestABadFirmDoesNotStopTheFirmsAfterIt(t *testing.T) {
	w := newWorld(t, monday)
	w.exec(t, `insert into firms (name, timezone) values ('Broken Example', 'Nowhere/Land')`)
	w.exec(t, "update firms set name = name where id = $1", w.FirmID) // moves its row to the end
	if first := w.value(t, "select timezone from system_firms() limit 1"); first != "Nowhere/Land" {
		t.Fatalf("the firm in %q is read first, not the bad one", first)
	}
	if err := w.tick(w.insertOnly(t)); err == nil {
		t.Error("the tick hid the bad timezone")
	}
	if len(w.runs) != 1 || w.queued(t, "gmail_check") != "1" {
		t.Errorf("the good firm: monitor asked %d times, %s mailbox checks", len(w.runs), w.queued(t, "gmail_check"))
	}
}

// Creating one label from the Connections page says nothing about the other one, which the next check
// still looks for.
func TestOneFreshLabelLeavesTheOtherToBeChecked(t *testing.T) {
	w := newWorld(t, monday)
	id := w.Mailbox.AddLabel(string(core.LabelTaskDraft))
	w.exec(t, `insert into gmail_labels (firm_id, integration_id, label_name, label_id, found, checked_at) values ($1, $2, 'Email Replies', 'L1', true, $3)`,
		w.FirmID, w.MailboxID, w.Clock.Now().Add(-time.Minute))
	w.checkMail(t, w.start(t))
	w.want(t, "the other label", "true "+id, "select found || ' ' || label_id from gmail_labels where label_name = 'Task Draft (Clio)'")
}

// While Gmail is down the check of a mailbox waits for its next attempt. The ticks of the minutes in
// between add no more checks of the same mailbox.
func TestAnOutageDoesNotPileUpChecks(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.Mailbox.FailNext(1000, gmailfake.Failure{Status: 500})
	for range 3 {
		w.mustTick(t, ctx)
		w.WaitForJobs(t)
		w.Clock.Advance(time.Minute)
	}
	if n := w.queued(t, "gmail_check"); n != "1" {
		t.Errorf("%s checks of one mailbox", n)
	}
}
