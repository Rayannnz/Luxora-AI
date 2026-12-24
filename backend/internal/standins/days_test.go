package standins_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/standins"
)

// due lists the ids of the tasks that Clio gives as due on a day.
func due(t *testing.T, handler http.Handler, clock *cliofake.Clock, today string) (ids []string) {
	t.Helper()
	server := httptest.NewServer(handler)
	defer server.Close()
	client, err := clio.New(server.Client(), server.URL, clock)
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := client.TasksDueBy(context.Background(), core.MustDate(today))
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		ids = append(ids, task.ProviderID)
	}
	return ids
}

func newYork(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// The demo's day begins at the firm's midnight. A new day before that would come in the middle of
// the evening, with today's reminders drafted a second time.
func TestTheDemosDayBeginsAtTheFirmsMidnight(t *testing.T) {
	clock := cliofake.NewClock(time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))
	servers := standins.New(clock, newYork(t))
	first := due(t, servers.Handler(), clock, "2026-12-23")
	if len(first) != 7 {
		t.Fatalf("%d tasks are due on the first day", len(first))
	}
	clock.Advance(13*time.Hour + 59*time.Minute) // 11:59 PM in New York, long past midnight in UTC
	if got := due(t, servers.Handler(), clock, "2026-12-23"); strings.Join(got, " ") != strings.Join(first, " ") {
		t.Errorf("a minute before midnight the tasks were %v, want the same as before, %v", got, first)
	}
	clock.Advance(time.Minute)
	second := due(t, servers.Handler(), clock, "2026-12-24")
	if len(second) != 7 {
		t.Errorf("%d tasks are due on the second day, want its own 7", len(second))
	}
	for _, id := range second {
		if strings.Contains(strings.Join(first, " "), id) {
			t.Errorf("task %s of the first day is due again on the second", id)
		}
	}
	// After a restart the day is there with the same ids: the database knows them.
	if got := due(t, standins.New(clock, newYork(t)).Handler(), clock, "2026-12-24"); strings.Join(got, " ") != strings.Join(second, " ") {
		t.Errorf("after a restart the tasks are %v, want %v", got, second)
	}
}

// A trial has one task. It stays due from day to day, is the same one after a restart, and there is
// no stand-in mailbox that could be taken for the real one.
func TestTheTrialsOneTask(t *testing.T) {
	clock := cliofake.NewClock(time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)) // still December 23 in New York
	trial := standins.Trial(clock, newYork(t), "dana@reyes-law.example")
	first := due(t, trial, clock, "2026-12-23")
	if len(first) != 1 {
		t.Fatalf("%v are due on the day the trial starts, want one task", first)
	}
	clock.Advance(72 * time.Hour)
	if got := due(t, trial, clock, "2026-12-26"); len(got) != 1 || got[0] != first[0] {
		t.Errorf("three days later %v are due, want %v", got, first)
	}
	if got := due(t, standins.Trial(clock, newYork(t), "dana@reyes-law.example"), clock, "2026-12-26"); len(got) != 1 || got[0] != first[0] {
		t.Errorf("after a restart %v are due, want %v", got, first)
	}
	for path, want := range map[string]int{"/healthz": 200, "/gmail/v1/users/me/profile": 404, "/demo/reply": 404} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer stand-in")
		answer := httptest.NewRecorder()
		trial.ServeHTTP(answer, request)
		if answer.Code != want {
			t.Errorf("GET %s: %d, want %d", path, answer.Code, want)
		}
	}
}
