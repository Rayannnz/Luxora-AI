package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/core"
)

func (s *Server) startSignIn(r *http.Request) (any, error) {
	var body struct {
		To string `json:"to"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return s.Auth.StartSignIn(body.To)
}

// providerAnswer is what Google or Clio sent the browser back with, and the flow it answers.
type providerAnswer struct {
	Code  string `json:"code"`
	State string `json:"state"`
	Flow  string `json:"flow"`
}

func (s *Server) finishSignIn(r *http.Request) (any, error) {
	var body providerAnswer
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return s.Auth.FinishSignIn(r.Context(), body.Code, body.State, body.Flow)
}

func (s *Server) signOut(r *http.Request) error {
	who := whoFrom(r.Context())
	if who.SessionID == "" {
		return nil // the development login has no session to end
	}
	return s.Auth.SignOut(r.Context(), who)
}

func (s *Server) whoAmI(r *http.Request) (any, error) {
	var a struct {
		ID              string    `json:"id"`
		Name            string    `json:"name"`
		Email           string    `json:"email"`
		Role            core.Role `json:"role"`
		FirmName        string    `json:"firmName"`
		MustConfirmFirm bool      `json:"mustConfirmFirm"`
		AddedBy         string    `json:"addedBy"`
		// AllMailboxes is false for a staff member whom an administrator limited to chosen
		// mailboxes. Their screens then say whose work they show.
		AllMailboxes bool `json:"allMailboxes"`
		// HasPassword is whether they can sign in with a password, and so change it.
		HasPassword bool `json:"hasPassword"`
	}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		a.ID, a.Name, a.Email, a.Role = user.ID, user.Name, user.Email, user.Role
		a.MustConfirmFirm = !whoFrom(ctx).Joined
		// A firm's first administrator was added by whoever runs the installation, with no such event.
		allowed, err := mayUse(ctx, tx, user)
		if err != nil {
			return err
		}
		a.AllMailboxes = allowed.all
		return tx.QueryRow(ctx, `select name, coalesce((select actor_name from audit_events
				where $2 and event_type = 'user.added' and resource_id = $1 order by created_at desc limit 1), ''),
				coalesce((select password_hash is not null from users where id::text = $1), false)
			from firms where id = current_firm()`, user.ID, a.MustConfirmFirm).Scan(&a.FirmName, &a.AddedBy, &a.HasPassword)
	})
	return a, err
}

// errConfirmWithGoogle answers a password session that tries to accept a firm for an address
// whose owner has signed in with Google.
var errConfirmWithGoogle = &apiError{status: http.StatusConflict, code: "confirm_with_google",
	message: "This address has signed in with Google. Sign in with Google to confirm the firm."}

// acceptFirm records that the person agrees to belong to the firm that added them.
//
// A password that an administrator set proves nobody's address: whoever has it can answer here
// (DECISIONS.md 11.7). So an answer from a session that began with a password is marked, and
// the address's owner is asked again at their first sign-in with Google (auth.FinishSignIn).
// Once they have signed in with Google, only a session that began with Google can answer.
func (s *Server) acceptFirm(r *http.Request) error {
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		var joined, proven, withPassword bool
		// The development login has no session, and its user has joined already.
		err := tx.QueryRow(ctx, `select u.joined_at is not null, u.google_subject is not null,
				coalesce((select with_password from sessions where id::text = $2), false)
			from users u where u.id = $1 for update`, user.ID, whoFrom(ctx).SessionID).Scan(&joined, &proven, &withPassword)
		if err != nil || joined {
			return err
		}
		if proven && withPassword {
			return errConfirmWithGoogle
		}
		if _, err := tx.Exec(ctx, "update users set joined_at = $2, joined_with_password = $3 where id = $1",
			user.ID, s.Clock.Now(), withPassword); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "user.joined",
			ResourceType: "user", ResourceID: user.ID, Summary: user.Name + " confirmed that this is their firm."})
	})
}

// errStandIn answers a person who tries to connect or disconnect what the demo or a trial
// replaced. Behind a stand-in there is no account, so one that was disconnected could never be
// connected again.
var errStandIn = &apiError{status: http.StatusConflict, code: "stand_in",
	message: "This installation uses a stand-in for this service, so there is no account to connect. deploy/README.md says how to run it with a real one."}

func (s *Server) startConnect(r *http.Request) (any, error) {
	id, err := uuidIn(r, "id")
	if err != nil {
		return nil, err
	}
	// Sending the person to Google or Clio would connect an account that the program then
	// never uses.
	if s.Config.StandInGmailURL != "" || s.Config.StandInClioURL != "" {
		var provider string
		err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
			return tx.QueryRow(ctx, "select provider from integrations where id = $1", id).Scan(&provider)
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if s.standIn(provider) {
			return nil, errStandIn
		}
	}
	return s.Auth.StartConnect(r.Context(), whoFrom(r.Context()), id)
}

// standIn reports whether the demo or a trial put a stand-in in the place of this service.
func (s *Server) standIn(provider string) bool {
	return (provider == "gmail" && s.Config.StandInGmailURL != "") || (provider == "clio" && s.Config.StandInClioURL != "")
}

func (s *Server) finishConnect(r *http.Request) error {
	var body providerAnswer
	if err := readBody(r, &body); err != nil {
		return err
	}
	return s.Auth.FinishConnect(r.Context(), whoFrom(r.Context()), body.Code, body.State, body.Flow)
}

func (s *Server) addUser(r *http.Request) error {
	var body struct {
		Name  string    `json:"name"`
		Email string    `json:"email"`
		Role  core.Role `json:"role"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	person := auth.NewUser{Name: body.Name, Email: body.Email, Role: body.Role}
	if fields := person.Check(); len(fields) > 0 {
		return invalid(fields)
	}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		id, err := auth.AddUser(ctx, tx, user.FirmID, person)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "user.added",
			ResourceType: "user", ResourceID: id, Summary: fmt.Sprintf("%s was added as %s.", person.Name, person.Role)})
	})
	if errors.Is(err, auth.ErrEmailTaken) {
		// The same words whichever firm has it.
		return invalid(map[string]string{"email": "This address is already in use."})
	}
	return err
}

func (s *Server) removeUser(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		// Two administrators removing each other at once must not both succeed.
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		var name string
		var role core.Role
		var self bool
		var others int
		err := tx.QueryRow(ctx, `select name, role, id = $2, (select count(*) from users where role = 'administrator' and id <> $1)
			from users where id = $1 and role <> 'none'`, id, user.ID).Scan(&name, &role, &self, &others)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if role == core.RoleAdministrator && others == 0 {
			return &apiError{status: http.StatusConflict, code: "last_administrator",
				message: "This is the firm's only administrator. Make someone else an administrator first."}
		}
		if self {
			return &apiError{status: http.StatusConflict, code: "yourself",
				message: "You cannot remove yourself. Ask another administrator."}
		}
		// The row stays: see migrations 0600 and 0610.
		if _, err := tx.Exec(ctx, "update users set role = 'none', removed_at = $2 where id = $1", id, s.Clock.Now()); err != nil {
			return err
		}
		if err := auth.EndSessions(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "user.removed",
			ResourceType: "user", ResourceID: id, Summary: name + " was removed and signed out."})
	})
}
