package inbox

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
)

// What the dashboard shows when something fails on the way: a failure is an error and never
// "nothing waits" (PRD FR-12), nothing is half written, and the next check does the work.

// breaking makes the database refuse the next statement that holds its words.
type breaking struct {
	mu    sync.Mutex
	words string
	lost  bool // the statement never reaches the database, as when the connection is lost
	met   int
}

func (b *breaking) on(words string) { b.arm(words, false) }

func (b *breaking) arm(words string, lost bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.words, b.lost, b.met = words, lost, 0
}

// repaired ends the failure and says how often it happened.
func (b *breaking) repaired() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.words = ""
	return b.met
}

func (b *breaking) hits(sql string) (hit, lost bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.words == "" || !strings.Contains(strings.Join(strings.Fields(sql), " "), b.words) {
		return false, false
	}
	b.met++
	return true, b.lost
}

func (b *breaking) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	// The statement below is traced too, so nothing is held while it runs.
	hit, lost := b.hits(data.SQL)
	if lost {
		_ = conn.DeallocateAll(ctx) // so that it fails at the same point whether or not it ran before
		cut, cancel := context.WithCancel(ctx)
		cancel()
		return cut
	}
	if hit {
		// Row-level security reads this setting for every row: the statement now ends in an error.
		_, _ = conn.Exec(ctx, "select set_config('app.firm_id', 'broken', true)")
	}
	return ctx
}

func (*breaking) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// newBreakable is a world whose database can be made to fail.
func newBreakable(t *testing.T) (*world, *breaking) {
	w, b := newWorld(t), &breaking{}
	config, err := pgxpool.ParseConfig(w.DB.AppURL)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Tracer = b
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w.deps.Pool = pool
	return w, b
}

// flaky is the mailbox with requests that Gmail does not answer.
type flaky struct {
	gmail.Client
	search func(query string) error
	thread func(id string) error
}

func (f flaky) SearchThreads(ctx context.Context, query string, limit int) ([]string, error) {
	if f.search != nil {
		if err := f.search(query); err != nil {
			return nil, err
		}
	}
	return f.Client.SearchThreads(ctx, query, limit)
}

func (f flaky) Thread(ctx context.Context, id string) (core.Thread, error) {
	if f.thread != nil {
		if err := f.thread(id); err != nil {
			return core.Thread{}, err
		}
	}
	return f.Client.Thread(ctx, id)
}

// rows counts what is kept, in all.
func (w *world) rows(t *testing.T) (n int) {
	t.Helper()
	if err := w.DB.Owner.QueryRow(context.Background(), "select count(*) from email_threads").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (w *world) message(t *testing.T, threadID string) string {
	t.Helper()
	thread, err := w.mailbox.Thread(context.Background(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	return thread.Messages[0].ID
}

func wantInboxError(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "inbox: ") {
		t.Errorf("%s: the error is %v, want one that names the inbox", what, err)
	}
}

func TestAConversationThatCannotBeSavedIsAnErrorAndSavedTheNextTime(t *testing.T) {
	for _, words := range []string{
		"select lower(account_reference) from integrations",        // which addresses are the firm's
		"select coalesce(account_reference, '') from integrations", // who sent the firm's answer
		"insert into email_threads",
	} {
		t.Run(words, func(t *testing.T) {
			w, b := newBreakable(t)
			id := w.Mailbox.AddThread(from(dana, "Survey"), sent("Re: Survey"))
			thread, err := w.mailbox.Thread(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			b.on(words)
			wantInboxError(t, "reading the conversation", w.deps.OnThread(context.Background(), w.FirmID, w.MailboxID, thread))
			if n := b.repaired(); n != 1 {
				t.Fatalf("the statement failed %d times, want once", n)
			}
			if got := w.row(t, id); got != "" {
				t.Errorf("a conversation that could not be saved left a row: %s", got)
			}
			w.read(t, id)
			w.want(t, "the next time", id, "Survey | Dana Pike | dana@pike-law.example | answered | unread | no draft | unknown")
		})
	}
}

func TestACheckThatCannotBeWrittenDownIsAnErrorAndChangesNothing(t *testing.T) {
	for _, words := range []string{
		"update email_threads set unread",
		"update email_threads set has_draft",
		"select provider_thread_id from email_threads",
		"lost: select provider_thread_id from email_threads",
	} {
		t.Run(words, func(t *testing.T) {
			words, lost := strings.CutPrefix(words, "lost: ")
			w, b := newBreakable(t)
			known := w.Mailbox.AddThread(from(dana, "Payoff letter"))
			w.read(t, known)
			w.Mailbox.PersonReads(w.message(t, known))
			older := w.Mailbox.AddThread(from(dana, "Older question")) // never read by a check

			b.arm(words, lost)
			wantInboxError(t, "the check", w.deps.AfterCheck(context.Background(), w.FirmID, w.MailboxID, w.mailbox))
			if n := b.repaired(); n != 1 {
				t.Fatalf("the statement failed %d times, want once", n)
			}
			// All of it or none: the email that was read is not half taken off the dashboard.
			w.want(t, "after the failure", known, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | unread | no draft | no reply")
			if got := w.row(t, older); got != "" {
				t.Errorf("the unread email of before has a row after a failed check: %s", got)
			}

			w.afterCheck(t)
			w.want(t, "the next check", known, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | read | no draft | no reply")
			w.want(t, "the next check", older, "Older question | Dana Pike | dana@pike-law.example | waiting | unread | no draft | no reply")
		})
	}
}

// The mail that was in the mailbox before it was connected is read one conversation at a time.
// One that cannot be saved does not stop the others, and the check still ends in an error.
func TestOneConversationOfBeforeThatCannotBeSavedDoesNotLoseTheOthers(t *testing.T) {
	w, b := newBreakable(t)
	first, second := w.Mailbox.AddThread(from(dana, "First question")), w.Mailbox.AddThread(from(dana, "Second question"))
	saved := 0
	// The first of the two cannot be saved. The second is read after it and saved.
	mailbox := flaky{Client: w.mailbox, thread: func(string) error {
		if saved++; saved == 1 {
			b.on("insert into email_threads")
		} else {
			b.repaired()
		}
		return nil
	}}
	wantInboxError(t, "the check", w.deps.AfterCheck(context.Background(), w.FirmID, w.MailboxID, mailbox))
	if n := w.rows(t); n != 1 {
		t.Fatalf("%d conversations were saved, want the one that could be", n)
	}
	w.afterCheck(t)
	for _, id := range []string{first, second} {
		if got := w.row(t, id); !strings.Contains(got, "| waiting | unread |") {
			t.Errorf("after the next check: %q", got)
		}
	}
}

func TestWhenGmailDoesNotAnswerACheck(t *testing.T) {
	down := errors.New("gmail: no answer")
	scene := func(t *testing.T) (w *world, known, older string) {
		w = newWorld(t)
		known = w.Mailbox.AddThread(from(dana, "Payoff letter"))
		w.read(t, known)
		w.Mailbox.PersonReads(w.message(t, known))
		return w, known, w.Mailbox.AddThread(from(dana, "Older question"))
	}

	// The search for drafts fails after the search for unread email worked: nothing is concluded
	// from half of what Gmail knows.
	t.Run("the second search", func(t *testing.T) {
		w, known, older := scene(t)
		mailbox := flaky{Client: w.mailbox, search: func(query string) error {
			if query == "in:draft" {
				return down
			}
			return nil
		}}
		err := w.deps.AfterCheck(context.Background(), w.FirmID, w.MailboxID, mailbox)
		if wantInboxError(t, "the check", err); !errors.Is(err, down) {
			t.Errorf("the error does not carry Gmail's: %v", err)
		}
		w.want(t, "after the failure", known, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | unread | no draft | no reply")
		if got := w.row(t, older); got != "" {
			t.Errorf("a row after a failed search: %s", got)
		}
	})

	// An email that was deleted between the search and the reading is not an error, and the
	// next one is still read.
	t.Run("a conversation deleted since the search", func(t *testing.T) {
		w, known, older := scene(t)
		another := w.Mailbox.AddThread(from(dana, "Another question"))
		asked := 0
		var gone string
		mailbox := flaky{Client: w.mailbox, thread: func(id string) error {
			if asked++; asked == 1 {
				gone = id
				return gmail.ErrNotFound
			}
			return nil
		}}
		if err := w.deps.AfterCheck(context.Background(), w.FirmID, w.MailboxID, mailbox); err != nil {
			t.Fatalf("a deleted conversation failed the check: %v", err)
		}
		if asked != 2 {
			t.Errorf("Gmail was asked for %d conversations, want both that were not known", asked)
		}
		for _, id := range []string{older, another} {
			if got, deleted := w.row(t, id), id == gone; (got == "") != deleted {
				t.Errorf("conversation %s (deleted: %v) has the row %q", id, deleted, got)
			}
		}
		w.want(t, "the email that was read", known, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | read | no draft | no reply")
	})

	// Any other failure ends the reading: the rest would fail the same way. What the check
	// had already written down stays, and the next check reads the conversations.
	t.Run("a conversation that cannot be read", func(t *testing.T) {
		w, known, older := scene(t)
		another := w.Mailbox.AddThread(from(dana, "Another question"))
		asked := 0
		mailbox := flaky{Client: w.mailbox, thread: func(string) error { asked++; return down }}
		err := w.deps.AfterCheck(context.Background(), w.FirmID, w.MailboxID, mailbox)
		if wantInboxError(t, "the check", err); !errors.Is(err, down) || asked != 1 {
			t.Errorf("the error is %v after %d requests, want Gmail's after one", err, asked)
		}
		w.want(t, "the email that was read", known, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | read | no draft | no reply")
		w.afterCheck(t)
		for _, id := range []string{older, another} {
			if got := w.row(t, id); !strings.Contains(got, "| waiting | unread |") {
				t.Errorf("after the next check: %q", got)
			}
		}
	})
}

// Gmail answers a search with at most as many conversations as were asked for. When the answer is
// full, a conversation that it does not name may still be unread: nothing is taken for read then.
func TestAFullSearchAnswerTakesNothingForRead(t *testing.T) {
	w := newWorld(t)
	var log bytes.Buffer
	w.deps.Log = slog.New(slog.NewTextHandler(&log, nil))
	known := w.Mailbox.AddThread(from(dana, "Payoff letter"))
	w.read(t, known)
	w.Mailbox.PersonReads(w.message(t, known))
	for range mostUnread {
		w.Mailbox.AddThread(from(dana, "A private subject"))
	}

	w.afterCheck(t)
	w.want(t, "not named by a full answer", known, "Payoff letter | Dana Pike | dana@pike-law.example | waiting | unread | no draft | no reply")
	// Of the mail it never read, one check reads so many and leaves the rest to the next.
	if n := w.rows(t); n != 1+perCheck {
		t.Errorf("%d rows after one check, want the known one and %d of the others", n, perCheck)
	}
	if got := log.String(); !strings.Contains(got, "Gmail named more conversations than one search asks for") || !strings.Contains(got, "unread=200") {
		t.Errorf("the log does not say that the answer was full: %s", got)
	} else if strings.Contains(got, "private") || strings.Contains(got, "pike-law") {
		t.Errorf("the log holds email text: %s", got)
	}
	w.afterCheck(t)
	if n := w.rows(t); n != 1+2*perCheck {
		t.Errorf("%d rows after the second check, want %d more", n, perCheck)
	}
}

// A conversation without a message has nothing to say, and a header that somebody made very
// long, or filled with what a database refuses, is cut and cleaned and not an error.
func TestWhatIsKeptFitsTheDatabase(t *testing.T) {
	w := newWorld(t)
	if err := w.deps.OnThread(context.Background(), w.FirmID, w.MailboxID, core.Thread{ID: "empty"}); err != nil {
		t.Fatalf("a conversation without a message: %v", err)
	}
	if n := w.rows(t); n != 0 {
		t.Fatalf("%d rows for a conversation without a message", n)
	}

	long := strings.Repeat("é", 400) // two bytes each: the cut must not end inside one
	odd := core.Thread{ID: "odd", Messages: []core.Message{{
		ID: "m-odd", ThreadID: "odd", Subject: "x" + long, MessageIDHeader: "<" + strings.Repeat("h", 2000) + ">",
		From:   core.Address{Name: "Dana\x00 \xff Pike", Email: "  Dana@Pike-Law.example "},
		To:     []core.Address{office},
		SentAt: now.Add(-time.Hour), LabelIDs: []string{"INBOX", "UNREAD"}, SenderAuthenticated: true,
	}}}
	if err := w.deps.OnThread(context.Background(), w.FirmID, w.MailboxID, odd); err != nil {
		t.Fatalf("an email with odd headers: %v", err)
	}
	var subject, name, email, header string
	if err := w.DB.Owner.QueryRow(context.Background(), "select subject, from_name, from_email, incoming_header_id from email_threads where provider_thread_id = 'odd'").
		Scan(&subject, &name, &email, &header); err != nil {
		t.Fatal(err)
	}
	if len(subject) > 300 || !utf8.ValidString(subject) || !strings.HasPrefix(subject, "xééé") {
		t.Errorf("the subject has %d bytes, valid: %v", len(subject), utf8.ValidString(subject))
	}
	if name != "Dana \uFFFD Pike" || email != "dana@pike-law.example" || len(header) != 998 {
		t.Errorf("name %q, address %q, header of %d bytes", name, email, len(header))
	}
}
