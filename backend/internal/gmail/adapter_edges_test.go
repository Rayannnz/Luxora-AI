package gmail_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
)

func TestOptionsThatContradictEachOther(t *testing.T) {
	client, err := gmail.New(context.Background(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.private"}), option.WithoutAuthentication())
	if err == nil || client != nil || !strings.HasPrefix(err.Error(), "gmail: ") || strings.Contains(err.Error(), "ya29") {
		t.Errorf("got %v, %v", client, err)
	}
}

// The position is read first in a resynchronisation. Without it nothing is reported, or the next
// check would begin at a place nobody knows.
func TestAResynchronisationWithoutAPosition(t *testing.T) {
	client, mailbox := connect(t)
	mailbox.AddThread(gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "One", Text: "Hello."})
	mailbox.FailNext(1, gmailfake.Failure{Method: "getProfile", Status: 401, Reason: "authError"})
	changes, err := client.Recent(context.Background(), now.AddDate(0, 0, -7))
	if !errors.Is(err, gmail.ErrNeedsReconnect) || changes.Position != "" || len(changes.Added) != 0 {
		t.Errorf("got %+v, %v", changes, err)
	}
}

func TestANewConversationThatGmailRefuses(t *testing.T) {
	client, mailbox := connect(t)
	mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.create", Status: 401, Reason: "authError"})
	draft, err := client.CreateDraft(context.Background(), []core.Address{dana}, nil, "Closing", "Hello.")
	if !errors.Is(err, gmail.ErrNeedsReconnect) || draft != (gmail.Draft{}) || len(mailbox.Drafts()) != 0 {
		t.Errorf("got %+v, %v and %d drafts", draft, err, len(mailbox.Drafts()))
	}
}

// drafts.Send compares a draft with what the system wrote before it sends. One that cannot be
// read must not pass for an empty one.
func TestADraftThatCannotBeRead(t *testing.T) {
	for name, c := range map[string]struct {
		body    string
		missing bool
	}{
		"without its message":        {`{"id":"d1"}`, true},
		"with a body that is broken": {`{"id":"d1","message":{"id":"m1","payload":{"mimeType":"text/plain","body":{"data":"***"}}}}`, false},
	} {
		client := answering(t, func(w http.ResponseWriter, _ *http.Request) { answerJSON(w, 200, c.body) })
		message, err := client.Draft(context.Background(), "d1")
		if err == nil || errors.Is(err, gmail.ErrNotFound) != c.missing || message.ID != "" {
			t.Errorf("%s: %+v, %v", name, message, err)
		}
	}
}

// What a person can do in Gmail in the moment before a request arrives there: delete the conversation
// that is being answered, or take the recipients off the draft that is being sent.
func TestWhatIsGoneWhenTheRequestArrives(t *testing.T) {
	client, mailbox := connect(t)
	ctx := t.Context()
	thread := mailbox.AddThread(gmailfake.Message{From: dana, Subject: "Keys", Text: "When?"})
	message := must[core.Thread](t)(client.Thread(ctx, thread)).Messages[0]

	elsewhere := message
	elsewhere.ThreadID = "deleted"
	if draft, err := client.CreateReplyDraft(ctx, elsewhere, []core.Address{dana}, nil, "Tomorrow."); !errors.Is(err, gmail.ErrNotFound) || draft.ID != "" {
		t.Errorf("an answer in a conversation that is gone: %+v, %v", draft, err)
	}
	equal(t, "drafts", len(mailbox.Drafts()), 0)

	draft := must[gmail.Draft](t)(client.CreateReplyDraft(ctx, message, []core.Address{dana}, nil, "Tomorrow."))
	mailbox.ChangeDraft(draft.ID, map[string]string{"To": ""})
	if id, err := client.SendDraft(ctx, draft.ID); !errors.Is(err, gmail.ErrRefused) || id != "" {
		t.Errorf("a draft to nobody: %q, %v", id, err)
	}
	equal(t, "sent", len(mailbox.Sent()), 0)
	equal(t, "drafts left", len(mailbox.Drafts()), 1)
}
