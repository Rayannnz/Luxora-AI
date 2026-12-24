package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/gmail"
)

// storedTokens is what is encrypted in integrations.credentials_encrypted.
type storedTokens struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Expiry       time.Time `json:"expiry"`
}

func tokenBinding(firmID, integrationID string) string {
	return "firm:" + firmID + ":integration:" + integrationID + ":tokens"
}

func (s *Service) sealTokens(firmID, integrationID string, t *oauth2.Token) ([]byte, error) {
	plain, err := json.Marshal(storedTokens{t.AccessToken, t.RefreshToken, t.Expiry})
	if err != nil {
		return nil, errors.New("auth: the tokens could not be encoded")
	}
	return s.box.Seal(plain, tokenBinding(firmID, integrationID))
}

func (s *Service) openTokens(firmID, integrationID string, sealed []byte) (*oauth2.Token, error) {
	plain, err := s.box.Open(sealed, tokenBinding(firmID, integrationID))
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	var t storedTokens
	if json.Unmarshal(plain, &t) != nil {
		return nil, errors.New("auth: the saved tokens are unreadable")
	}
	return &oauth2.Token{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, Expiry: t.Expiry}, nil
}

// savedAccess is an integration as saved now. token is nil when none is saved.
type savedAccess struct {
	id, provider, region string
	connected            bool
	updatedAt            time.Time
	token                *oauth2.Token
}

func (s *Service) scanAccess(firmID string, row pgx.Row) (savedAccess, error) {
	var a savedAccess
	var sealed []byte
	err := row.Scan(&a.id, &a.provider, &a.region, &a.connected, &a.updatedAt, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return a, fmt.Errorf("auth: %w", err)
	}
	if sealed != nil {
		a.token, err = s.openTokens(firmID, a.id, sealed)
	}
	return a, err
}

const accessColumns = "select id::text, provider, region, status = 'connected', updated_at, credentials_encrypted from integrations "

func (s *Service) loadTokens(ctx context.Context, firmID, integrationID string) (a savedAccess, err error) {
	err = s.inFirm(ctx, firmID, func(tx pgx.Tx) (err error) {
		a, err = s.scanAccess(firmID, tx.QueryRow(ctx, accessColumns+"where id = $1", integrationID))
		return err
	})
	return a, err
}

// Connectors returns the Gmail and Clio parts of connect.Connectors, backed by the tokens that
// administrators saved by connecting. The program adds the AI part.
func (s *Service) Connectors() connect.Connectors {
	return connect.Connectors{
		Gmail: func(ctx context.Context, firmID, integrationID string) (gmail.Client, error) {
			a, err := s.loadTokens(ctx, firmID, integrationID)
			if err != nil {
				return nil, err
			}
			if a.provider != "gmail" || !a.connected || a.token == nil {
				return nil, connect.ErrNotConnected
			}
			// A nil *Adapter must not become a non-nil Client.
			mailbox, err := s.openGmail(ctx, &savedTokens{s: s, firmID: firmID, id: a.id, token: a.token})
			if err != nil {
				return nil, err
			}
			return mailbox, nil
		},
		Clio: s.firmClio,
	}
}

func (s *Service) openGmail(ctx context.Context, tokens oauth2.TokenSource) (*gmail.Adapter, error) {
	var options []option.ClientOption
	if s.settings.Endpoints.Gmail != "" {
		options = append(options, option.WithEndpoint(s.settings.Endpoints.Gmail))
	}
	return gmail.New(context.WithoutCancel(ctx), tokens, options...)
}

func (s *Service) openClio(region string, tokens oauth2.TokenSource) (*clio.API, error) {
	base, err := s.clioBase(region)
	if err != nil {
		return nil, err
	}
	return clio.New(&http.Client{Timeout: 30 * time.Second, Transport: &oauth2.Transport{Source: tokens}}, base, s.clock)
}

// clioClient is a firm's one Clio client. It serves as long as the integration is the same one
// and nobody disconnected or reconnected it, which both change updated_at. The database says so,
// so a change made through the API also reaches the worker.
type clioClient struct {
	integrationID string
	updatedAt     time.Time
	*clio.API
}

func (s *Service) firmClio(ctx context.Context, firmID string) (clio.Client, error) {
	var a savedAccess
	err := s.inFirm(ctx, firmID, func(tx pgx.Tx) (err error) {
		a, err = s.scanAccess(firmID, tx.QueryRow(ctx, accessColumns+
			"where provider = 'clio' order by status = 'connected' desc, created_at limit 1"))
		return err
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !a.connected || a.token == nil {
		delete(s.clioClients, firmID)
		return nil, connect.ErrNotConnected
	}
	if have, ok := s.clioClients[firmID]; ok && have.integrationID == a.id && have.updatedAt.Equal(a.updatedAt) {
		return have.API, nil
	}
	client, err := s.openClio(a.region, &savedTokens{s: s, firmID: firmID, id: a.id, token: a.token})
	if err != nil {
		return nil, err
	}
	s.clioClients[firmID] = clioClient{a.id, a.updatedAt, client}
	return client, nil
}

// savedTokens gives an adapter the access token of one integration, and renews and saves it when
// it is about to expire.
type savedTokens struct {
	s          *Service
	firmID, id string
	mu         sync.Mutex
	token      *oauth2.Token
}

// usable compares with the real time, not the Clock: the oauth2 package dates tokens by it.
func usable(t *oauth2.Token) bool {
	return t.AccessToken != "" && (t.Expiry.IsZero() || time.Until(t.Expiry) > time.Minute)
}

// errWithdrawn is what the adapters turn into "needs reconnecting".
var errWithdrawn = &oauth2.RetrieveError{ErrorCode: "invalid_grant"}

func (t *savedTokens) Token() (*oauth2.Token, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if usable(t.token) {
		return t.token, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var next *oauth2.Token
	err := t.s.inFirm(ctx, t.firmID, func(tx pgx.Tx) error {
		// The row stays locked while the token is renewed, so that the API and the worker do not
		// both renew it, and a disconnect at the same moment is not undone by the save.
		a, err := t.s.scanAccess(t.firmID, tx.QueryRow(ctx, accessColumns+"where id = $1 for update", t.id))
		if err != nil {
			return err
		}
		if !a.connected || a.token == nil {
			return errWithdrawn
		}
		if next = a.token; usable(next) {
			return nil // renewed elsewhere meanwhile
		}
		app, err := t.s.app(a.provider, a.region)
		if err != nil {
			return err
		}
		// When the answer has no new refresh token, the package keeps the old one.
		next, err = app.TokenSource(t.s.withHTTP(ctx), &oauth2.Token{RefreshToken: a.token.RefreshToken}).Token()
		if err != nil {
			t.s.log.Warn("auth: access was not renewed", "integration_id", t.id, "reason", reason(err))
			return err
		}
		sealed, err := t.s.sealTokens(t.firmID, t.id, next)
		if err != nil {
			return err
		}
		// updated_at stays: it marks a change an administrator made.
		_, err = tx.Exec(ctx, "update integrations set credentials_encrypted = $2 where id = $1", t.id, sealed)
		return err
	})
	if err != nil {
		return nil, err
	}
	t.token = next
	return next, nil
}
