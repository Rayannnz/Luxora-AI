package gmail_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
)

var (
	now    = time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	office = core.Address{Name: "Example Law", Email: "office@example.com"}
	dana   = core.Address{Name: "Dana Whitfield", Email: "dana@seller.example.com"}
	omar   = core.Address{Name: "Pérez, Omar", Email: "omar@lender.example.com"}
)

func connect(t *testing.T) (*gmail.Adapter, *gmailfake.Server) {
	t.Helper()
	mailbox := gmailfake.New(office.Email, core.FixedClock{T: now})
	server := httptest.NewServer(mailbox)
	t.Cleanup(server.Close)
	return dial(t, server.URL, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test"})), mailbox
}

func dial(t *testing.T, url string, tokens oauth2.TokenSource) *gmail.Adapter {
	t.Helper()
	client, err := gmail.New(context.Background(), tokens, option.WithEndpoint(url))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

func ids(set gmail.ChangeSet) []string {
	out := []string{}
	for _, r := range set.Added {
		out = append(out, r.ID)
	}
	return out
}

func TestChangesFromASavedPosition(t *testing.T) {
	client, mailbox := connect(t)
	ctx := t.Context()
	mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Old"})
	profile := must[gmail.Profile](t)(client.Profile(ctx))
	equal(t, "address", profile.Address, office.Email)

	thread := mailbox.AddThread()
	a := mailbox.AddMessage(thread, gmailfake.Message{From: dana, Subject: "Title report"})
	b := mailbox.AddMessage(thread, gmailfake.Message{From: dana, Subject: "Re: Title report"})
	mailbox.RepeatChange(a)
	mailbox.AdvanceHistory(5)
	mailbox.SetPageSize(1) // three pages

	first := must[gmail.ChangeSet](t)(client.Changes(ctx, profile.Position))
	equal(t, "added", first.Added, []gmail.MessageRef{{ID: a, ThreadID: thread}, {ID: b, ThreadID: thread}})
	equal(t, "position", first.Position, mailbox.Position())

	// The same position again, as after a crash before the new one was saved.
	equal(t, "the same change again", must[gmail.ChangeSet](t)(client.Changes(ctx, profile.Position)), first)

	next := must[gmail.ChangeSet](t)(client.Changes(ctx, first.Position))
	equal(t, "nothing new", next, gmail.ChangeSet{Position: first.Position})

	if _, err := client.Changes(ctx, ""); err == nil {
		t.Error("an empty position was accepted")
	}
}

func TestExpiredHistoryThenFullResynchronisation(t *testing.T) {
	client, mailbox := connect(t)
	ctx := t.Context()
	saved := mailbox.Position()
	mailbox.AddThread(gmailfake.Message{From: dana, SentAt: now.Add(-48 * time.Hour)})
	thread := mailbox.AddThread()
	a := mailbox.AddMessage(thread, gmailfake.Message{From: dana, SentAt: now.Add(-2 * time.Hour)})
	b := mailbox.AddMessage(thread, gmailfake.Message{From: dana, SentAt: now.Add(-time.Hour)})
	mailbox.ExpireHistory()
	mailbox.SetPageSize(1)

	if _, err := client.Changes(ctx, saved); !errors.Is(err, gmail.ErrHistoryExpired) {
		t.Fatalf("got %v, want ErrHistoryExpired", err)
	}
	recent := must[gmail.ChangeSet](t)(client.Recent(ctx, now.Add(-2*time.Hour)))
	equal(t, "recent", ids(recent), []string{b, a})

	c := mailbox.AddMessage(thread, gmailfake.Message{From: dana})
	equal(t, "after", ids(must[gmail.ChangeSet](t)(client.Changes(ctx, recent.Position))), []string{c})
}

func TestThreadAsPlainText(t *testing.T) {
	client, mailbox := connect(t)
	pdf := core.Attachment{Filename: "título.pdf", MimeType: "application/pdf", Size: 2048}
	thread := mailbox.AddThread()
	// Added out of order: the thread is still read oldest first.
	html := mailbox.AddMessage(thread, gmailfake.Message{From: omar, To: []core.Address{office}, SentAt: now.Add(-time.Hour),
		Subject: "Re: Payoff", MessageID: "<second@example.com>", References: []string{"<first@example.com>"},
		HTML: `<html><head><title>x</title><style>p{color:red}</style></head><body><p>Hello&nbsp;&amp; welcome,</p>` +
			`<div>line   one<br>line <b>two</b></div><script>alert("<b>no</b>")</script><!-- hidden --><p>5 &lt; 6</p></body></html>`})
	plain := mailbox.AddMessage(thread, gmailfake.Message{From: dana, To: []core.Address{office, omar}, Cc: []core.Address{omar},
		SentAt: now.Add(-2 * time.Hour), Subject: "Payoff", MessageID: "<first@example.com>", References: []string{},
		Text: "not this version", HTML: "<div>Hi,<br>The payoff is attached. Olé.</div>", Attachments: []core.Attachment{pdf}})

	got := must[core.Thread](t)(client.Thread(t.Context(), thread))
	equal(t, "thread", got, core.Thread{ID: thread, Messages: []core.Message{
		{ID: plain, ThreadID: thread, From: dana, To: []core.Address{office, omar}, Cc: []core.Address{omar},
			Subject: "Payoff", SentAt: now.Add(-2 * time.Hour), Body: "Hi,\nThe payoff is attached. Olé.",
			MessageIDHeader: "<first@example.com>", LabelIDs: []string{"INBOX", "UNREAD"}, Attachments: []core.Attachment{pdf}},
		{ID: html, ThreadID: thread, From: omar, To: []core.Address{office},
			Subject: "Re: Payoff", SentAt: now.Add(-time.Hour), Body: "Hello & welcome,\n\nline one\nline two\n\n5 < 6",
			MessageIDHeader: "<second@example.com>", References: []string{"<first@example.com>"}, LabelIDs: []string{"INBOX", "UNREAD"}},
	}})

	if _, err := client.Thread(t.Context(), "missing"); !errors.Is(err, gmail.ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestSearchThreads(t *testing.T) {
	client, mailbox := connect(t)
	ctx := t.Context()
	old := mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Outstanding items, 12 Oak St", SentAt: now.Add(-3 * time.Hour)})
	recent := mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Outstanding items, 9 Elm St", SentAt: now.Add(-time.Hour)})
	mailbox.AddThread(gmailfake.Message{From: omar, Subject: "Lunch"})
	mailbox.SetPageSize(1)

	query := `from:dana@seller.example.com subject:"outstanding items"`
	equal(t, "all", must[[]string](t)(client.SearchThreads(ctx, query, 10)), []string{recent, old})
	equal(t, "limited", must[[]string](t)(client.SearchThreads(ctx, query, 1)), []string{recent})
	equal(t, "excluded", must[[]string](t)(client.SearchThreads(ctx, query+" -oak", 10)), []string{recent})
	equal(t, "none", len(must[[]string](t)(client.SearchThreads(ctx, "nothing-like-this", 10))), 0)
}

// PRD FR-17: one new conversation with the people of a matter's earlier conversations. The
// draft answers no message, so Gmail gives it a conversation of its own. Nothing is sent.
func TestADraftThatBeginsANewConversation(t *testing.T) {
	client, mailbox := connect(t)
	ctx := t.Context()
	old := mailbox.AddThread(gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Earlier", Labels: []string{"SENT"}})
	to, cc := []core.Address{dana, omar}, []core.Address{{Email: "clerk@example.com"}}
	subject := "2026-0377 Delgado purchase — " + strings.Repeat("très important ", 6) + "fin"
	body := "Dear all,\n\nPlease use this conversation from now on.\n\nRegards,\nExample Law"

	draft := must[gmail.Draft](t)(client.CreateDraft(ctx, to, cc, "  "+subject+" ", body))
	if draft.ThreadID == "" || draft.ThreadID == old {
		t.Fatalf("the draft is in conversation %q, want a new one", draft.ThreadID)
	}
	equal(t, "draft", mailbox.Drafts(), []gmailfake.Draft{{ID: draft.ID, MessageID: draft.MessageID, ThreadID: draft.ThreadID,
		To: to, Cc: cc, Subject: subject, Body: body, References: []string{}}})
	equal(t, "sent", len(mailbox.Sent()), 0)
	read := must[core.Thread](t)(client.Thread(ctx, draft.ThreadID)).Messages
	if len(read) != 1 || !read[0].IsDraft || len(read[0].References) != 0 {
		t.Errorf("the new conversation: %+v", read)
	}

	// Refused before Gmail is asked, without quoting what was given.
	for name, try := range map[string]func() error{
		"no recipient": func() error { _, err := client.CreateDraft(ctx, nil, cc, subject, body); return err },
		"no subject":   func() error { _, err := client.CreateDraft(ctx, to, nil, " ", body); return err },
		"a line break in subject": func() error {
			_, err := client.CreateDraft(ctx, to, nil, "Private\r\nBcc: x@evil.example", body)
			return err
		},
		"a recipient that is none": func() error {
			_, err := client.CreateDraft(ctx, []core.Address{{Email: "private words"}}, nil, subject, body)
			return err
		},
	} {
		if err := try(); err == nil || strings.Contains(err.Error(), "Private") || strings.Contains(err.Error(), "private words") {
			t.Errorf("%s: %v", name, err)
		}
	}
	equal(t, "drafts after the refusals", len(mailbox.Drafts()), 1)
}

func TestReplyDraft(t *testing.T) {
	client, mailbox := connect(t)
	ctx := t.Context()
	subject := "Clôture de vente: " + strings.Repeat("très important ", 8) + "fin"
	thread := mailbox.AddThread(
		gmailfake.Message{From: office, To: []core.Address{dana}, Subject: subject, MessageID: "<one@example.com>", Labels: []string{"SENT"}},
		gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "RE: " + subject, MessageID: "<two@example.com>"})
	messages := must[core.Thread](t)(client.Thread(ctx, thread)).Messages
	parent := messages[1]
	to, cc := []core.Address{dana, omar}, []core.Address{{Email: "clerk@example.com"}}
	body := "Bonjour — voilà.\n\n" + strings.Repeat("long line ", 30) + "= end\n\nRegards,\nExample Law"

	draft := must[gmail.Draft](t)(client.CreateReplyDraft(ctx, parent, to, cc, body))
	want := gmailfake.Draft{ID: draft.ID, MessageID: draft.MessageID, ThreadID: thread, To: to, Cc: cc,
		Subject: "RE: " + subject, Body: body, InReplyTo: "<two@example.com>",
		References: []string{"<one@example.com>", "<two@example.com>"}}
	equal(t, "draft thread", draft.ThreadID, thread)
	equal(t, "draft", mailbox.Drafts(), []gmailfake.Draft{want})

	read := must[core.Thread](t)(client.Thread(ctx, thread)).Messages
	if last := read[len(read)-1]; !last.IsDraft || last.Body != body {
		t.Errorf("the draft is not read back as a draft with its text")
	}

	updated := must[gmail.Draft](t)(client.UpdateDraft(ctx, draft.ID, parent, to[:1], nil, "Shorter."))
	if updated.ID != draft.ID || updated.MessageID == draft.MessageID || updated.ThreadID != thread {
		t.Errorf("after the update: %+v, before: %+v", updated, draft)
	}
	want.MessageID, want.To, want.Cc, want.Body = updated.MessageID, to[:1], nil, "Shorter."
	equal(t, "updated draft", mailbox.Drafts(), []gmailfake.Draft{want})

	for range 2 { // the second time it is already gone
		if err := client.DeleteDraft(ctx, draft.ID); err != nil {
			t.Fatal(err)
		}
	}
	equal(t, "drafts left", mailbox.Drafts(), []gmailfake.Draft{})
	if _, err := client.UpdateDraft(ctx, draft.ID, parent, to, nil, "x"); !errors.Is(err, gmail.ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}

	first := must[gmail.Draft](t)(client.CreateReplyDraft(ctx, messages[0], to, nil, "x"))
	equal(t, "Re: is added", mailbox.Drafts()[0].Subject, "Re: "+subject)
	equal(t, "thread of the second draft", first.ThreadID, thread)
}

func TestReplyDraftRefusesBadInput(t *testing.T) {
	client, mailbox := connect(t)
	good := core.Message{ThreadID: mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Hi"}), Subject: "Hi", MessageIDHeader: "<a@example.com>"}
	for name, c := range map[string]struct {
		change func(*core.Message)
		to, cc core.Address
	}{
		"line break in the subject":     {change: func(m *core.Message) { m.Subject = "private\r\nBcc: x@example.com" }},
		"line break in the Message-ID":  {change: func(m *core.Message) { m.MessageIDHeader = "<a@b>\r\nBcc: x@example.com" }},
		"no Message-ID":                 {change: func(m *core.Message) { m.MessageIDHeader = "" }},
		"no thread":                     {change: func(m *core.Message) { m.ThreadID = "" }},
		"reply to a draft":              {change: func(m *core.Message) { m.IsDraft = true }},
		"line break in an address":      {to: core.Address{Email: "private@example.com\nBcc: x@example.com"}},
		"line break in a name":          {to: core.Address{Name: "private\r\nBcc: x", Email: "a@example.com"}},
		"line break in a cc":            {cc: core.Address{Name: "private\nx", Email: "a@example.com"}},
		"two addresses in one":          {to: core.Address{Email: "private@example.com, b@example.com"}},
		"an address header not parsed":  {to: core.Address{Email: "private, unparsed <"}},
		"an address with a name inside": {to: core.Address{Email: "private <a@example.com>"}},
	} {
		message, to, cc := good, []core.Address{dana}, []core.Address(nil)
		if c.change != nil {
			c.change(&message)
		}
		if c.to.Email != "" {
			to = []core.Address{c.to}
		}
		if c.cc.Email != "" {
			cc = []core.Address{c.cc}
		}
		_, err := client.CreateReplyDraft(t.Context(), message, to, cc, "text")
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "private") {
			t.Errorf("%s: the error quotes the input", name)
		}
	}
	if _, err := client.CreateReplyDraft(t.Context(), good, nil, nil, "text"); err == nil {
		t.Error("no recipient: accepted")
	}
	equal(t, "drafts", mailbox.Drafts(), []gmailfake.Draft{})
}

func TestLabels(t *testing.T) {
	client, mailbox := connect(t)
	ctx := t.Context()
	thread := mailbox.AddThread()
	id := mailbox.AddMessage(thread, gmailfake.Message{From: dana, Subject: "Hi"})
	lowercase := mailbox.AddLabel("email replies") // the firm typed the name in another case

	if _, found, err := client.FindLabel(ctx, core.LabelTaskDraft); found || err != nil {
		t.Fatalf("found %v, err %v", found, err)
	}
	created := must[string](t)(client.CreateLabel(ctx, core.LabelTaskDraft))
	label, found, err := client.FindLabel(ctx, core.LabelTaskDraft)
	if err != nil || !found || label != created {
		t.Fatalf("found %v %q, created %q, err %v", found, label, created, err)
	}
	// Gmail will not create a second label that differs only by case, so this one is ours.
	if got, found, _ := client.FindLabel(ctx, core.LabelEmailReplies); !found || got != lowercase {
		t.Errorf("a label that differs only by case: found %v %q, want %q", found, got, lowercase)
	}
	for range 2 {
		if err := client.AddLabel(ctx, id, label); err != nil {
			t.Fatal(err)
		}
	}
	equal(t, "labels", mailbox.MessageLabels(id), []string{"INBOX", "UNREAD", string(core.LabelTaskDraft)})

	parent := must[core.Thread](t)(client.Thread(ctx, thread)).Messages[0]
	draft := must[gmail.Draft](t)(client.CreateReplyDraft(ctx, parent, []core.Address{dana}, nil, "x"))
	if err := client.AddLabel(ctx, draft.MessageID, label); err == nil || errors.Is(err, gmail.ErrNotFound) {
		t.Errorf("a label on a draft: got %v", err)
	}
	equal(t, "draft labels", mailbox.MessageLabels(draft.MessageID), []string{"DRAFT"})

	if err := client.AddLabel(ctx, "missing", label); !errors.Is(err, gmail.ErrNotFound) {
		t.Errorf("an unknown message: got %v", err)
	}
	mailbox.DeleteLabel(string(core.LabelTaskDraft))
	if err := client.AddLabel(ctx, id, label); !errors.Is(err, gmail.ErrNotFound) {
		t.Errorf("a deleted label: got %v", err)
	}
}

func TestRevokedAccess(t *testing.T) {
	client, mailbox := connect(t)
	mailbox.SetRevoked(true)
	if _, err := client.Profile(t.Context()); !errors.Is(err, gmail.ErrNeedsReconnect) {
		t.Errorf("HTTP 401: got %v", err)
	}

	// The refresh itself fails, through the real oauth2 library.
	answer := `{"error":"invalid_grant","error_description":"private"}`
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(answer))
	}))
	defer google.Close()
	config := oauth2.Config{ClientID: "id", ClientSecret: "secret", Endpoint: oauth2.Endpoint{TokenURL: google.URL}}
	expired := config.TokenSource(t.Context(), &oauth2.Token{RefreshToken: "private"})
	client = dial(t, google.URL, expired)
	if _, err := client.Profile(t.Context()); !errors.Is(err, gmail.ErrNeedsReconnect) {
		t.Errorf("invalid_grant: got %v", err)
	}
	answer = `{"error":"temporarily_unavailable","error_description":"private"}`
	_, err := client.Profile(t.Context())
	if err == nil || errors.Is(err, gmail.ErrNeedsReconnect) || strings.Contains(err.Error(), "private") {
		t.Errorf("another refresh error: got %v", err)
	}
}

func TestRateLimitsAndOtherFailures(t *testing.T) {
	client, mailbox := connect(t)
	for _, c := range []struct {
		failure gmailfake.Failure
		wait    time.Duration // 0 when it is not a rate limit
		limit   string        // which limit the log names
	}{
		{gmailfake.Failure{Status: 429, RetryAfter: 30 * time.Second}, 30 * time.Second, "429"},
		{gmailfake.Failure{Status: 429}, time.Minute, "429"},
		{gmailfake.Failure{Status: 403, Reason: "userRateLimitExceeded"}, time.Minute, "403 userRateLimitExceeded"},
		{gmailfake.Failure{Status: 403, Reason: "rateLimitExceeded"}, time.Minute, "403 rateLimitExceeded"},
		// Only Google's sentence tells this limit from the others. It is looked at, never copied.
		{gmailfake.Failure{Status: 429, Reason: "rateLimitExceeded", Message: "Too many concurrent requests for user PRIVATE"}, time.Minute,
			"429 rateLimitExceeded, too many at once"},
		{gmailfake.Failure{Status: 403, Reason: "insufficientPermissions"}, 0, ""},
		{gmailfake.Failure{Status: 500, Reason: "backendError"}, 0, ""},
	} {
		mailbox.FailNext(1, c.failure)
		_, err := client.Profile(t.Context())
		var limit *gmail.RateLimitError
		if errors.As(err, &limit) != (c.wait > 0) || (limit != nil && (limit.RetryAfter != c.wait || limit.Limit != c.limit)) || err == nil ||
			strings.Contains(err.Error(), "PRIVATE") {
			t.Errorf("%+v: got %v", c.failure, err)
		}
	}
	mailbox.FailNext(1, gmailfake.Failure{Method: "labels.list", Status: 500})
	must[gmail.Profile](t)(client.Profile(t.Context()))
	if _, _, err := client.FindLabel(t.Context(), core.LabelTaskDraft); err == nil {
		t.Error("a failure for one method did not happen")
	}
}

func TestErrorsDoNotQuoteTheSearch(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close() // nothing answers
	client := dial(t, server.URL, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test"}))
	_, err := client.SearchThreads(t.Context(), "private", 1)
	if err == nil || strings.Contains(err.Error(), "private") {
		t.Errorf("got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.SearchThreads(ctx, "private", 1); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "private") {
		t.Errorf("cancelled: got %v", err)
	}
}

func TestConcurrentUse(t *testing.T) {
	client, mailbox := connect(t)
	thread := mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Hi"})
	parent := must[core.Thread](t)(client.Thread(t.Context(), thread)).Messages[0]
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			mailbox.AddMessage(thread, gmailfake.Message{From: dana, Subject: "Hi"})
			_, err := client.CreateReplyDraft(t.Context(), parent, []core.Address{dana}, nil, "x")
			_, err2 := client.Thread(t.Context(), thread)
			if err := errors.Join(err, err2); err != nil {
				t.Error(err)
			}
			mailbox.Drafts()
		})
	}
	wg.Wait()
	equal(t, "drafts", len(mailbox.Drafts()), 10)
}

// PRD FR-01 and FR-09: the connector can send one thing only, a draft that already exists. It
// cannot send a message of its own making, and it cannot put a message into the mailbox as if
// it had arrived. Google's permission does not stop us, so this does. Who may call SendDraft
// is checked in internal/drafts.
func TestOnlyAnExistingDraftCanBeSent(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = slices.DeleteFunc(files, func(f string) bool { return strings.HasSuffix(f, "_test.go") })
	if !slices.Contains(files, "adapter.go") {
		t.Fatalf("the adapter's source was not found in %v", files)
	}
	for _, file := range files {
		source := string(must[[]byte](t)(os.ReadFile(file)))
		for _, call := range []string{"Messages.Send(", "Messages.Insert(", "Messages.Import("} {
			if strings.Contains(source, call) {
				t.Errorf("%s contains %s", file, call)
			}
		}
		// One send call in the whole package: the adapter's SendDraft.
		if n := strings.Count(source, ".Send("); file == "adapter.go" && n != 1 || file != "adapter.go" && n != 0 {
			t.Errorf("%s contains %d send calls", file, n)
		}
	}
	if adapter := string(must[[]byte](t)(os.ReadFile("adapter.go"))); !strings.Contains(adapter, "a.users.Drafts.Send(me, &gmailapi.Draft{Id: draftID})") {
		t.Error("the adapter's one send call no longer sends an existing draft by its id")
	}
}
