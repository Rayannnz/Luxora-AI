package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/core"
)

// Sign-in with an email address and a password (DECISIONS.md 11.7). A password is read from the
// body and handed on. It is never logged, recorded or answered.

func (s *Server) signInWithPassword(r *http.Request) (any, error) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		To       string `json:"to"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return s.Auth.SignInWithPassword(r.Context(), body.Email, body.Password, body.To)
}

// setPassword is an administrator giving someone a password: their first, or a new one for a
// forgotten one. It lifts a lock, and signs the person out everywhere.
func (s *Server) setPassword(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if problem := auth.CheckPassword(body.Password); problem != "" {
		return invalid(map[string]string{"password": problem})
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		var name string
		var self bool
		err := tx.QueryRow(ctx, "select name, id = $2 from users where id = $1 and role <> 'none' for update", id, user.ID).Scan(&name, &self)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if err := auth.SetPassword(ctx, tx, id, body.Password); err != nil {
			return err
		}
		summary := user.Name + " set a password for themselves."
		if !self {
			// Whoever was signed in as this person with the old password is out.
			if err := auth.EndSessions(ctx, tx, id); err != nil {
				return err
			}
			summary = "A password was set for " + name + ", who was signed out."
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "user.password_set",
			ResourceType: "user", ResourceID: id, Summary: summary})
	})
}

// changePassword is a person replacing their own password. They prove it is them with the
// current one.
func (s *Server) changePassword(r *http.Request) error {
	var body struct {
		Current  string `json:"current"`
		Password string `json:"password"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if problem := auth.CheckPassword(body.Password); problem != "" {
		return invalid(map[string]string{"password": problem})
	}
	changed := false
	// A wrong current password is counted, so the transaction ends well either way.
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		var err error
		changed, err = auth.ChangePassword(ctx, tx, s.Clock, whoFrom(ctx), body.Current, body.Password)
		return err
	})
	if err == nil && !changed {
		return invalid(map[string]string{"current": "This is not your current password. After 5 wrong passwords it is locked for 15 minutes."})
	}
	return err
}
