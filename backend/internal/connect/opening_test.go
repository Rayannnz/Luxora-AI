package connect_test

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/secrets"
	"luxora/backend/internal/testkit"
)

var opening = time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)

// Each stand-in address replaces its own service for every firm, and nothing else: a trial keeps
// the real mailboxes and has a stand-in Clio.
func TestStandInsReplaceOnlyWhatIsNamed(t *testing.T) {
	mailServer := httptest.NewServer(gmailfake.New("stand-in@example.com", core.FixedClock{T: opening}))
	clioServer := httptest.NewServer(cliofake.New(core.FixedClock{T: opening}))
	t.Cleanup(func() { mailServer.Close(); clioServer.Close() })
	for _, c := range []struct{ name, gmail, clio string }{
		{"neither", "", ""},
		{"a trial: Clio only", "", clioServer.URL},
		{"Gmail only", mailServer.URL, ""},
		{"the demo: both", mailServer.URL, clioServer.URL},
	} {
		t.Run(c.name, func(t *testing.T) {
			conns, err := connect.StandIns(t.Context(), connect.NotConnected(), c.gmail, c.clio, core.FixedClock{T: opening})
			if err != nil {
				t.Fatal(err)
			}
			for _, firm := range []string{"firm-a", "firm-b"} {
				mailbox, err := conns.Gmail(t.Context(), firm, "any")
				if c.gmail == "" {
					if !errors.Is(err, connect.ErrNotConnected) || mailbox != nil {
						t.Errorf("Gmail: %v, %v", mailbox, err)
					}
				} else if profile, err := mailbox.Profile(t.Context()); err != nil || profile.Address != "stand-in@example.com" {
					t.Errorf("Gmail: %q, %v", profile.Address, err)
				}
				office, err := conns.Clio(t.Context(), firm)
				if c.clio == "" {
					if !errors.Is(err, connect.ErrNotConnected) || office != nil {
						t.Errorf("Clio: %v, %v", office, err)
					}
				} else if account, err := office.Account(t.Context()); err != nil || !strings.HasPrefix(account, "Example Law Firm") {
					t.Errorf("Clio: %q, %v", account, err)
				}
			}
		})
	}
	if _, err := connect.StandIns(t.Context(), connect.Connectors{}, "", "not an address", core.SystemClock{}); err == nil {
		t.Error("an address that is none was accepted for Clio")
	}
}

// The check on former staff must not turn "not connected" into a mailbox that fails later.
func TestFormerStaffPassesOnWhatIsNotConnected(t *testing.T) {
	w := testkit.New(t, opening)
	conns := connect.FormerStaff(w.DB.App, w.Connectors)
	if mailbox, err := conns.Gmail(t.Context(), w.FirmID, "another mailbox"); !errors.Is(err, connect.ErrNotConnected) || mailbox != nil {
		t.Errorf("got %v, %v", mailbox, err)
	}
	mailbox, err := conns.Gmail(t.Context(), w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	if thread, err := mailbox.Thread(t.Context(), "missing"); err == nil || len(thread.Messages) != 0 {
		t.Errorf("a missing conversation: %+v, %v", thread, err)
	}
}

// The firm's provider is opened with the key it saved, and with its settings as they are now.
func TestTheFirmsOwnProvider(t *testing.T) {
	w := testkit.New(t, opening)
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := w.DB.Owner.Exec(t.Context(), statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	save := func(firmID, key string) {
		t.Helper()
		sealed, err := connect.SealAIKey(w.Box, firmID, core.NewSecret(key))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(sealed), key) {
			t.Error("the key is saved in the clear")
		}
		exec("update firms set ai_key_encrypted = $2 where id = $1", firmID, sealed)
	}
	ask := func() (authorization, model string) {
		t.Helper()
		client, _, err := w.Connectors.AI(t.Context(), w.FirmID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.Complete(t.Context(), ai.Request{System: "s", User: "u", SchemaName: "x", Schema: json.RawMessage(`{}`), MaxOutputTokens: 5}); err != nil {
			t.Fatal(err)
		}
		all := w.AI.Requests()
		return all[len(all)-1].Authorization, all[len(all)-1].Model
	}

	if authorization, model := ask(); authorization != "" || model != "stand-in" {
		t.Errorf("without a key: %q, model %q", authorization, model)
	}
	save(w.FirmID, "sk-invented-1")
	exec("update firms set ai_model = 'another-model' where id = $1", w.FirmID)
	if authorization, model := ask(); authorization != "Bearer sk-invented-1" || model != "another-model" {
		t.Errorf("with a key: %q, model %q", authorization, model)
	}

	unreadable := func(what string, open func() error) {
		t.Helper()
		if err := open(); err == nil || errors.Is(err, ai.ErrNotConfigured) || strings.Contains(err.Error(), "sk-invented") {
			t.Errorf("%s: %v", what, err)
		}
	}
	// The key of another firm, copied to this firm's row.
	other := w.DB.Firm(t, "Other Law")
	save(other, "sk-invented-2")
	exec("update firms a set ai_key_encrypted = b.ai_key_encrypted from firms b where a.id = $1 and b.id = $2", w.FirmID, other)
	unreadable("another firm's key", func() error { _, _, err := w.Connectors.AI(t.Context(), w.FirmID); return err })
	// The installation's own key was replaced.
	save(w.FirmID, "sk-invented-1")
	box, err := secrets.New([]byte("fedcba9876543210fedcba9876543210"))
	if err != nil {
		t.Fatal(err)
	}
	changed := connect.AIFromSettings(w.DB.App, box, ai.Options{AllowPrivateAddresses: true})
	unreadable("another secret key", func() error { _, _, err := changed(t.Context(), w.FirmID); return err })
	if _, _, err := w.Connectors.AI(t.Context(), "00000000-0000-4000-8000-000000000000"); err == nil {
		t.Error("a firm that does not exist has a provider")
	}
	// The address the firm saved is on this machine, which a shared installation refuses.
	shared := connect.AIFromSettings(w.DB.App, w.Box, ai.Options{})
	if _, _, err := shared(t.Context(), w.FirmID); !errors.Is(err, ai.ErrNotConfigured) {
		t.Errorf("a private address on a shared installation: %v", err)
	}
}
