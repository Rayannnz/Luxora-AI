package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/db"
)

const connectCallback = "/connect/callback"

// gmailScope is the one Gmail permission that covers the product: putting a label on a message
// needs it, and it includes reading, drafts and creating labels. Google has none that allows
// this and blocks sending. What is sent, and when, is a rule of our code (PRD FR-09): only
// drafts.Send sends.
const gmailScope = "https://www.googleapis.com/auth/gmail.modify"

// What an administrator reads under "Access granted".
var (
	gmailAccess = []string{
		"Read messages and threads",
		"Create and update drafts",
		"Create and apply labels",
		"Send a draft that the system wrote, only while automatic sending is switched on for this mailbox",
		"Google includes moving to trash in this permission. The system never does that.",
	}
	clioAccess = []string{
		"Read tasks, matters, contacts and custom fields",
		"Create tasks",
		"Add matter notes",
	}
)

var (
	errNoIntegration = &Refusal{http.StatusNotFound, "not_found", "This record does not exist."}
	errNotGranted    = &Refusal{http.StatusConflict, "access_not_granted",
		"The access was not granted in full. Connect again and leave every permission ticked."}
	errWrongAccount = &Refusal{http.StatusConflict, "wrong_account",
		"That is a different mailbox from the one this connection is for. Choose the same mailbox, or disconnect this one first."}
	errAlreadyConnected = &Refusal{http.StatusConflict, "already_connected",
		"That mailbox belongs to another connection on this page. Connect it there."}
	errClioPermissions = &Refusal{http.StatusConflict, "clio_permissions",
		"Clio refused part of what the product reads. In the Clio application's permissions, allow Tasks (read and write) and Matters, Contacts and Custom Fields (read), then connect Clio again. The server's log names what Clio refused."}
)

// StartConnect begins connecting, or reconnecting, one integration of the person's firm. The
// caller has checked that the person is an administrator.
func (s *Service) StartConnect(ctx context.Context, who Who, integrationID string) (Authorization, error) {
	var provider, region, account string
	err := s.inFirm(ctx, who.FirmID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "select provider, region, coalesce(account_reference, '') from integrations where id = $1", integrationID).
			Scan(&provider, &region, &account)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Authorization{}, errNoIntegration
	}
	if err != nil {
		return Authorization{}, err
	}
	app, err := s.app(provider, region)
	if err != nil {
		return Authorization{}, err
	}
	f := &flow{SessionID: who.SessionID, UserID: who.ID, FirmID: who.FirmID, IntegrationID: integrationID}
	sealed, err := s.sealFlow(f, connectFlow)
	if err != nil {
		return Authorization{}, err
	}
	options := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(f.Verifier)}
	if provider == "gmail" {
		// Google gives a refresh token only for offline access, and only when it asks for consent.
		options = append(options, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent select_account"))
		if account != "" {
			options = append(options, oauth2.SetAuthURLParam("login_hint", account))
		}
	} else {
		// Without this, Clio keeps a person who declines on a page of its own.
		options = append(options, oauth2.SetAuthURLParam("redirect_on_decline", "true"))
	}
	return Authorization{URL: app.AuthCodeURL(f.State, options...), Flow: sealed}, nil
}

func (s *Service) app(provider, region string) (*oauth2.Config, error) {
	if s == nil {
		return nil, ErrOff
	}
	if provider == "gmail" {
		if s.settings.Google.ID == "" {
			return nil, ErrOff
		}
		return s.googleApp(connectCallback, gmailScope), nil
	}
	if s.settings.Clio.ID == "" {
		return nil, ErrOff
	}
	base, err := s.clioBase(region)
	if err != nil {
		return nil, err
	}
	return s.clioApp(base), nil
}

func (s *Service) inFirm(ctx context.Context, firmID string, fn func(tx pgx.Tx) error) error {
	if s == nil {
		return ErrOff
	}
	return db.WithFirm(ctx, s.pool, firmID, fn)
}

// FinishConnect saves the access that Google or Clio gave. The answer must belong to the same
// person in the same session that started it.
func (s *Service) FinishConnect(ctx context.Context, who Who, code, state, sealed string) error {
	if s == nil {
		return ErrOff
	}
	f, err := s.openFlow(sealed, connectFlow, state)
	if err != nil {
		return err
	}
	if f.SessionID != who.SessionID || f.UserID != who.ID || f.FirmID != who.FirmID || f.IntegrationID == "" {
		s.log.Warn("auth: a connection was answered in another session", "user_id", who.ID)
		return ErrExpired
	}
	var provider, region string
	err = s.inFirm(ctx, who.FirmID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "select provider, region from integrations where id = $1", f.IntegrationID).Scan(&provider, &region)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return errNoIntegration
	}
	if err != nil {
		return err
	}
	app, err := s.app(provider, region)
	if err != nil {
		return err
	}
	token, err := s.exchange(ctx, app, code, f.Verifier)
	if err != nil {
		return err
	}
	if token.RefreshToken == "" {
		s.log.Warn("auth: no refresh token was given", "integration_id", f.IntegrationID)
		return errNotGranted
	}
	// Google lets a person untick a permission. It then says so here.
	granted, _ := token.Extra("scope").(string)
	if provider == "gmail" && !slices.Contains(strings.Fields(granted), gmailScope) {
		return errNotGranted
	}
	account, err := s.accountOf(ctx, provider, region, token)
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal
	}
	if err != nil {
		s.log.Warn("auth: the connected account could not be read", "integration_id", f.IntegrationID, "error", err.Error())
		return ErrUnavailable
	}
	return s.saveConnection(ctx, who, provider, f.IntegrationID, account, token)
}

// accountOf asks Gmail or Clio whose access this is.
func (s *Service) accountOf(ctx context.Context, provider, region string, token *oauth2.Token) (string, error) {
	source := oauth2.StaticTokenSource(token)
	if provider == "gmail" {
		mailbox, err := s.openGmail(ctx, source)
		if err != nil {
			return "", err
		}
		profile, err := mailbox.Profile(ctx)
		if err == nil && profile.Address == "" {
			err = errors.New("auth: Gmail gave no address")
		}
		return profile.Address, err
	}
	client, err := s.openClio(region, source)
	if err != nil {
		return "", err
	}
	// Without this a missing permission would show much later, as a failure in the middle of
	// the day's work.
	missing, err := client.MissingPermissions(ctx)
	if err != nil {
		return "", err
	}
	if len(missing) > 0 {
		s.log.Warn("auth: Clio refused part of what the product reads", "refused", strings.Join(missing, ", "))
		return "", errClioPermissions
	}
	account, err := client.Account(ctx)
	if errors.Is(err, clio.ErrForbidden) {
		// The application may not read users. Only the name on the Connections page is lost.
		s.log.Warn("auth: Clio refused to name the connected account, which needs its permission for users")
		return "Clio account", nil
	}
	return account, err
}

func (s *Service) saveConnection(ctx context.Context, who Who, provider, id, account string, token *oauth2.Token) error {
	return s.inFirm(ctx, who.FirmID, func(tx pgx.Tx) error {
		// Two mailboxes connected at once must see each other.
		if _, err := tx.Exec(ctx, "select from firms where id = current_firm() for update"); err != nil {
			return err
		}
		var name, status, before string
		err := tx.QueryRow(ctx, "select name, status, coalesce(account_reference, '') from integrations where id = $1 for update", id).
			Scan(&name, &status, &before)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoIntegration
		}
		if err != nil {
			return err
		}
		access := clioAccess
		// ponytail: a different Clio account is accepted, because any user of the firm may
		// reconnect and Clio's name for the firm can change. Compare account ids if a firm ever
		// has two Clio accounts: our copy of its tasks would mix them.
		if provider == "gmail" {
			access = gmailAccess
			var taken bool
			if err := tx.QueryRow(ctx, `select exists (select from integrations
				where provider = 'gmail' and id <> $1 and lower(account_reference) = lower($2))`, id, account).Scan(&taken); err != nil {
				return err
			}
			if taken {
				return errAlreadyConnected
			}
			if before != "" && !strings.EqualFold(before, account) {
				if status != "not_connected" {
					return errWrongAccount
				}
				// The old mailbox keeps its row: its messages, its history position and its address,
				// by which the rules recognise the firm's old mail. The new one starts its own.
				old := id
				if err := tx.QueryRow(ctx, `
					insert into integrations (firm_id, provider, name, is_default, handles_fields, region)
					select firm_id, provider, name, is_default, handles_fields, region from integrations where id = $1
					returning id::text`, old).Scan(&id); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `update integrations set is_default = false, handles_fields = '{}',
					name = name || ' (' || account_reference || ')', updated_at = now() where id = $1`, old); err != nil {
					return err
				}
				// Whoever was given this mailbox goes on seeing its work under the other account.
				// Sending does not carry over: both switches are off for the new account until an
				// administrator switches them on for it (DECISIONS.md 14.1).
				if _, err := tx.Exec(ctx, `insert into user_mailboxes (firm_id, user_id, integration_id)
					select firm_id, user_id, $2::uuid from user_mailboxes where integration_id = $1`, old, id); err != nil {
					return err
				}
			}
		}
		sealed, err := s.sealTokens(who.FirmID, id, token)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update integrations set status = 'connected', status_note = '', account_reference = $2,
			scopes = $3, credentials_encrypted = $4, updated_at = now() where id = $1`, id, account, access, sealed); err != nil {
			return err
		}
		// The follow-up monitor has looked today without this connection, and its report would
		// say "not connected" until its next look, up to a quarter of an hour later. Forgetting
		// when it last looked makes its next tick look at once.
		if _, err := tx.Exec(ctx, "update daily_runs set checked_at = null where run_date = (select max(run_date) from daily_runs)"); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: who.ID, ActorName: who.Name, Type: "integration.connected",
			ResourceType: "integration", ResourceID: id, Summary: fmt.Sprintf("%s was connected to %s.", name, account)})
	})
}

// Withdraw gives the saved access of an integration back to Google or Clio, and reports whether
// the provider confirmed it. It does not erase the saved tokens: the caller does, whatever the
// result.
//
// Google withdraws everything the account granted this product. Clio withdraws only the access
// token in use and offers no way to withdraw a refresh token, so a person who wants the grant
// itself gone removes the app in Clio.
func (s *Service) Withdraw(ctx context.Context, firmID, integrationID string) bool {
	if s == nil {
		return false
	}
	saved, err := s.loadTokens(ctx, firmID, integrationID)
	if err != nil || saved.token == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	address, value := s.settings.Endpoints.GoogleRevoke, saved.token.RefreshToken
	if saved.provider == "clio" {
		base, err := s.clioBase(saved.region)
		if err != nil {
			return false
		}
		address, value = base+"/oauth/deauthorize", saved.token.AccessToken
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(url.Values{"token": {value}}.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if saved.provider == "clio" {
		req.Header.Set("Authorization", "Bearer "+value)
	}
	res, err := s.http.Do(req)
	if err != nil {
		s.log.Warn("auth: access was not withdrawn", "integration_id", integrationID, "reason", "no answer")
		return false
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		s.log.Warn("auth: access was not withdrawn", "integration_id", integrationID, "status", res.StatusCode)
		return false
	}
	return true
}
