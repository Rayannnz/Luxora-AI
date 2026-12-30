package testkit

import (
	"context"
	"net/http/httptest"
	"testing"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
)

// AddMailbox connects one more Gmail mailbox to the firm, with a stand-in of its own. It is not
// the default mailbox. fields are the Clio matter fields it handles: a matter with Yes in one of
// them is followed up from this mailbox. It returns the stand-in and our id of the mailbox.
func (w *World) AddMailbox(t testing.TB, name, address string, fields ...string) (*gmailfake.Server, string) {
	t.Helper()
	ctx := context.Background()
	fake := gmailfake.New(address, w.Clock)
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := gmail.New(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "stand-in"}), option.WithEndpoint(server.URL))
	if err != nil {
		t.Fatalf("testkit: %v", err)
	}
	var id string
	if err := w.DB.Owner.QueryRow(ctx, `
		insert into integrations (firm_id, provider, name, account_reference, status, handles_fields)
		values ($1, 'gmail', $2, $3, 'connected', $4) returning id::text`,
		w.FirmID, name, address, append([]string{}, fields...)).Scan(&id); err != nil {
		t.Fatalf("testkit: %v", err)
	}
	w.mailboxes.Store(id, client)
	return fake, id
}
