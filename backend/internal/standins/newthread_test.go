package standins_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/standins"
)

// The demo's button plays the person who sends the draft of a new conversation in Gmail. It sends
// that draft once, and says so when there is none.
func TestTheDemoSendsTheDraftOfANewConversation(t *testing.T) {
	ctx := context.Background()
	clock := cliofake.NewClock(time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))
	servers := standins.New(clock, newYork(t))
	server := httptest.NewServer(servers.Handler())
	t.Cleanup(server.Close)
	press := func() (int, string) {
		t.Helper()
		response, err := http.Post(server.URL+"/demo/send-new-conversation", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	if code, body := press(); code != http.StatusNotFound || !strings.Contains(body, "No draft") {
		t.Errorf("without a draft: %d %s", code, body)
	}
	conns, err := connect.StandIns(ctx, connect.Connectors{}, server.URL, server.URL, clock)
	if err != nil {
		t.Fatal(err)
	}
	mailbox, err := conns.Gmail(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := mailbox.CreateDraft(ctx, []core.Address{{Email: "dana@title.example"}}, nil, "Closing", "Hello.")
	if err != nil {
		t.Fatal(err)
	}
	if code, body := press(); code != http.StatusOK || !strings.Contains(body, "was sent") {
		t.Errorf("with a draft: %d %s", code, body)
	}
	thread, err := mailbox.Thread(ctx, draft.ThreadID)
	if err != nil || len(thread.Messages) != 1 || thread.Messages[0].IsDraft || !slices.Contains(thread.Messages[0].LabelIDs, "SENT") || len(servers.Mailbox.Drafts()) != 0 {
		t.Errorf("the conversation is %+v, %v, with %d drafts left; want one sent email", thread, err, len(servers.Mailbox.Drafts()))
	}
	if code, _ := press(); code != http.StatusNotFound {
		t.Errorf("pressed again: %d", code)
	}
}
