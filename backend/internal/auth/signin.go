package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/db"
)

const signInCallback = "/auth/callback"

var (
	// ErrNotAllowed is the same for every reason, so that it tells a stranger nothing. The log
	// has the reason.
	ErrNotAllowed = &Refusal{http.StatusForbidden, "not_allowed",
		"This Google account has no access. Ask an administrator of your firm to add its address."}
	ErrDestination = &Refusal{http.StatusUnprocessableEntity, "invalid_destination",
		"The page to return to is not a page of this site."}
)

// SignedIn is a new session. Token is the only copy of the session token.
type SignedIn struct {
	Token         string `json:"token"`
	To            string `json:"to"`
	MaxAgeSeconds int    `json:"maxAgeSeconds"`
}

// isLocalPath accepts a path on this site and nothing a browser could read as another site:
// "//host", "/\host", or either with a tab or line break inside, which browsers drop.
func isLocalPath(to string) bool {
	if len(to) > 1000 || !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") ||
		strings.ContainsFunc(to, func(c rune) bool { return c == '\\' || c <= ' ' || c == 0x7f }) {
		return false
	}
	u, err := url.Parse(to)
	// "/.//host" becomes "//host" once something tidies the path.
	return err == nil && u.Scheme == "" && u.Host == "" && !strings.Contains(u.Path, "//")
}

// StartSignIn begins a sign-in that ends on the page to.
func (s *Service) StartSignIn(to string) (Authorization, error) {
	if !s.SignInEnabled() {
		return Authorization{}, ErrOff
	}
	if !isLocalPath(to) {
		return Authorization{}, ErrDestination
	}
	f := &flow{Nonce: rand.Text(), To: to}
	sealed, err := s.sealFlow(f, signInFlow)
	if err != nil {
		return Authorization{}, err
	}
	address := s.googleApp(signInCallback, oidc.ScopeOpenID, "email").AuthCodeURL(f.State,
		oidc.Nonce(f.Nonce), oauth2.S256ChallengeOption(f.Verifier), oauth2.SetAuthURLParam("prompt", "select_account"))
	return Authorization{URL: address, Flow: sealed}, nil
}

// FinishSignIn turns Google's answer into a session.
func (s *Service) FinishSignIn(ctx context.Context, code, state, sealed string) (SignedIn, error) {
	if !s.SignInEnabled() {
		return SignedIn{}, ErrOff
	}
	f, err := s.openFlow(sealed, signInFlow, state)
	if err != nil {
		return SignedIn{}, err
	}
	token, err := s.exchange(ctx, s.googleApp(signInCallback), code, f.Verifier)
	if err != nil {
		return SignedIn{}, err
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := s.verifier.Verify(ctx, raw)
	if err != nil {
		// The error can quote claims of the token, so it is not logged.
		//
		// ponytail: the library has no error of its own for "Google's keys could not be fetched",
		// only these words. TestGooglesKeysCannotBeReached fails if a new version words it
		// differently.
		if strings.Contains(err.Error(), "fetching keys") {
			s.log.Warn("auth: Google's signing keys could not be fetched")
			return SignedIn{}, ErrUnavailable
		}
		s.log.Warn("auth: an identity token was not accepted")
		return SignedIn{}, ErrExpired
	}
	if subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(f.Nonce)) != 1 {
		s.log.Warn("auth: an identity token had another nonce")
		return SignedIn{}, ErrExpired
	}
	var claims struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	if id.Claims(&claims) != nil || !claims.Verified || !isASCII(claims.Email) || id.Subject == "" {
		s.log.Warn("auth: sign-in refused", "reason", "no verified address")
		return SignedIn{}, ErrNotAllowed
	}
	user, found, err := db.FindUserByEmail(ctx, s.pool, claims.Email)
	if err != nil {
		return SignedIn{}, err
	}
	if !found {
		s.log.Warn("auth: sign-in refused", "reason", "unknown address")
		return SignedIn{}, ErrNotAllowed
	}

	var session string
	err = db.WithFirm(ctx, s.pool, user.FirmID, func(tx pgx.Tx) error {
		// One statement ties a first sign-in to the Google account and checks every later one.
		//
		// A firm that was accepted with a password is not accepted by this person: an administrator
		// set that password, and could have answered in their place. They are asked themselves, once.
		tied, err := tx.Exec(ctx, `update users set google_subject = $2, last_sign_in_at = $3,
				joined_at = case when joined_with_password then null else joined_at end, joined_with_password = false
			where id = $1 and role <> 'none' and coalesce(google_subject, $2) = $2`, user.ID, id.Subject, s.clock.Now())
		if err != nil {
			return err
		}
		event := audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "user.signed_in", ResourceType: "user", ResourceID: user.ID,
			Summary: "Signed in with Google."}
		if tied.RowsAffected() == 0 {
			event.ActorID, event.ActorName, event.Type = "", "", "user.sign_in_refused"
			event.Summary = "A sign-in for " + user.Name + " was refused, because it came from a different Google account than before."
		} else if session, err = s.startSession(ctx, tx, user.ID, false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, event)
	})
	if err != nil {
		return SignedIn{}, err
	}
	if session == "" {
		s.log.Warn("auth: sign-in refused", "reason", "another Google account", "user_id", user.ID)
		return SignedIn{}, ErrNotAllowed
	}
	return SignedIn{Token: session, To: f.To, MaxAgeSeconds: int(AbsoluteLimit.Seconds())}, nil
}

// isASCII refuses addresses in which a letter only looks like, or lower-cases to, another one.
func isASCII(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(c rune) bool { return c <= ' ' || c > '~' })
}
