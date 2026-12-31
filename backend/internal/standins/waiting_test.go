package standins_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/standins"
)

// The demo's mailbox holds two emails that nobody has read or answered, so that the dashboard
// has something to list. "POST /demo/read-enquiry" is a person opening one of them in Gmail:
// that is how the demo, and the browser tests, show an email leaving the dashboard.
//
// Two and no more, at any hour. On 31 December 2026 five browser tests of the dashboard failed
// in a run that began after midnight in New York: the replies of the day before, of 11:00, were
// unread too, and before 11:00 they are less than 24 hours old.
func TestTheDemoHasTwoWaitingEmailsAndOneCanBeRead(t *testing.T) {
	for _, hour := range []int{5, 15, 20} { // just after midnight, 10:00 and 15:00 in New York
		t.Run(strconv.Itoa(hour)+" UTC", func(t *testing.T) { theTwoWaitingEmails(t, hour) })
	}
}

func theTwoWaitingEmails(t *testing.T, hour int) {
	ctx := context.Background()
	clock := cliofake.NewClock(time.Date(2026, 12, 23, hour, 10, 0, 0, time.UTC))
	servers := standins.New(clock, newYork(t))
	server := httptest.NewServer(servers.Handler())
	t.Cleanup(server.Close)
	conns, err := connect.StandIns(ctx, connect.Connectors{}, server.URL, server.URL, clock)
	if err != nil {
		t.Fatal(err)
	}
	mailbox, err := conns.Gmail(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	// What the dashboard's check asks Gmail.
	unread := func() []string {
		t.Helper()
		var subjects []string
		ids, err := mailbox.SearchThreads(ctx, "is:unread in:inbox after:"+strconv.FormatInt(clock.Now().Add(-24*time.Hour).Unix(), 10), 200)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			thread, err := mailbox.Thread(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			subjects = append(subjects, thread.Messages[0].Subject)
		}
		slices.Sort(subjects)
		return subjects
	}
	const vip, enquiry = "Question about our closing date", "New enquiry: purchase of 14 Alder Lane"
	before := unread()
	if !slices.Equal(before, []string{enquiry, vip}) {
		t.Fatalf("the demo's unread email: %q", before)
	}

	for range 2 { // reading it twice is reading it
		response, err := http.Post(server.URL+"/demo/read-enquiry", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "was read") {
			t.Fatalf("%d %s", response.StatusCode, body)
		}
	}
	after := unread()
	if slices.Contains(after, enquiry) || !slices.Contains(after, vip) || len(after) != len(before)-1 {
		t.Errorf("after the enquiry was read, unread is %q, before %q", after, before)
	}
	// Reading answers nothing, and the stand-in knows no conversation that was never there.
	if len(servers.Mailbox.Sent()) != 0 || servers.Mailbox.PersonOpens("no such conversation") {
		t.Error("reading an email sent one, or a conversation that does not exist was opened")
	}
}
