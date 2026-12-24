package gmail_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
)

// answering is a client whose Gmail is this handler.
func answering(t *testing.T, handler http.HandlerFunc) *gmail.Adapter {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return dial(t, server.URL, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test"}))
}

func answerJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// Every request can fail in every way. The caller must learn which way it was, because it
// reconnects, waits or gives up by it, and a refused request must have changed nothing.
func TestEveryRequestReportsHowItFailed(t *testing.T) {
	client, mailbox := connect(t)
	ctx := t.Context()
	thread := mailbox.AddThread()
	id := mailbox.AddMessage(thread, gmailfake.Message{From: dana, Subject: "Payoff", SentAt: now})
	label := mailbox.AddLabel(string(core.LabelTaskDraft))
	parent := must[core.Thread](t)(client.Thread(ctx, thread)).Messages[0]
	to := []core.Address{dana}
	draft := must[gmail.Draft](t)(client.CreateReplyDraft(ctx, parent, to, nil, "First text."))
	position := mailbox.Position()
	drafts, labels, onMessage := mailbox.Drafts(), mailbox.Labels(), mailbox.MessageLabels(id)

	for _, op := range []struct {
		method  string // Google's name for the call
		do      func() error
		missing error // what a 404 means for this call; nil when it is no error
	}{
		{"getProfile", func() error { _, err := client.Profile(ctx); return err }, gmail.ErrNotFound},
		{"history.list", func() error { _, err := client.Changes(ctx, position); return err }, gmail.ErrHistoryExpired},
		{"messages.list", func() error { _, err := client.Recent(ctx, now); return err }, gmail.ErrNotFound},
		{"threads.get", func() error { _, err := client.Thread(ctx, thread); return err }, gmail.ErrNotFound},
		{"threads.list", func() error { _, err := client.SearchThreads(ctx, "payoff", 5); return err }, gmail.ErrNotFound},
		{"drafts.create", func() error { _, err := client.CreateReplyDraft(ctx, parent, to, nil, "x"); return err }, gmail.ErrNotFound},
		{"drafts.update", func() error { _, err := client.UpdateDraft(ctx, draft.ID, parent, to, nil, "x"); return err }, gmail.ErrNotFound},
		{"drafts.delete", func() error { return client.DeleteDraft(ctx, draft.ID) }, nil},
		{"labels.list", func() error { _, _, err := client.FindLabel(ctx, core.LabelTaskDraft); return err }, gmail.ErrNotFound},
		{"labels.create", func() error { _, err := client.CreateLabel(ctx, core.LabelEmailReplies); return err }, gmail.ErrNotFound},
		{"messages.modify", func() error { return client.AddLabel(ctx, id, label) }, gmail.ErrNotFound},
	} {
		t.Run(op.method, func(t *testing.T) {
			fail := func(status int, reason string, wait time.Duration) error {
				mailbox.FailNext(1, gmailfake.Failure{Method: op.method, Status: status, Reason: reason, RetryAfter: wait})
				return op.do()
			}
			if err := fail(401, "authError", 0); !errors.Is(err, gmail.ErrNeedsReconnect) {
				t.Errorf("401: %v", err)
			}
			if err := fail(404, "notFound", 0); !errors.Is(err, op.missing) {
				t.Errorf("404: %v, want %v", err, op.missing)
			}
			var limit *gmail.RateLimitError
			if err := fail(429, "", 7*time.Second); !errors.As(err, &limit) || limit.RetryAfter != 7*time.Second {
				t.Errorf("429: %v", err)
			}
			for _, status := range []int{400, 403, 500, 503} {
				err := fail(status, "other", 0)
				if err == nil || errors.As(err, &limit) || errors.Is(err, gmail.ErrNeedsReconnect) || errors.Is(err, gmail.ErrNotFound) || errors.Is(err, gmail.ErrHistoryExpired) {
					t.Errorf("%d: %v", status, err)
				} else if !strings.Contains(err.Error(), fmt.Sprint(status)) || strings.Contains(err.Error(), "requested by the test") {
					t.Errorf("%d: %q does not say the status, or repeats Google's words", status, err)
				}
			}
		})
	}
	equal(t, "drafts", mailbox.Drafts(), drafts)
	equal(t, "labels", mailbox.Labels(), labels)
	equal(t, "labels of the message", mailbox.MessageLabels(id), onMessage)
}

func TestHowLongToWait(t *testing.T) {
	const asked = "Mon, 14 Dec 2026 15:00:00 GMT"
	for _, c := range []struct {
		name, value, date string
		want              time.Duration
	}{
		{"seconds", "90", "", 90 * time.Second},
		{"a date", "Mon, 14 Dec 2026 15:02:30 GMT", asked, 150 * time.Second},
		{"a date that has passed", "Mon, 14 Dec 2026 14:59:00 GMT", asked, time.Minute},
		{"the same moment", asked, asked, time.Minute},
		{"no seconds", "0", "", time.Minute},
		{"less than none", "-5", "", time.Minute},
		{"words", "soon", asked, time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			client := answering(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", c.value)
				if c.date != "" {
					w.Header().Set("Date", c.date)
				}
				answerJSON(w, 429, `{"error":{"code":429,"message":"slow down"}}`)
			})
			_, err := client.Profile(t.Context())
			var limit *gmail.RateLimitError
			if !errors.As(err, &limit) || limit.RetryAfter != c.want {
				t.Errorf("got %v, want to wait %s", err, c.want)
			}
		})
	}
}

// A check that fails half way reports no messages at all. The caller would otherwise save the
// new position and never see the rest.
func TestACheckThatFailsHalfWayGivesNothing(t *testing.T) {
	mailbox := gmailfake.New(office.Email, core.FixedClock{T: now})
	client := answering(t, func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("pageToken") == "2" {
			answerJSON(w, 503, `{"error":{"code":503}}`)
			return
		}
		mailbox.ServeHTTP(w, r)
	})
	mailbox.SetPageSize(1)
	saved := mailbox.Position()
	for range 4 {
		mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Payoff", SentAt: now})
	}
	set, err := client.Changes(t.Context(), saved)
	if err == nil || len(set.Added) != 0 || set.Position != "" {
		t.Errorf("changes: %+v, %v", set, err)
	}
	set, err = client.Recent(t.Context(), now.Add(-time.Hour))
	if err == nil || len(set.Added) != 0 || set.Position != "" {
		t.Errorf("recent: %+v, %v", set, err)
	}
	if found, err := client.SearchThreads(t.Context(), "payoff", 10); err == nil || len(found) != 0 {
		t.Errorf("search: %v, %v", found, err)
	}
	// Enough was found before the page that fails.
	if found, err := client.SearchThreads(t.Context(), "payoff", 2); err != nil || len(found) != 2 {
		t.Errorf("search for two: %v, %v", found, err)
	}
}

// Mail that arrives while the mailbox is read again must not fall between the list and the
// position.
func TestMailThatArrivesDuringAResynchronisation(t *testing.T) {
	mailbox := gmailfake.New(office.Email, core.FixedClock{T: now})
	thread := mailbox.AddThread(gmailfake.Message{From: dana, SentAt: now})
	var arrived string
	client := answering(t, func(w http.ResponseWriter, r *http.Request) {
		mailbox.ServeHTTP(w, r)
		if strings.HasSuffix(r.URL.Path, "/messages") && arrived == "" {
			arrived = mailbox.AddMessage(thread, gmailfake.Message{From: dana, SentAt: now})
		}
	})
	recent := must[gmail.ChangeSet](t)(client.Recent(t.Context(), now.Add(-time.Hour)))
	equal(t, "in the list", len(recent.Added), 1)
	equal(t, "at the next check", ids(must[gmail.ChangeSet](t)(client.Changes(t.Context(), recent.Position))), []string{arrived})
}

func TestTheSavedPositionNeverMovesBack(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"further on", `{"historyId":"1200"}`, "1200"},
		{"an older one", `{"historyId":"900"}`, "1000"},
		{"none", `{}`, "1000"},
	} {
		client := answering(t, func(w http.ResponseWriter, _ *http.Request) { answerJSON(w, 200, c.body) })
		if set := must[gmail.ChangeSet](t)(client.Changes(t.Context(), "1000")); set.Position != c.want {
			t.Errorf("%s: position %s, want %s", c.name, set.Position, c.want)
		}
	}
}

func TestSearchWithinItsLimit(t *testing.T) {
	client, mailbox := connect(t)
	for i := range 5 {
		mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Payoff", SentAt: now.Add(-time.Duration(i) * time.Hour)})
	}
	mailbox.SetPageSize(2)
	for limit, want := range map[int]int{-1: 0, 0: 0, 1: 1, 2: 2, 3: 3, 5: 5, 600: 5} {
		if found := must[[]string](t)(client.SearchThreads(t.Context(), "payoff", limit)); len(found) != want {
			t.Errorf("at most %d: %d conversations, want %d", limit, len(found), want)
		}
	}
}

// One message that cannot be read fails the whole conversation. With the message left out,
// someone who has answered would look as if they had not.
func TestAThreadIsNeverReadInPart(t *testing.T) {
	client := answering(t, func(w http.ResponseWriter, _ *http.Request) {
		answerJSON(w, 200, `{"id":"t1","messages":[
			{"id":"m1","threadId":"t1","internalDate":"1000","payload":{"mimeType":"text/plain","body":{"data":"SGVsbG8"}}},
			{"id":"m2","threadId":"t1","internalDate":"2000","payload":{"mimeType":"multipart/mixed","parts":[{"mimeType":"text/plain","body":{"data":"PRIVATE!"}}]}}]}`)
	})
	thread, err := client.Thread(t.Context(), "t1")
	if err == nil || len(thread.Messages) != 0 {
		t.Fatalf("%d messages, %v", len(thread.Messages), err)
	}
	if !strings.Contains(err.Error(), "m2") || strings.Contains(err.Error(), "PRIVATE") {
		t.Errorf("the error does not name the message, or quotes it: %v", err)
	}
}

// A person's own unfinished draft is part of the conversation and is marked as a draft.
func TestADraftInAThread(t *testing.T) {
	client, mailbox := connect(t)
	thread := mailbox.AddThread(
		gmailfake.Message{From: dana, Subject: "Payoff", Text: "Any news?", SentAt: now.Add(-3 * time.Hour)},
		gmailfake.Message{From: office, Subject: "Re: Payoff", Text: "Not sent yet", Labels: []string{"DRAFT"}, SentAt: now.Add(-2 * time.Hour)},
		gmailfake.Message{From: office, Subject: "Re: Payoff", Text: "Sent", Labels: []string{"SENT"}, SentAt: now.Add(-time.Hour)})
	var got []string
	for _, m := range must[core.Thread](t)(client.Thread(t.Context(), thread)).Messages {
		got = append(got, fmt.Sprintf("%s:%t", m.Body, m.IsDraft))
	}
	equal(t, "messages", got, []string{"Any news?:false", "Not sent yet:true", "Sent:false"})
}

// Gmail keeps a draft in its conversation only by the subject and the reply headers.
func TestTheHeadersOfAReply(t *testing.T) {
	for _, c := range []struct{ subject, want string }{
		{"Payoff", "Re: Payoff"},
		{"Re: Payoff", "Re: Payoff"},
		{"re: Payoff", "re: Payoff"},
		{"  RE: Payoff ", "RE: Payoff"},
		{"Regarding the payoff", "Re: Regarding the payoff"},
		{"Ok", "Re: Ok"},
		{"Fwd: Payoff", "Re: Fwd: Payoff"},
	} {
		client, mailbox := connect(t)
		thread := mailbox.AddThread(gmailfake.Message{From: dana, Subject: c.subject, MessageID: "<parent@example.com>"})
		parent := must[core.Thread](t)(client.Thread(t.Context(), thread)).Messages[0]
		// A broken reference is dropped and the parent stands once, at the end.
		parent.References = []string{"<first@example.com>", "broken", "<parent@example.com>", "", "<two words@example.com>"}
		draft := must[gmail.Draft](t)(client.CreateReplyDraft(t.Context(), parent, []core.Address{dana}, nil, "x"))
		saved := mailbox.Drafts()[0]
		if saved.Subject != c.want || draft.ThreadID != thread || saved.ThreadID != thread {
			t.Errorf("%q: subject %q in conversation %s, want %q in %s", c.subject, saved.Subject, saved.ThreadID, c.want, thread)
		}
		equal(t, "references", saved.References, []string{"<first@example.com>", "<parent@example.com>"})
		equal(t, "in reply to", saved.InReplyTo, "<parent@example.com>")
	}
}

// A change that is refused leaves the draft that staff may already have read.
func TestARefusedChangeLeavesTheDraft(t *testing.T) {
	client, mailbox := connect(t)
	thread := mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Payoff"})
	parent := must[core.Thread](t)(client.Thread(t.Context(), thread)).Messages[0]
	draft := must[gmail.Draft](t)(client.CreateReplyDraft(t.Context(), parent, []core.Address{dana}, nil, "First text."))
	before := mailbox.Drafts()
	for name, to := range map[string][]core.Address{
		"nobody":                      nil,
		"an address that is not one":  {{Email: "dana"}},
		"a letter that looks alike":   {{Email: "d\u0430na@seller.example.com"}},
		"a good one and a line break": {dana, {Email: "a@example.com\r\nBcc: b@example.com"}},
	} {
		if _, err := client.UpdateDraft(t.Context(), draft.ID, parent, to, nil, "Second text."); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	equal(t, "drafts", mailbox.Drafts(), before)
}

func TestALabelThatExistsIsNotMadeTwice(t *testing.T) {
	client, mailbox := connect(t)
	mailbox.AddLabel("EMAIL REPLIES")
	if _, err := client.CreateLabel(t.Context(), core.LabelEmailReplies); err == nil {
		t.Error("Gmail refused, and no error came back")
	}
	equal(t, "labels", mailbox.Labels(), []string{"EMAIL REPLIES"})
}

// Without a token source Google's library would use whatever credentials the machine has.
func TestAMailboxNeedsATokenSource(t *testing.T) {
	if client, err := gmail.New(t.Context(), nil); err == nil || client != nil {
		t.Errorf("got %v, %v", client, err)
	}
}

// Headers in a form or a character set that cannot be read stay as they are: nothing is dropped.
func TestHeadersThatCannotBeDecoded(t *testing.T) {
	client := answering(t, func(w http.ResponseWriter, _ *http.Request) {
		answerJSON(w, 200, `{"id":"t1","messages":[{"id":"m1","threadId":"t1","payload":{"mimeType":"text/plain","headers":[
			{"name":"SUBJECT","value":"=?x-nonsense?Q?abc?= file 12"},{"name":"from","value":"dana@example.com"},
			{"name":"To","value":"office@example.com, broken <"}],"body":{"data":""}}}]}`)
	})
	m := must[core.Thread](t)(client.Thread(t.Context(), "t1")).Messages[0]
	equal(t, "subject", m.Subject, "=?x-nonsense?Q?abc?= file 12")
	equal(t, "from", m.From.Email, "dana@example.com")
	equal(t, "to", m.To, []core.Address{{Email: "office@example.com, broken <"}})
	// Such a recipient list cannot be answered: the reply would go to fewer people.
	m.MessageIDHeader = "<a@example.com>"
	if _, err := client.CreateReplyDraft(t.Context(), m, m.To, nil, "x"); err == nil {
		t.Error("a reply to a header that cannot be read was accepted")
	}
}
