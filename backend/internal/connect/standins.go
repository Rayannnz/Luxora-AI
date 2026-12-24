package connect

import (
	"context"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
)

// NotConnected is what Gmail and Clio answer on an installation that cannot connect an
// account yet.
func NotConnected() Connectors {
	return Connectors{
		Gmail: func(context.Context, string, string) (gmail.Client, error) { return nil, ErrNotConnected },
		Clio:  func(context.Context, string) (clio.Client, error) { return nil, ErrNotConnected },
	}
}

// StandIns points every firm's Gmail, Clio or both at stand-in servers: each address that is
// given replaces that part of c. The demo gives both. A trial gives Clio's only, and keeps the
// real mailboxes of c. It is for development: the program refuses both addresses in production.
func StandIns(ctx context.Context, c Connectors, gmailURL, clioURL string, clock core.Clock) (Connectors, error) {
	if gmailURL != "" {
		mailbox, err := gmail.New(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "stand-in"}), option.WithEndpoint(gmailURL))
		if err != nil {
			return Connectors{}, err
		}
		c.Gmail = func(context.Context, string, string) (gmail.Client, error) { return mailbox, nil }
	}
	if clioURL != "" {
		clioClient, err := clio.New(&http.Client{Timeout: 30 * time.Second}, clioURL, clock)
		if err != nil {
			return Connectors{}, err
		}
		c.Clio = func(context.Context, string) (clio.Client, error) { return clioClient, nil }
	}
	return c, nil
}
