package auth_test

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/api"
	"luxora/backend/internal/config"
	"luxora/backend/internal/testkit"
)

// The moment of a removal decides which mail from the address is the firm's. It is the server's
// clock that says when, and it is forgotten when the person is added again.
func TestTheTimeOfARemovalIsKept(t *testing.T) {
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	w := testkit.New(t, now)
	if _, err := w.DB.Owner.Exec(ctx, "update users set joined_at = now()"); err != nil {
		t.Fatal(err)
	}
	handler := (&api.Server{Config: config.Config{DevLogin: testkit.AdminEmail}, Pool: w.DB.App, Clock: w.Clock,
		Connectors: w.Connectors, Box: w.Box, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Handler()
	send := func(method, path, body string) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "localhost:8080"
		r.Header.Set("Content-Type", "application/json")
		answer := httptest.NewRecorder()
		handler.ServeHTTP(answer, r)
		if answer.Code != 204 {
			t.Fatalf("%s %s: %d %s", method, path, answer.Code, answer.Body)
		}
	}
	removedAt := func() (at *time.Time) {
		t.Helper()
		if err := w.DB.Owner.QueryRow(ctx, "select removed_at from users where id = $1", w.StaffID).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	if at := removedAt(); at != nil {
		t.Errorf("before: %v", at)
	}
	send("DELETE", "/v1/users/"+w.StaffID, "")
	if at := removedAt(); at == nil || !at.Equal(w.Clock.Now()) {
		t.Errorf("removed at %v, want %v", at, w.Clock.Now())
	}
	send("POST", "/v1/users", `{"name":"Sam Lee","email":"`+strings.ToUpper(testkit.StaffEmail)+`","role":"staff"}`)
	if at := removedAt(); at != nil {
		t.Errorf("after being added again: %v", at)
	}
}
