package review_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/review"
)

// A proposal or a draft with a part missing is refused with something the person can do, and stays
// in the queue.
func TestAnItemThatCannotBeCarriedOutIsRefused(t *testing.T) {
	approve, edit := review.Decision{Action: review.ActionApprove}, review.Decision{Action: review.ActionApprove, Draft: rewrite}
	for name, c := range map[string]struct {
		kind, damage string // an update of the item
		review.Decision
		field, message string
	}{
		"no change":             {review.KindClioChange, "payload = '{}'", approve, "action", "make the change in Clio"},
		"no task in the change": {review.KindClioChange, "payload = payload #- '{proposedChange,createTask}'", approve, "action", "make the change in Clio"},
		"no original task":      {review.KindClioChange, "clio_task_id = null", approve, "action", "make the change in Clio"},
		"no draft in Gmail":     {review.KindDraftCheck, "payload = payload - 'gmailDraftId'", approve, "action", "write the email in Gmail"},
		"no conversation":       {review.KindDraftCheck, "provider_thread_id = null", edit, "draft", "Edit the draft in Gmail instead"},
		"no mailbox":            {review.KindDraftCheck, "integration_id = null", edit, "draft", "Edit the draft in Gmail instead"},
		"no message to answer":  {review.KindDraftCheck, "payload = payload - 'replyToMessageId'", edit, "draft", "Edit the draft in Gmail instead"},
		"no recipient":          {review.KindDraftCheck, "payload = payload - 'draftTo'", edit, "draft", "Edit the draft in Gmail instead"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, morning)
			before := s.text(t, "select md5(i::text) from review_items i where kind = $1", c.kind)
			s.exec(t, "update review_items set "+c.damage+" where kind = $1", c.kind)
			if s.text(t, "select md5(i::text) from review_items i where kind = $1", c.kind) == before {
				t.Fatal("the test did not damage the item")
			}
			id := map[string]string{review.KindClioChange: s.change, review.KindDraftCheck: s.check}[c.kind]
			var wrong *review.InvalidError
			if err := s.decide(id, c.Decision); !errors.As(err, &wrong) || wrong.Field != c.field || !strings.Contains(wrong.Message, c.message) {
				t.Errorf("got %v, want %s: %s", err, c.field, c.message)
			}
			if status, _ := s.item(t, id); status != "pending" || s.count(t, "select count(*) from approvals") != 0 {
				t.Errorf("the item is %s", status)
			}
			// Every message says to reject or to work in Gmail. Rejecting must then be possible.
			s.mustDecide(t, id, review.Decision{Action: review.ActionReject})
			s.WaitForJobs(t)
			if status, _ := s.item(t, id); status != "rejected" {
				t.Errorf("after rejecting: %s", status)
			}
		})
	}
}

func TestExtraFieldsOnADecision(t *testing.T) {
	s := newScene(t, morning)
	for name, c := range map[string]struct {
		id string
		review.Decision
		field string
	}{
		"a text with a rejected draft":   {s.check, review.Decision{Action: review.ActionReject, Draft: rewrite}, "draft"},
		"a text with a Clio change":      {s.change, review.Decision{Action: review.ActionApprove, Draft: rewrite}, "draft"},
		"a text with a reviewed item":    {s.manual, review.Decision{Action: review.ActionReviewed, Draft: rewrite}, "draft"},
		"a matter with a draft":          {s.check, review.Decision{Action: review.ActionApprove, CandidateID: "cand-1"}, "candidateId"},
		"a matter with no match":         {s.match, review.Decision{Action: review.ActionNoMatch, CandidateID: "cand-1"}, "candidateId"},
		"a matter with a reviewed item":  {s.manual, review.Decision{Action: review.ActionReviewed, CandidateID: "cand-1"}, "candidateId"},
		"a matter that is not suggested": {s.match, review.Decision{Action: review.ActionMatch, CandidateID: "CAND-1"}, "candidateId"},
	} {
		var wrong *review.InvalidError
		if err := s.decide(c.id, c.Decision); !errors.As(err, &wrong) || wrong.Field != c.field {
			t.Errorf("%s: %v, want a refusal of %s", name, err, c.field)
		}
	}
	if n := s.count(t, "select count(*) from review_items where status = 'pending'"); n != 4 || s.count(t, "select count(*) from approvals") != 0 {
		t.Errorf("%d items wait, want all 4", n)
	}
}

// The sign-off line and the footer are settings, so an edited text is held against them as they
// are when the person approves.
func TestAnEditedDraftMustEndAsTheFirmsSettingsSay(t *testing.T) {
	const text = "Dear Counsel,\n\nAny news?\n\nRegards,\n"
	for name, c := range map[string]struct {
		signOff, footer, text string
		accepted              bool
	}{
		"no footer is set":              {"Example Law Closing", "", text + "Example Law Closing", true},
		"the text has an old footer":    {"Example Law Closing", "", text + "Example Law Closing\n\n" + footer, false},
		"the new sign-off":              {"Example Law LLP", footer, text + "Example Law LLP\n\n" + footer, true},
		"the old sign-off":              {"Example Law LLP", footer, text + "Example Law Closing\n\n" + footer, false},
		"no sign-off is set":            {"", footer, text + "\n\n" + footer, false},
		"a footer of two lines":         {"Example Law Closing", "One.\nTwo.", text + "Example Law Closing\n\nOne.\nTwo.", true},
		"half of a footer":              {"Example Law Closing", "One.\nTwo.", text + "Example Law Closing\n\nOne.", false},
		"a longer name before sign-off": {"Law Closing", "", text + "Example Law Closing", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScene(t, morning)
			s.exec(t, "update firms set sign_off_line = $1, footer = $2", c.signOff, c.footer)
			err := s.decide(s.check, review.Decision{Action: review.ActionApprove, Draft: c.text})
			s.WaitForJobs(t)
			body := s.Mailbox.Drafts()[0].Body
			if c.accepted && (err != nil || body != c.text) {
				t.Errorf("%v, the draft is %q", err, body)
			}
			var wrong *review.InvalidError
			if !c.accepted && (!errors.As(err, &wrong) || wrong.Field != "draft" || body != draft) {
				t.Errorf("%v, the draft is %q", err, body)
			}
		})
	}
}

// A text field that was cleared or only has space in it is no edit: the draft stays as it is.
func TestAnEmptyTextApprovesTheDraftAsItIs(t *testing.T) {
	s := newScene(t, morning)
	s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: " \r\n "})
	s.WaitForJobs(t)
	if status, _ := s.item(t, s.check); status != "approved" || s.Mailbox.Drafts()[0].Body != draft {
		t.Errorf("%s, draft %q", status, s.Mailbox.Drafts()[0].Body)
	}
	if got := s.text(t, "select summary from audit_events where event_type = 'approval.approved'"); got != "Approved an email draft." {
		t.Errorf("audit record: %s", got)
	}
}

// An edited text is saved with the approval. It is in no audit record, no ledger row and no job.
func TestAnEditedTextStaysOutOfTheRecords(t *testing.T) {
	s := newScene(t, morning)
	s.mustDecide(t, s.check, review.Decision{Action: review.ActionApprove, Draft: rewrite})
	s.WaitForJobs(t)
	if got := s.text(t, "select edited_response from approvals"); got != rewrite {
		t.Errorf("saved with the approval: %q", got)
	}
	if got := s.text(t, "select summary from audit_events where event_type = 'approval.approved'"); got != "Approved an email draft after editing it." {
		t.Errorf("audit record: %s", got)
	}
	all := s.text(t, `select (select string_agg(a::text, ' ') from audit_events a) || (select string_agg(x::text, ' ') from action_executions x)
		|| (select string_agg(j.args::text, ' ') from river.river_job j)`)
	for _, private := range []string{"Could you please", "send the survey", "dana@"} {
		if strings.Contains(all, private) {
			t.Errorf("a record holds %q", private)
		}
	}
}

// The decision and its job are written together or not at all. A decision without a job would look
// carried out for ever.
func TestADecisionWhoseJobCannotBeQueuedIsNotSaved(t *testing.T) {
	s := newScene(t, morning)
	s.ctx = context.Background() // knows no queue
	if err := s.decide(s.change, review.Decision{Action: review.ActionApprove}); err == nil {
		t.Fatal("the decision was accepted")
	}
	status, _ := s.item(t, s.change)
	if status != "pending" || s.count(t, "select count(*) from approvals") != 0 || s.count(t, "select count(*) from audit_events where event_type like 'approval.%'") != 0 {
		t.Errorf("the item is %s", status)
	}
}

func TestAnotherFirmsItemDoesNotExist(t *testing.T) {
	s := newScene(t, morning)
	other := s.DB.Firm(t, "Other Law")
	person := core.User{ID: s.DB.User(t, other, "kim.park@other.example", "administrator"), FirmID: other, Role: core.RoleAdministrator}
	number := int64(s.count(t, "select number from review_items where kind = 'manual'"))
	for _, n := range []int64{number, number + 1000} {
		err := db.WithFirm(s.ctx, s.DB.App, other, func(tx pgx.Tx) error {
			return review.Decide(s.ctx, tx, review.Decision{Number: n, User: person, Action: review.ActionReviewed, Now: morning})
		})
		if !errors.Is(err, review.ErrNotFound) {
			t.Errorf("item %d: %v", n, err)
		}
	}
	if status, _ := s.item(t, s.manual); status != "pending" {
		t.Errorf("the item is %s", status)
	}
}
