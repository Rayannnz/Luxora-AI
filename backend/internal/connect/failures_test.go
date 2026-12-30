package connect

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/gmail/gmailfake"
)

// Who has left the firm is asked for every conversation and draft. When that cannot be answered,
// the messages are not handed out: a former user's mail would count as the firm's own.
func TestMessagesAreHeldWhileFormerStaffIsNotKnown(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Example Law")
	mailbox := gmailfake.New("closings@firm.example", cliofake.NewClock(time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)))
	server := httptest.NewServer(mailbox)
	t.Cleanup(server.Close)
	standIns, err := StandIns(ctx, Connectors{}, server.URL, "", core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	client, err := FormerStaff(d.App, standIns).Gmail(ctx, firm, "")
	if err != nil {
		t.Fatal(err)
	}
	dana := core.Address{Email: "dana@title.example"}
	thread := mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Payoff", Text: "Any news?"})
	draft, err := client.CreateDraft(ctx, []core.Address{dana}, nil, "Closing", "Hello.")
	if err != nil {
		t.Fatal(err)
	}
	read := func() (messages int, threadErr, draftErr error) {
		got, threadErr := client.Thread(ctx, thread)
		message, draftErr := client.Draft(ctx, draft.ID)
		if message.ID != "" {
			messages++
		}
		return messages + len(got.Messages), threadErr, draftErr
	}

	if _, err := d.Owner.Exec(ctx, "alter table users rename column removed_at to out_of_reach"); err != nil {
		t.Fatal(err)
	}
	n, err1, err2 := read()
	for _, err := range []error{err1, err2} {
		var refused *pgconn.PgError
		if !errors.As(err, &refused) {
			t.Errorf("got %v, want the database's error", err)
		}
	}
	if n != 0 {
		t.Errorf("%d messages came with the errors", n)
	}
	if _, err := d.Owner.Exec(ctx, "alter table users rename column out_of_reach to removed_at"); err != nil {
		t.Fatal(err)
	}
	if n, err1, err2 := read(); n != 2 || err1 != nil || err2 != nil {
		t.Errorf("afterwards: %d messages, %v, %v", n, err1, err2)
	}
	if message, err := client.Draft(ctx, "no-such-draft"); err == nil || message.ID != "" {
		t.Errorf("a draft that is not there: %+v, %v", message, err)
	}
}
