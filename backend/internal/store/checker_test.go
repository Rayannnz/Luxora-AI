package store_test

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/store"
)

// A mailbox that was disconnected keeps its address, because the firm's own older messages are
// recognised by it (DECISIONS 4.1). So does one that needs reconnecting.
func TestTheAddressOfADisconnectedMailboxIsStillTheFirms(t *testing.T) {
	o := newOffice(t)
	for status, address := range map[string]string{"not_connected": "old@firm.example", "needs_reconnecting": "closings@firm.example"} {
		o.exec("insert into integrations (firm_id, provider, name, account_reference, status) values ($1, 'gmail', $2, $2, $3)", o.firm, address, status)
	}
	o.in(func(ctx context.Context, tx pgx.Tx) error {
		addresses, err := store.FirmAddresses(ctx, tx)
		if want := []string{"closings@firm.example", "old@firm.example"}; !slices.Equal(addresses, want) {
			t.Errorf("got %q, want %q", addresses, want)
		}
		return err
	})
}
