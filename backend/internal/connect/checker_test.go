package connect

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/gmail/gmailfake"
)

// DECISIONS 4.3: a former employee's mail counts only when Gmail received it before they left. A
// message for which Gmail gives no time reads as one of 1970, and is not known to be from before.
func TestMailWithoutATimeFromARemovedUserIsNotVerified(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firmID := d.Firm(t, "Example Law")
	removal := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	robin := core.Address{Email: "robin@home.example"}
	id := d.User(t, firmID, robin.Email, "staff")
	if _, err := d.Owner.Exec(ctx, "update users set role = 'none', removed_at = $2 where id = $1", id, removal); err != nil {
		t.Fatal(err)
	}
	mailbox := gmailfake.New("closings@firm.example", cliofake.NewClock(removal))
	server := httptest.NewServer(mailbox)
	t.Cleanup(server.Close)
	standIns, err := StandIns(ctx, Connectors{}, server.URL, "", core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	client, err := FormerStaff(d.App, standIns).Gmail(ctx, firmID, "")
	if err != nil {
		t.Fatal(err)
	}
	message := gmailfake.Message{From: robin, Text: "Any news?", SentAt: time.Unix(0, 0),
		Headers: map[string]string{"Authentication-Results": "mx.google.com; dmarc=pass header.from=" + robin.Domain()}}
	thread, err := client.Thread(ctx, mailbox.AddThread(message))
	if err != nil {
		t.Fatal(err)
	}
	if m := thread.Messages[0]; m.SentAt.Unix() != 0 || m.SenderAuthenticated {
		t.Errorf("a message of %s is verified: %t", m.SentAt, m.SenderAuthenticated)
	}
}
