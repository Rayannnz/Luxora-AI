package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/review"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

type messageAnswer struct {
	ID       string    `json:"id"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	SentAt   time.Time `json:"sentAt"`
	Body     string    `json:"body"`
	FromFirm bool      `json:"fromFirm"`
}

type candidateAnswer struct {
	ID         string  `json:"id"`
	Matter     string  `json:"matter"`
	Task       string  `json:"task"`
	Confidence float64 `json:"confidence"`
	Evidence   string  `json:"evidence"`
}

type changeAnswer struct {
	Summary string           `json:"summary"`
	Fields  []core.NameValue `json:"fields"`
	Note    string           `json:"note"`
}

type itemAnswer struct {
	ID                 string                `json:"id"`
	Kind               string                `json:"kind"`
	Title              string                `json:"title"`
	Matter             *string               `json:"matter"`
	Person             *string               `json:"person"`
	Reason             string                `json:"reason"`
	Task               *string               `json:"task"`
	DueStatus          *string               `json:"dueStatus"`
	Label              *string               `json:"label"`
	CreatedAt          time.Time             `json:"createdAt"`
	Confidence         *float64              `json:"confidence"`
	InstructionVersion *string               `json:"instructionVersion"`
	Model              *string               `json:"model"`
	Thread             []messageAnswer       `json:"thread"`
	CustomFields       []core.ReviewField    `json:"customFields"`
	Evidence           []core.ReviewEvidence `json:"evidence"`
	Candidates         []candidateAnswer     `json:"candidates"`
	Draft              *string               `json:"draft"`
	ProposedChange     *changeAnswer         `json:"proposedChange"`
	// ApprovalSends is true when approving the item sends its draft as an email, because the
	// firm's administrator switched the sending of answers on. The screen says so before a
	// person approves.
	ApprovalSends bool `json:"approvalSends"`

	mailboxID, threadID string
}

// loadItems reads review items. condition follows "where" and is written by this file only.
func loadItems(ctx context.Context, tx pgx.Tx, condition string, args ...any) ([]itemAnswer, error) {
	rows, err := tx.Query(ctx, `
		select number, kind, title, reason, person, due_status, gmail_label, created_at, confidence::float8,
		       instruction_version, model_identifier, coalesce(integration_id::text, ''), coalesce(provider_thread_id, ''), payload,
		       kind = 'draft_check' and coalesce(payload ->> 'gmailDraftId', '') <> ''
		         and (select send_answers from firms where id = current_firm())
		from review_items where `+condition+` order by created_at desc, number desc`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (itemAnswer, error) {
		var a itemAnswer
		var number int64
		var version *int
		var raw []byte
		err := row.Scan(&number, &a.Kind, &a.Title, &a.Reason, &a.Person, &a.DueStatus, &a.Label, &a.CreatedAt, &a.Confidence,
			&version, &a.Model, &a.mailboxID, &a.threadID, &raw, &a.ApprovalSends)
		if err != nil {
			return a, err
		}
		var p core.ReviewPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return a, fmt.Errorf("api: review item %d has an unreadable payload", number)
		}
		a.ID, a.CreatedAt = fmt.Sprintf("R-%d", number), a.CreatedAt.UTC()
		if version != nil {
			a.InstructionVersion = optional(fmt.Sprintf("v%d", *version))
		}
		a.Matter, a.Task, a.Draft = optional(p.MatterLabel), optional(p.TaskName), optional(p.Draft)
		a.Thread = []messageAnswer{}
		a.CustomFields = append([]core.ReviewField{}, p.CustomFields...)
		a.Evidence = append([]core.ReviewEvidence{}, p.Evidence...)
		a.Candidates = []candidateAnswer{}
		for _, c := range p.Candidates {
			a.Candidates = append(a.Candidates, candidateAnswer{c.ID, c.Matter, c.Task, c.Confidence, c.Evidence})
		}
		if c := p.ProposedChange; c != nil {
			a.ProposedChange = &changeAnswer{c.Summary, append([]core.NameValue{}, c.Fields...), c.Note}
		}
		return a, nil
	})
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *Server) reviewItems(r *http.Request) (any, error) {
	out := []itemAnswer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		found, err := loadItems(ctx, tx, "status = 'pending'")
		out = append(out, found...)
		return err
	})
	return out, err
}

// reviewItem answers one item with its conversation, read from Gmail now. When Gmail cannot be
// read the whole answer is a 503: an item without its conversation would look like an item that
// never had one, and a person would decide without knowing what they were not shown.
func (s *Server) reviewItem(r *http.Request) (any, error) {
	number, err := numberIn(r, "id", "R-")
	if err != nil {
		return nil, err
	}
	var item itemAnswer
	var firm core.Firm
	var firmAddresses []string
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		found, err := loadItems(ctx, tx, "number = $1", number)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return errNotFound
		}
		item = found[0]
		if firm, err = db.LoadFirm(ctx, tx); err != nil {
			return err
		}
		firmAddresses, err = store.FirmAddresses(ctx, tx)
		return err
	})
	if err != nil || item.mailboxID == "" || item.threadID == "" {
		return item, err
	}

	thread, err := s.readThread(r.Context(), firm.ID, item.mailboxID, item.threadID)
	if errors.Is(err, gmail.ErrNotFound) {
		item.Evidence = append(item.Evidence, core.ReviewEvidence{Source: "Gmail", Reference: item.threadID,
			Description: "This conversation is no longer in the mailbox."})
		return item, nil
	}
	if err != nil {
		s.Log.Warn("a conversation could not be read", "review_item", item.ID, "error", err.Error())
		return nil, gmailUnavailable(err, "the conversation cannot be shown")
	}
	location, err := firm.Location()
	if err != nil {
		return nil, err
	}
	doubtful := false
	for _, m := range thread.Messages {
		if m.IsDraft {
			continue // not part of what was said; the item shows its own draft
		}
		fromFirm := sentByFirm(firm, location, firmAddresses, m)
		doubtful = doubtful || !fromFirm && (!m.SenderAuthenticated || m.BodyUncertain)
		var to []string
		for _, a := range append(append([]core.Address{}, m.To...), m.Cc...) {
			to = append(to, a.Email)
		}
		item.Thread = append(item.Thread, messageAnswer{
			ID: m.ID, From: m.From.Email, To: strings.Join(to, ", "), SentAt: m.SentAt.UTC(), Body: m.Body, FromFirm: fromFirm,
		})
	}
	if doubtful {
		item.Evidence = append(item.Evidence, core.ReviewEvidence{Source: "Gmail", Reference: item.threadID,
			Description: "The sender or the full text of a message in this conversation could not be verified. Check it in Gmail before you decide."})
	}
	return item, nil
}

func (s *Server) readThread(ctx context.Context, firmID, mailboxID, threadID string) (core.Thread, error) {
	client, err := s.Connectors.Gmail(ctx, firmID, mailboxID)
	if err != nil {
		return core.Thread{}, err
	}
	return client.Thread(ctx, threadID)
}

// gmailUnavailable is the 503 for a mailbox that cannot be used now.
func gmailUnavailable(err error, consequence string) error {
	message := "Gmail could not be reached, so " + consequence + ". Try again in a moment."
	if errors.Is(err, gmail.ErrNeedsReconnect) || errors.Is(err, connect.ErrNotConnected) {
		message = "The Gmail mailbox is not connected, so " + consequence + ". An administrator can connect it on the Connections page."
	}
	return &apiError{status: http.StatusServiceUnavailable, code: "gmail_unavailable", message: message}
}

// sentByFirm asks the rules package who sent one message. Its test of a sender is reached
// through CheckEngagement, which with nothing but this message, on the day it was sent, finds
// engagement exactly when the message is proven to be the firm's.
func sentByFirm(firm core.Firm, location *time.Location, firmAddresses []string, m core.Message) bool {
	return rules.SentByFirm(m, firmAddresses)
}

func (s *Server) decide(r *http.Request) error {
	number, err := numberIn(r, "id", "R-")
	if err != nil {
		return err
	}
	var body struct {
		Action      string `json:"action"`
		Draft       string `json:"draft"`
		CandidateID string `json:"candidateId"`
		// Sends says that the screen told the person that approving sends the email: the
		// item's approvalSends as the screen had it.
		Sends bool `json:"sends"`
		// SeenMessageID is the id of the newest message of the conversation that the screen
		// showed when the person decided. An approval that sends needs it.
		SeenMessageID string `json:"seenMessageId"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		return review.Decide(ctx, tx, review.Decision{
			Number: number, User: user, Action: body.Action, Draft: body.Draft, CandidateID: body.CandidateID,
			Sends: body.Sends, SeenMessageID: body.SeenMessageID, Now: s.Clock.Now(),
		})
	})
	var wrong *review.InvalidError
	switch {
	case errors.Is(err, review.ErrNotFound):
		return errNotFound
	case errors.Is(err, review.ErrAlreadyDecided):
		return &apiError{status: http.StatusConflict, code: "already_decided", message: "This item was already decided."}
	case errors.As(err, &wrong):
		return &apiError{http.StatusUnprocessableEntity, "invalid", wrong.Message, map[string]string{wrong.Field: wrong.Message}}
	}
	return err
}
