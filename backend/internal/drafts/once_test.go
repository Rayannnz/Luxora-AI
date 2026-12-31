package drafts_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/ledger"
)

func (f *fixture) count(t *testing.T, query string) (n int) {
	t.Helper()
	if err := f.DB.Owner.QueryRow(context.Background(), "select count(*) from "+query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The ledger holds a claim, so of many workers at the same draft only one makes it.
func TestManyWorkersMakeOneDraft(t *testing.T) {
	f := setup(t)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { _, _, errs[i] = f.create() })
	}
	wg.Wait()
	made := 0
	for _, err := range errs {
		if err == nil {
			made++
		} else if !errors.Is(err, ledger.ErrInProgress) {
			t.Errorf("a worker was told %v", err)
		}
	}
	if n := len(f.Mailbox.Drafts()); n != 1 || made == 0 {
		t.Errorf("%d drafts, %d workers succeeded", n, made)
	}
	if n := f.count(t, "audit_events where event_type = 'gmail.create_draft'"); n != 1 {
		t.Errorf("%d audit records of one draft", n)
	}
}

// PRD FR-08: "Record the applied label, Gmail label ID, target message or draft ID, and timestamp".
func TestLabelIsRecordedOnceAndAfterACrash(t *testing.T) {
	f := setup(t)
	draft, _, err := f.create()
	if err != nil {
		t.Fatal(err)
	}
	const recorded = `audit_events where event_type = 'gmail.add_label' and metadata_redacted ->> 'label' = 'Email Replies'
		and metadata_redacted ->> 'label_id' <> '' and created_at is not null`
	record := func(want int) {
		t.Helper()
		if n := f.count(t, recorded+" and metadata_redacted ->> 'draft' = '"+draft.ID+"' and resource_id = '"+f.reply.ReplyTo.ID+"'"); n != want {
			t.Errorf("%d records of the label, want %d", n, want)
		}
		if n := f.count(t, "action_executions where gmail_label_name = 'Email Replies' and gmail_label_id is not null"); n != 1 {
			t.Errorf("%d ledger entries carry the label", n)
		}
	}
	record(1)
	if _, _, err := f.create(); err != nil {
		t.Fatal(err)
	}
	record(1)
	// The worker died between the draft and the record of its label. The next attempt catches up.
	if _, err := f.DB.Owner.Exec(context.Background(), "update action_executions set gmail_label_id = null, gmail_label_name = null"); err != nil {
		t.Fatal(err)
	}
	if _, already, err := f.create(); err != nil || !already {
		t.Fatalf("already %t, %v", already, err)
	}
	record(2)
	if n := len(f.Mailbox.Drafts()); n != 1 {
		t.Errorf("%d drafts", n)
	}
}

func TestAFailedAttemptIsDoneByTheNext(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fail  gmailfake.Failure
		label bool // the message has its label after the failure
	}{
		{"the label", gmailfake.Failure{Method: "messages.modify", Status: 500}, false},
		{"the draft", gmailfake.Failure{Method: "drafts.create", Status: 500}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.Mailbox.FailNext(1, tc.fail)
			if _, _, err := f.create(); err == nil {
				t.Fatal("no error")
			}
			// Label first, then draft: a draft without its label cannot exist.
			if got := slices.Contains(f.Mailbox.MessageLabels(f.reply.ReplyTo.ID), "Email Replies"); got != tc.label || len(f.Mailbox.Drafts()) != 0 {
				t.Errorf("after the failure: labelled %t, %d drafts", got, len(f.Mailbox.Drafts()))
			}
			if n := f.count(t, "audit_events where event_type like 'gmail.%'"); n != 0 {
				t.Errorf("%d audit records of something that did not happen", n)
			}
			draft, already, err := f.create()
			if err != nil || already || draft.ID == "" || len(f.Mailbox.Drafts()) != 1 {
				t.Errorf("second attempt: %+v, %t, %v", draft, already, err)
			}
			if n := f.count(t, "action_executions where execution_status = 'succeeded' and attempts = 2"); n != 1 {
				t.Error("the ledger does not show the second attempt")
			}
		})
	}
}

// After a lost answer the draft is looked for in the conversation. Only one with the same frame is
// taken for ours.
func TestWhichDraftIsTakenForOurs(t *testing.T) {
	const ours = "Dear Pat Example,\n\nTomorrow at noon.\n\nRegards,\nExample Law Closing"
	for _, tc := range []struct {
		name, body string
		found      bool
	}{
		{"wrapped by Gmail", "Dear Pat Example,\r\n\r\nWe can meet\r\ntomorrow.\r\n\r\nRegards,\r\nExample  Law Closing\r\n", true},
		{"another greeting", strings.Replace(ours, "Pat Example", "Counsel", 1), false},
		{"another sign-off", strings.Replace(ours, "Example Law Closing", "Sam", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			if _, err := f.mailbox.CreateReplyDraft(context.Background(), f.reply.ReplyTo, f.reply.To, nil, tc.body); err != nil {
				t.Fatal(err)
			}
			// An attempt that never heard back.
			f.Mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.create", Status: 500})
			if _, _, err := f.create(); err == nil {
				t.Fatal("no error")
			}
			draft, already, err := f.create()
			want := 2
			if tc.found {
				want = 1
			}
			if err != nil || already != tc.found || len(f.Mailbox.Drafts()) != want || (draft.ID == "") != tc.found {
				t.Errorf("%+v, already %t, %v, %d drafts", draft, already, err, len(f.Mailbox.Drafts()))
			}
		})
	}
}

// What Gmail would refuse, or read as something else, is refused before anything is written.
func TestUnsafeReplyIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	for name, tc := range map[string]struct {
		change      func(r *drafts.Reply)
		cannotReply bool // else a mistake of ours
	}{
		"a subject of two lines": {func(r *drafts.Reply) { r.ReplyTo.Subject = "Keys\r\nBcc: x@other.example" }, true},
		"a name of two lines": {func(r *drafts.Reply) {
			r.To = []core.Address{{Name: "Pat\nBcc: x@other.example", Email: "pat@other.example"}}
		}, true},
		"two addresses in one":             {func(r *drafts.Reply) { r.To = []core.Address{{Email: "pat@other.example, x@other.example"}} }, true},
		"an address with a name in it":     {func(r *drafts.Reply) { r.To = []core.Address{{Email: "Pat <pat@other.example>"}} }, true},
		"an address outside ASCII":         {func(r *drafts.Reply) { r.Cc = []core.Address{{Email: "pät@other.example"}} }, true},
		"a Message-ID of two parts":        {func(r *drafts.Reply) { r.ReplyTo.MessageIDHeader = "<a@b.example> <c@d.example>" }, true},
		"an answer to a draft":             {func(r *drafts.Reply) { r.ReplyTo.IsDraft = true }, true},
		"an answer outside a conversation": {func(r *drafts.Reply) { r.ReplyTo.ThreadID = "" }, true},
		"no key":                           {func(r *drafts.Reply) { r.Key = "" }, false},
		"no text":                          {func(r *drafts.Reply) { r.Body = "" }, false},
		"no label":                         {func(r *drafts.Reply) { r.Label = "" }, false},
		"no sentence for the audit log":    {func(r *drafts.Reply) { r.Summary = "" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			tc.change(&f.reply)
			_, _, err := f.create()
			if err == nil || errors.Is(err, drafts.ErrCannotReply) != tc.cannotReply {
				t.Errorf("error %v", err)
			}
			if len(f.Mailbox.Drafts()) != 0 || f.count(t, "action_executions") != 0 || slices.Contains(f.Mailbox.MessageLabels(f.reply.ReplyTo.ID), "Email Replies") {
				t.Error("something was written")
			}
		})
	}
}

// slowDelete is a mailbox that puts drafts elsewhere and deletes only at the third request.
type slowDelete struct {
	elsewhere
	left *int
}

func (s slowDelete) DeleteDraft(ctx context.Context, id string) error {
	if *s.left--; *s.left > 0 {
		return errors.New("gmail: not now")
	}
	return s.elsewhere.DeleteDraft(ctx, id)
}

func TestMisplacedDraftIsRemovedAtTheThirdRequest(t *testing.T) {
	f := setup(t)
	left := 3
	f.mailbox = slowDelete{elsewhere{f.mailbox, false}, &left}
	if _, _, err := f.create(); !errors.Is(err, drafts.ErrCannotReply) || errors.Is(err, drafts.ErrLeftBehind) {
		t.Errorf("error %v", err)
	}
	if n := len(f.Mailbox.Drafts()); n != 0 {
		t.Errorf("%d drafts were left outside the conversation", n)
	}
}

func TestRateLimitIsPassedOnAndWritesNothing(t *testing.T) {
	f := setup(t)
	f.Mailbox.FailNext(100, gmailfake.Failure{Method: "drafts.create", Status: 429, RetryAfter: 30 * time.Second})
	_, _, err := f.create()
	var limit *gmail.RateLimitError
	if !errors.As(err, &limit) || limit.RetryAfter <= 0 || len(f.Mailbox.Drafts()) != 0 {
		t.Errorf("error %v, %d drafts", err, len(f.Mailbox.Drafts()))
	}
}

// A job that names one firm and the mailbox of another sends nothing: the switch that is on belongs
// to a firm that the job cannot see. The ledger of the mailbox's own firm knows nothing of it.
func TestAnotherFirmsMailboxDoesNotSend(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	other := f.DB.Firm(t, "Other Law")
	if id, _, err := drafts.Send(context.Background(), f.DB.App, f.mailbox, other, s); !errors.Is(err, drafts.ErrSwitchedOff) || id != "" {
		t.Errorf("sent %q, %v", id, err)
	}
	f.untouched(t)
	// Nor does it hear of a sending that the other firm did under the same key.
	if _, _, err := f.send(s); err != nil {
		t.Fatal(err)
	}
	if id, err := drafts.Confirm(context.Background(), f.DB.App, f.mailbox, other, s); err != nil || id != "" {
		t.Errorf("another firm's sending was confirmed as %q, %v", id, err)
	}
	if n := len(f.Mailbox.Sent()); n != 1 {
		t.Errorf("%d sent, want the one of the mailbox's own firm", n)
	}
}
