package drafts_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail"
)

// sending is the draft of the fixture, made and ready to be sent.
func (f *fixture) sending(t *testing.T) drafts.Sending {
	t.Helper()
	draft, _, err := f.create()
	if err != nil || draft.ID == "" {
		t.Fatalf("no draft to send: %+v %v", draft, err)
	}
	return drafts.Sending{Type: drafts.Answer, Key: "send-key", DraftID: draft.ID, ReplyTo: f.reply.ReplyTo,
		Body: f.reply.Body, Label: f.reply.Label, Summary: "Sent an answer."}
}

func (f *fixture) send(s drafts.Sending) (string, bool, error) {
	return drafts.Send(context.Background(), f.DB.App, f.mailbox, f.FirmID, s)
}

// ledgerRows counts the ledger's entries of one type and status.
func (f *fixture) ledgerRows(t *testing.T, actionType, status string) int {
	t.Helper()
	var n int
	err := f.DB.Owner.QueryRow(context.Background(),
		"select count(*) from action_executions where action_type = $1 and execution_status = $2", actionType, status).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// PRD FR-09: a draft is sent once, however often the job runs, and the sent message carries
// the label (FR-08).
func TestSendOnce(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	first, already, err := f.send(s)
	if err != nil || already || first == "" {
		t.Fatalf("first: %q %t %v", first, already, err)
	}
	sent := f.Mailbox.Sent()
	if len(sent) != 1 || len(f.Mailbox.Drafts()) != 0 {
		t.Fatalf("%d sent, %d drafts left", len(sent), len(f.Mailbox.Drafts()))
	}
	if sent[0].MessageID != first || sent[0].ThreadID != f.reply.ReplyTo.ThreadID || sent[0].Body != f.reply.Body ||
		len(sent[0].To) != 1 || sent[0].To[0].Email != "pat@other.example" || len(sent[0].Cc) != 0 {
		t.Errorf("sent: %+v", sent[0])
	}
	if !slices.Contains(f.Mailbox.MessageLabels(first), string(core.LabelEmailReplies)) {
		t.Error("the sent message has no label")
	}

	second, already, err := f.send(s)
	if err != nil || !already || second != first || len(f.Mailbox.Sent()) != 1 {
		t.Errorf("second: %q %t %v, %d sent", second, already, err, len(f.Mailbox.Sent()))
	}
	if n := f.ledgerRows(t, drafts.Answer, "succeeded"); n != 1 {
		t.Errorf("%d ledger entries for the sending", n)
	}
	var events int
	if err := f.DB.Owner.QueryRow(context.Background(),
		"select count(*) from audit_events where event_type = $1", drafts.Answer).Scan(&events); err != nil || events != 1 {
		t.Errorf("%d audit records for the sending (%v)", events, err)
	}
}

// What a person touched is theirs: a draft whose text was changed in Gmail is not sent.
func TestAChangedDraftIsNotSent(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	if _, err := f.mailbox.UpdateDraft(context.Background(), s.DraftID, f.reply.ReplyTo, f.reply.To, nil,
		"Dear Pat Example,\n\nNot before Friday, and bring the deed.\n\nRegards,\nExample Law Closing"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
		t.Fatalf("error: %v", err)
	}
	if len(f.Mailbox.Sent()) != 0 || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("%d sent, %d drafts", len(f.Mailbox.Sent()), len(f.Mailbox.Drafts()))
	}
}

// A draft that a person deleted is not sent, and nothing else is sent in its place.
func TestADeletedDraftIsNotSent(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	if err := f.mailbox.DeleteDraft(context.Background(), s.DraftID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNotOurs) {
		t.Fatalf("error: %v", err)
	}
	if len(f.Mailbox.Sent()) != 0 {
		t.Errorf("%d sent", len(f.Mailbox.Sent()))
	}
}

// A draft that a person sent from Gmail is not sent a second time.
func TestADraftAPersonSentIsNotSentAgain(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	if _, err := f.mailbox.SendDraft(context.Background(), s.DraftID); err != nil { // the person, in Gmail
		t.Fatal(err)
	}
	_, already, err := f.send(s)
	if !already && !errors.Is(err, drafts.ErrNotOurs) {
		t.Errorf("already %t, error %v", already, err)
	}
	if len(f.Mailbox.Sent()) != 1 {
		t.Errorf("%d sent", len(f.Mailbox.Sent()))
	}
}

// lostSend is a mailbox whose answer to a sending never arrives, although Gmail sent the draft.
type lostSend struct{ gmail.Client }

func (l lostSend) SendDraft(ctx context.Context, draftID string) (string, error) {
	if _, err := l.Client.SendDraft(ctx, draftID); err != nil {
		return "", err
	}
	return "", errors.New("gmail: the connection was lost")
}

// The worst moment to lose a connection: Gmail has sent, and we do not know. The next attempt
// finds the message in the conversation, sends nothing, and still labels it.
func TestALostAnswerToASendingDoesNotSendTwice(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	real := f.mailbox
	f.mailbox = lostSend{real}
	if _, _, err := f.send(s); err == nil {
		t.Fatal("no error")
	}
	f.mailbox = real
	id, already, err := f.send(s)
	if err != nil || !already || id == "" {
		t.Fatalf("%q %t %v", id, already, err)
	}
	if sent := f.Mailbox.Sent(); len(sent) != 1 || sent[0].MessageID != id {
		t.Fatalf("sent: %+v", sent)
	}
	if !slices.Contains(f.Mailbox.MessageLabels(id), string(core.LabelEmailReplies)) {
		t.Error("the sent message has no label")
	}
}

// PRD FR-08: without the label nothing goes out.
func TestNothingIsSentWithoutTheLabel(t *testing.T) {
	f := setup(t)
	s := f.sending(t)
	f.Mailbox.DeleteLabel(string(core.LabelEmailReplies))
	if _, _, err := f.send(s); !errors.Is(err, drafts.ErrNoLabel) {
		t.Fatalf("error: %v", err)
	}
	if len(f.Mailbox.Sent()) != 0 || len(f.Mailbox.Drafts()) != 1 {
		t.Errorf("%d sent, %d drafts", len(f.Mailbox.Sent()), len(f.Mailbox.Drafts()))
	}
}

func TestASendingMustSayWhatItIs(t *testing.T) {
	f := setup(t)
	whole := f.sending(t)
	for name, change := range map[string]func(*drafts.Sending){
		"type":    func(s *drafts.Sending) { s.Type = "gmail.create_draft" },
		"key":     func(s *drafts.Sending) { s.Key = "" },
		"draft":   func(s *drafts.Sending) { s.DraftID = "" },
		"text":    func(s *drafts.Sending) { s.Body = "" },
		"label":   func(s *drafts.Sending) { s.Label = "" },
		"summary": func(s *drafts.Sending) { s.Summary = "" },
	} {
		s := whole
		change(&s)
		if _, _, err := f.send(s); err == nil {
			t.Errorf("a sending without its %s was accepted", name)
		}
	}
	if len(f.Mailbox.Sent()) != 0 {
		t.Errorf("%d sent", len(f.Mailbox.Sent()))
	}
}

// PRD FR-09 and CLAUDE.md, rule 1: email is sent in one place. The Gmail connector offers
// SendDraft, and this package's Send is its only caller in the product. Whoever adds another
// caller must have a reason that survives this test's failure.
func TestOnlyThisPackageSends(t *testing.T) {
	var callers []string
	err := filepath.WalkDir(filepath.Join("..", ".."), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// A call, not the method's declaration in the connector or in its stand-ins.
		for _, line := range strings.Split(string(source), "\n") {
			if strings.Contains(line, ".SendDraft(") && !strings.HasPrefix(strings.TrimSpace(line), "func ") {
				callers = append(callers, filepath.ToSlash(path))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"../../internal/drafts/drafts.go"}; !slices.Equal(callers, want) {
		t.Errorf("SendDraft is called in %v, want %v", callers, want)
	}
}
