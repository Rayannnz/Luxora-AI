package auth_test

import (
	"errors"
	"testing"

	"luxora/backend/internal/connect"
)

// A connection that needs reconnecting is not used, although its old tokens are still saved: work
// that needs it is reported as not connected until an administrator connects it again.
func TestAConnectionThatNeedsReconnectingIsNotUsed(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	for _, id := range []string{w.MailboxID, w.ClioID} {
		if err := w.connect(t, who, id); err != nil {
			t.Fatal(err)
		}
	}
	w.exec(t, "update integrations set status = 'needs_reconnecting', updated_at = now()")
	conns := w.Service.Connectors()
	if client, err := conns.Gmail(ctx, w.FirmID, w.MailboxID); !errors.Is(err, connect.ErrNotConnected) || client != nil {
		t.Errorf("Gmail: %v, %v", client, err)
	}
	if client, err := conns.Clio(ctx, w.FirmID); !errors.Is(err, connect.ErrNotConnected) || client != nil {
		t.Errorf("Clio: %v, %v", client, err)
	}
}
