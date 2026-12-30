package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
)

const (
	// IdleLimit ends a session nobody used for this long. It is shorter than the night between
	// two working days, so everyone signs in again each morning.
	IdleLimit = 12 * time.Hour
	// AbsoluteLimit ends every session, however much it is used.
	AbsoluteLimit = 7 * 24 * time.Hour
)

const tokenBytes = 32

// hashToken is what is stored. The token is random, so a plain hash cannot be guessed back.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// startSession adds a session for a user of the transaction's firm and returns its token.
// withPassword marks a session that began with a password: it proves nobody's address, so it
// cannot accept a firm for someone who has signed in with Google (api.acceptFirm).
func (s *Service) startSession(ctx context.Context, tx pgx.Tx, userID string, withPassword bool) (string, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}
	token, now := base64.RawURLEncoding.EncodeToString(raw), s.clock.Now()
	if _, err := tx.Exec(ctx, "delete from sessions where user_id = $1 and (expires_at <= $2 or last_seen_at <= $3)",
		userID, now, now.Add(-IdleLimit)); err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}
	_, err := tx.Exec(ctx, `insert into sessions (firm_id, user_id, token_hash, created_at, last_seen_at, expires_at, with_password)
		values (current_firm(), $1, $2, $3, $3, $4, $5)`, userID, hashToken(token), now, now.Add(AbsoluteLimit), withPassword)
	if err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}
	return token, nil
}

// Who is the person behind a request. SessionID is empty for the development login.
type Who struct {
	core.User
	SessionID string
	// Joined is false until the person has accepted the firm that added them. Until then a session
	// may only say who it is, accept, or sign out.
	Joined bool
}

// UseSession finds the user of a session token. found is false when the token is unknown or its
// session is over.
func (s *Service) UseSession(ctx context.Context, token string) (who Who, found bool, err error) {
	if len(token) != base64.RawURLEncoding.EncodedLen(tokenBytes) {
		return Who{}, false, nil
	}
	err = s.pool.QueryRow(ctx, `select session_id::text, user_id::text, firm_id::text, email, name, role, joined
		from auth_use_session($1, $2, $3)`, hashToken(token), s.clock.Now(), int(IdleLimit.Seconds())).
		Scan(&who.SessionID, &who.ID, &who.FirmID, &who.Email, &who.Name, &who.Role, &who.Joined)
	if errors.Is(err, pgx.ErrNoRows) {
		return Who{}, false, nil
	}
	if err != nil {
		return Who{}, false, fmt.Errorf("auth: %w", err)
	}
	return who, true, nil
}

// SignOut ends one session.
func (s *Service) SignOut(ctx context.Context, who Who) error {
	return db.WithFirm(ctx, s.pool, who.FirmID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "delete from sessions where id = $1", who.SessionID)
		return err
	})
}

// EndSessions signs a user of the transaction's firm out everywhere.
func EndSessions(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, "delete from sessions where user_id = $1", userID)
	return err
}
