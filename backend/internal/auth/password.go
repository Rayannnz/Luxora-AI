package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
)

// Sign-in with an email address and a password, beside Google (DECISIONS.md 11.7). An administrator
// gives a person their first password; nobody signs up. Nothing here logs, records or returns a
// password, and only bcrypt's hash of it is stored.

const (
	passwordMin = 10
	// bcrypt reads no more than this many bytes.
	passwordMax = 72
	// WrongLimit wrong passwords in a row lock an address for LockFor.
	WrongLimit = 5
	LockFor    = 15 * time.Minute
)

// ErrWrongPassword is the one answer to every sign-in with a password that did not work. An unknown
// address, a person without a password, a wrong password and a locked address look the same, so
// that the answer tells a stranger nothing. The log has the reason.
var ErrWrongPassword = &Refusal{http.StatusForbidden, "wrong_password",
	"The email or the password is not right. After 5 wrong passwords an address is locked for 15 minutes."}

// CheckPassword says what is wrong with a new password, or "".
func CheckPassword(password string) string {
	if len(password) < passwordMin || len(password) > passwordMax {
		return "Use 10 to 72 characters."
	}
	return ""
}

// noPassword is compared when there is nothing to compare with, so that an unknown address takes
// as long to refuse as a known one.
var noPassword = sync.OnceValue(func() []byte {
	hash, _ := bcrypt.GenerateFromPassword([]byte("nobody has this password"), bcrypt.DefaultCost)
	return hash
})

// SetPassword gives a user of the transaction's firm a password and lifts a lock. Check the
// password with CheckPassword first. It changes nothing for a person who was removed.
func SetPassword(ctx context.Context, tx pgx.Tx, userID, password string) error {
	// ponytail: bcrypt at its default cost, which is the lowest that OWASP accepts. Raise the cost,
	// or move to argon2id, when a stolen database is a likelier danger than a slow sign-in.
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	_, err = tx.Exec(ctx, `update users set password_hash = $2, failed_sign_ins = 0, locked_until = null
		where id = $1 and role <> 'none'`, userID, string(hash))
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	return nil
}

// rightPassword reports whether this is the password of a user of the transaction's firm. It
// counts a wrong one, and locks the address at the fifth. It holds the user's row meanwhile, so
// that two tries at once are counted as two. The caller must commit when the password was wrong
// too, or the count is lost.
func rightPassword(ctx context.Context, tx pgx.Tx, clock core.Clock, userID, password string) (bool, error) {
	var name string
	var hash *string
	var failed int
	var locked *time.Time
	err := tx.QueryRow(ctx, `select name, password_hash, failed_sign_ins, locked_until from users
		where id = $1 and role <> 'none' for update`, userID).Scan(&name, &hash, &failed, &locked)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("auth: %w", err)
	}
	now := clock.Now()
	if err != nil || hash == nil || (locked != nil && now.Before(*locked)) {
		// A locked address is not tried at all: that is the lock.
		_ = bcrypt.CompareHashAndPassword(noPassword(), []byte(password))
		return false, nil
	}
	if bcrypt.CompareHashAndPassword([]byte(*hash), []byte(password)) == nil {
		_, err := tx.Exec(ctx, "update users set failed_sign_ins = 0, locked_until = null where id = $1", userID)
		if err != nil {
			return false, fmt.Errorf("auth: %w", err)
		}
		return true, nil
	}
	if failed+1 < WrongLimit {
		if _, err := tx.Exec(ctx, "update users set failed_sign_ins = $2 where id = $1", userID, failed+1); err != nil {
			return false, fmt.Errorf("auth: %w", err)
		}
		return false, nil
	}
	if _, err := tx.Exec(ctx, "update users set failed_sign_ins = 0, locked_until = $2 where id = $1", userID, now.Add(LockFor)); err != nil {
		return false, fmt.Errorf("auth: %w", err)
	}
	return false, audit.Record(ctx, tx, audit.Event{Type: "user.sign_in_refused", ResourceType: "user", ResourceID: userID,
		Summary: "The password of " + name + " is locked for 15 minutes, after 5 wrong passwords in a row."})
}

// SignInWithPassword turns an address and its password into a session that ends on the page to.
func (s *Service) SignInWithPassword(ctx context.Context, email, password, to string) (SignedIn, error) {
	// Sessions are only read where sign-in is on (api.Server.identify).
	if !s.SignInEnabled() {
		return SignedIn{}, ErrOff
	}
	if !isLocalPath(to) {
		return SignedIn{}, ErrDestination
	}
	var user core.User
	found := false
	if isASCII(email) && len(email) <= 320 && len(password) <= passwordMax {
		var err error
		if user, found, err = db.FindUserByEmail(ctx, s.pool, email); err != nil {
			return SignedIn{}, err
		}
	}
	if !found {
		_ = bcrypt.CompareHashAndPassword(noPassword(), []byte(password))
		s.log.Warn("auth: sign-in refused", "reason", "no such address")
		return SignedIn{}, ErrWrongPassword
	}

	var session string
	err := db.WithFirm(ctx, s.pool, user.FirmID, func(tx pgx.Tx) error {
		right, err := rightPassword(ctx, tx, s.clock, user.ID, password)
		if err != nil || !right {
			return err
		}
		if _, err := tx.Exec(ctx, "update users set last_sign_in_at = $2 where id = $1", user.ID, s.clock.Now()); err != nil {
			return fmt.Errorf("auth: %w", err)
		}
		if session, err = s.startSession(ctx, tx, user.ID, true); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "user.signed_in",
			ResourceType: "user", ResourceID: user.ID, Summary: "Signed in with a password."})
	})
	if err != nil {
		return SignedIn{}, err
	}
	if session == "" {
		s.log.Warn("auth: sign-in refused", "reason", "wrong password, none set, or locked", "user_id", user.ID)
		return SignedIn{}, ErrWrongPassword
	}
	return SignedIn{Token: session, To: to, MaxAgeSeconds: int(AbsoluteLimit.Seconds())}, nil
}

// ChangePassword replaces a person's own password and ends their other sessions. It reports false,
// and changes nothing, when current is not their password; that counts as a wrong try, so the
// caller must commit then too. Check next with CheckPassword first.
func ChangePassword(ctx context.Context, tx pgx.Tx, clock core.Clock, who Who, current, next string) (bool, error) {
	right, err := rightPassword(ctx, tx, clock, who.ID, current)
	if err != nil || !right {
		return false, err
	}
	if err := SetPassword(ctx, tx, who.ID, next); err != nil {
		return false, err
	}
	// The development login has no session: the empty id matches none, and all of them end.
	if _, err := tx.Exec(ctx, "delete from sessions where user_id = $1 and id::text <> $2", who.ID, who.SessionID); err != nil {
		return false, fmt.Errorf("auth: %w", err)
	}
	return true, audit.Record(ctx, tx, audit.Event{ActorID: who.ID, ActorName: who.Name, Type: "user.password_changed",
		ResourceType: "user", ResourceID: who.ID, Summary: who.Name + " changed their own password."})
}
