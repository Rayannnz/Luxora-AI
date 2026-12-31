package conversations

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
)

func (w *world) attach(t *testing.T, matterID string, files ...gmail.File) {
	t.Helper()
	w.InFirm(t, func(tx pgx.Tx) error {
		return SaveFiles(context.Background(), tx, w.Box, w.FirmID, matterID, files)
	})
}

func (w *world) waiting(t *testing.T) string {
	t.Helper()
	return w.one(t, "select count(*)::text from new_thread_files")
}

var survey = gmail.File{Name: "survey.pdf", ContentType: "application/pdf", Content: []byte("%PDF the survey")}

// PRD FR-17: the draft carries the files a person attached, and the database keeps them no
// longer than until it exists.
func TestTheDraftCarriesTheFilesAndTheyAreGone(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	large := gmail.File{Name: "plan.bin", ContentType: "application/octet-stream", Content: bytes.Repeat([]byte("0123456789"), 300_000)}
	w.attach(t, matterID, survey, large)
	if n := w.one(t, "select count(*)::text from new_thread_files where position(convert_to('survey', 'UTF8') in content_encrypted) > 0"); n != "0" {
		t.Error("a file is kept in the clear")
	}
	worker, args := &newThreadWorker{Deps: w.deps}, NewThreadArgs{FirmID: w.FirmID, MatterID: matterID}

	// Gmail made the draft, and the job ended before it could say so with the matter.
	w.exec(t, `create function refuse_draft() returns trigger language plpgsql as $$ begin raise exception 'injected fault'; end $$`)
	w.exec(t, "create trigger refuse before update of new_draft_id on matter_conversations for each row execute function refuse_draft()")
	if err := worker.Work(context.Background(), job(args)); err == nil || w.waiting(t) != "2" || len(w.Mailbox.Drafts()) != 1 {
		t.Fatalf("a job that broke off: %v, %s files, %d drafts", err, w.waiting(t), len(w.Mailbox.Drafts()))
	}
	w.exec(t, "drop trigger refuse on matter_conversations")
	for range 2 {
		if err := worker.Work(context.Background(), job(args)); err != nil {
			t.Fatal(err)
		}
		if n := w.waiting(t); n != "0" {
			t.Errorf("%s files are left", n)
		}
	}
	drafts := w.Mailbox.Drafts()
	if len(drafts) != 1 || len(drafts[0].Files) != 2 || len(w.Mailbox.Sent()) != 0 {
		t.Fatalf("%d drafts, %d sent", len(drafts), len(w.Mailbox.Sent()))
	}
	for i, want := range []gmail.File{survey, large} {
		if got := drafts[0].Files[i]; got.Name != want.Name || got.Type != want.ContentType || !bytes.Equal(got.Content, want.Content) {
			t.Errorf("file %d is %s, %s, %d bytes", i, got.Name, got.Type, len(got.Content))
		}
	}
	if got := w.one(t, "select new_draft_id from matter_conversations"); got != drafts[0].ID {
		t.Errorf("the matter names the draft %s", got)
	}
}

// A request that ends without a draft leaves no file, and its last word says why.
func TestARequestThatEndsWithoutADraftLeavesNoFile(t *testing.T) {
	const later = "The draft could not be created in Gmail just now. Ask for the new conversation again."
	for name, c := range map[string]struct {
		change  func(*testing.T, *world)
		last    bool
		problem string
	}{
		"no label": {func(_ *testing.T, w *world) { w.Mailbox.DeleteLabel(string(core.LabelEmailReplies)) }, false,
			`The label "Email Replies" does not exist in the mailbox Closings mailbox, so no new conversation was drafted. Create the label on the Connections page.`},
		"Gmail refuses a file": {func(_ *testing.T, w *world) {
			w.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.create", Status: 400, Reason: "invalidArgument"})
		}, false,
			"Gmail refused the draft with these files. It takes no programs, for example, and no archives that hold them. Ask for the new conversation again without such a file."},
		"Gmail is down to the last attempt": {func(_ *testing.T, w *world) {
			w.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.create", Status: 503})
		}, true, later},
		"the files cannot be decrypted": {func(t *testing.T, w *world) {
			w.exec(t, "update new_thread_files set content_encrypted = 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx'")
		}, true, later},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.Mailbox.AddLabel(string(core.LabelEmailReplies))
			matterID, ids := w.twoThreads(t)
			w.ask(t, matterID, ids)
			w.attach(t, matterID, survey)
			c.change(t, w)
			next := job(NewThreadArgs{FirmID: w.FirmID, MatterID: matterID})
			if c.last {
				next.Attempt = next.MaxAttempts
			}
			if err := (&newThreadWorker{Deps: w.deps}).Work(context.Background(), next); err != nil {
				t.Fatal(err)
			}
			if got := w.one(t, "select status || ' | ' || new_problem from matter_conversations"); got != "open | "+c.problem {
				t.Errorf("the matter's page says: %s", got)
			}
			if w.waiting(t) != "0" || len(w.Mailbox.Drafts()) != 0 {
				t.Errorf("%s files and %d drafts", w.waiting(t), len(w.Mailbox.Drafts()))
			}
		})
	}
}

// slowMailbox lets something happen just before the draft is asked for, or while it is made.
type slowMailbox struct {
	gmail.Client
	label, create func()
}

func (m slowMailbox) FindLabel(ctx context.Context, name core.GmailLabel) (string, bool, error) {
	if m.label != nil {
		m.label()
	}
	return m.Client.FindLabel(ctx, name)
}

func (m slowMailbox) CreateDraft(ctx context.Context, to, cc []core.Address, subject, body string, files ...gmail.File) (gmail.Draft, error) {
	if m.create != nil {
		m.create()
		if err := ctx.Err(); err != nil {
			return gmail.Draft{}, err
		}
	}
	return m.Client.CreateDraft(ctx, to, cc, subject, body, files...)
}

// A person ends the request, and perhaps makes another, while the job is at work. The first is
// not drafted without its files, and does not take the files of the second.
func TestARequestThatEndsWhileItIsDrafted(t *testing.T) {
	w := newWorld(t)
	w.Mailbox.AddLabel(string(core.LabelEmailReplies))
	matterID, ids := w.twoThreads(t)
	w.ask(t, matterID, ids)
	w.attach(t, matterID, survey)
	open := w.Connectors.Gmail
	during := func(m slowMailbox) *newThreadWorker {
		deps := w.deps
		deps.Connectors.Gmail = func(ctx context.Context, firm, id string) (gmail.Client, error) {
			client, err := open(ctx, firm, id)
			m.Client = client
			return m, err
		}
		return &newThreadWorker{Deps: deps}
	}
	args := NewThreadArgs{FirmID: w.FirmID, MatterID: matterID}
	other := gmail.File{Name: "deed.pdf", ContentType: "application/pdf", Content: []byte("The deed")}
	replace := func() {
		w.exec(t, "update matter_conversations set status = 'reviewed'")
		w.Clock.Advance(time.Minute)
		w.ask(t, matterID, ids)
		w.attach(t, matterID, other)
	}
	if err := during(slowMailbox{label: replace}).Work(context.Background(), job(args)); err != nil || len(w.Mailbox.Drafts()) != 0 || w.waiting(t) != "1" {
		t.Errorf("replaced before the draft: %v, %d drafts, %s files", err, len(w.Mailbox.Drafts()), w.waiting(t))
	}
	// Replaced while Gmail makes the draft: that draft exists, and is not taken for the new request's.
	if err := during(slowMailbox{create: replace}).Work(context.Background(), job(args)); err != nil || len(w.Mailbox.Drafts()) != 1 || w.waiting(t) != "1" ||
		w.one(t, "select (new_draft_id is null)::text from matter_conversations") != "true" {
		t.Errorf("replaced during the draft: %v, %d drafts, %s files", err, len(w.Mailbox.Drafts()), w.waiting(t))
	}
	// The job's time runs out at the last attempt: the request ends all the same, with its files.
	ctx, cancel := context.WithCancel(context.Background())
	last := job(args)
	last.Attempt = last.MaxAttempts
	if err := during(slowMailbox{create: cancel}).Work(ctx, last); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got := w.one(t, "select status from matter_conversations"); got != "open" || w.waiting(t) != "0" {
		t.Errorf("after the time ran out: %s, %s files", got, w.waiting(t))
	}
}
