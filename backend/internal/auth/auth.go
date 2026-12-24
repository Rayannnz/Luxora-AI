// Package auth decides who is using the product and holds a firm's access to Gmail and Clio.
//
//   - session.go   sessions
//   - signin.go    sign-in with Google (OpenID Connect)
//   - connect.go   connecting, reconnecting and withdrawing a Gmail or Clio account
//   - tokens.go    the stored tokens, and the connections that use them
//   - firm.go      setting up a firm with its first administrator
//
// Both flows start with an address at the provider and a "flow": what must be remembered until
// the browser comes back. The flow is encrypted and kept by the web app in a cookie of that
// browser, so an answer that arrives in another browser is refused and the API holds no state.
//
// Tests use the stand-in servers of authfake. Nothing here logs a token, a code or an address.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/secrets"
)

// flowLimit is how long a person has at Google's or Clio's page.
const flowLimit = 10 * time.Minute

// App is an application registered with Google or Clio.
type App struct {
	ID     string
	Secret core.Secret
}

// Settings come from whoever runs the installation. An App without an ID is switched off.
type Settings struct {
	// WebURL is the web app's public address, such as https://app.example.com. Google and Clio
	// send the browser back to it.
	WebURL string
	Google App
	Clio   App
	// Endpoints is for tests. The zero value is the real Google and Clio.
	Endpoints Endpoints
}

// Endpoints are the providers' addresses.
type Endpoints struct {
	GoogleIssuer, GoogleAuth, GoogleToken, GoogleKeys, GoogleRevoke string
	// Gmail and Clio replace the address of the API when they are not empty. Clio's sign-in
	// pages are under the same address as its API.
	Gmail, Clio string
}

// Google publishes these in its discovery document. They are written here so that neither
// starting the program nor renewing a token depends on one more request.
var googleEndpoints = Endpoints{
	GoogleIssuer: "https://accounts.google.com",
	GoogleAuth:   "https://accounts.google.com/o/oauth2/v2/auth",
	GoogleToken:  "https://oauth2.googleapis.com/token",
	GoogleKeys:   "https://www.googleapis.com/oauth2/v3/certs",
	GoogleRevoke: "https://oauth2.googleapis.com/revoke",
}

// SettingsFromEnv reads LUXORA_WEB_URL, LUXORA_GOOGLE_CLIENT_ID, LUXORA_GOOGLE_CLIENT_SECRET,
// LUXORA_CLIO_CLIENT_ID and LUXORA_CLIO_CLIENT_SECRET. With none of them set, everything here
// is switched off. In production the web app's address must be HTTPS.
func SettingsFromEnv(production bool) (Settings, error) {
	app := func(name string) (App, error) {
		id, secret := strings.TrimSpace(os.Getenv(name+"_CLIENT_ID")), strings.TrimSpace(os.Getenv(name+"_CLIENT_SECRET"))
		if (id == "") != (secret == "") {
			return App{}, fmt.Errorf("auth: set both %s_CLIENT_ID and %s_CLIENT_SECRET, or neither", name, name)
		}
		return App{ID: id, Secret: core.NewSecret(secret)}, nil
	}
	google, err1 := app("LUXORA_GOOGLE")
	clioApp, err2 := app("LUXORA_CLIO")
	if err := errors.Join(err1, err2); err != nil {
		return Settings{}, err
	}
	s := Settings{WebURL: strings.TrimRight(strings.TrimSpace(os.Getenv("LUXORA_WEB_URL")), "/"), Google: google, Clio: clioApp}
	if google.ID == "" && clioApp.ID == "" {
		return s, nil
	}
	u, err := url.Parse(s.WebURL)
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || (u.Scheme != "https" && (production || u.Scheme != "http")) {
		return Settings{}, errors.New("auth: LUXORA_WEB_URL must be the web app's address, such as https://app.example.com (HTTPS in production)")
	}
	return s, nil
}

// Service is safe for concurrent use. The program makes one. A nil Service is an installation
// where sign-in and connecting are switched off.
type Service struct {
	settings Settings
	pool     *pgxpool.Pool
	box      *secrets.Box
	clock    core.Clock
	log      *slog.Logger
	http     *http.Client
	verifier *oidc.IDTokenVerifier

	mu          sync.Mutex
	clioClients map[string]clioClient // by firm
}

func New(settings Settings, pool *pgxpool.Pool, box *secrets.Box, clock core.Clock, log *slog.Logger) *Service {
	if settings.Endpoints.GoogleIssuer == "" {
		settings.Endpoints = googleEndpoints
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		// Following a redirect would send a code or a token to whatever address it names.
		return http.ErrUseLastResponse
	}}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), client), settings.Endpoints.GoogleKeys)
	return &Service{settings: settings, pool: pool, box: box, clock: clock, log: log, http: client,
		verifier: oidc.NewVerifier(settings.Endpoints.GoogleIssuer, keys, &oidc.Config{
			ClientID: settings.Google.ID, SupportedSigningAlgs: []string{oidc.RS256}, Now: clock.Now}),
		clioClients: map[string]clioClient{}}
}

// SignInEnabled reports whether people sign in with Google here.
func (s *Service) SignInEnabled() bool { return s != nil && s.settings.Google.ID != "" }

// Refusal is an answer for the person using the web app.
type Refusal struct {
	Status        int // an HTTP status
	Code, Message string
}

func (r *Refusal) Error() string { return "auth: " + r.Code }

var (
	ErrOff = &Refusal{http.StatusConflict, "not_configured",
		"This is not set up on this installation yet. The person who runs it first puts the Google or Clio client's ID and secret into its settings: deploy/README.md says how."}
	ErrExpired = &Refusal{http.StatusBadRequest, "expired",
		"This took too long, was already used, or was started in another browser. Start again."}
	ErrUnavailable = &Refusal{http.StatusServiceUnavailable, "provider_unavailable",
		"The other service could not be reached. Nothing was changed. Try again in a moment."}
)

// Authorization is where to send the browser, and what the web app keeps until it is back.
type Authorization struct {
	URL  string `json:"url"`
	Flow string `json:"flow"`
}

// flow is remembered between the start and the answer.
type flow struct {
	State, Verifier string
	Expires         time.Time
	// Sign-in only.
	Nonce, To string `json:",omitempty"`
	// Connecting only: who started it, in which session, for which integration.
	SessionID, UserID, FirmID, IntegrationID string `json:",omitempty"`
}

const (
	signInFlow  = "flow:sign-in"
	connectFlow = "flow:connect"
)

func (s *Service) sealFlow(f *flow, kind string) (string, error) {
	f.State, f.Verifier, f.Expires = rand.Text(), oauth2.GenerateVerifier(), s.clock.Now().Add(flowLimit)
	plain, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	sealed, err := s.box.Seal(plain, kind)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// openFlow checks an answer against the flow it must belong to.
func (s *Service) openFlow(sealed, kind, state string) (flow, error) {
	var f flow
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		return f, ErrExpired
	}
	plain, err := s.box.Open(raw, kind)
	if err != nil || json.Unmarshal(plain, &f) != nil || f.State == "" || f.Verifier == "" ||
		subtle.ConstantTimeCompare([]byte(state), []byte(f.State)) != 1 || !s.clock.Now().Before(f.Expires) {
		return flow{}, ErrExpired
	}
	return f, nil
}

func (s *Service) googleApp(path string, scopes ...string) *oauth2.Config {
	return &oauth2.Config{ClientID: s.settings.Google.ID, ClientSecret: s.settings.Google.Secret.Reveal(), Scopes: scopes,
		RedirectURL: s.settings.WebURL + path,
		Endpoint: oauth2.Endpoint{AuthURL: s.settings.Endpoints.GoogleAuth, TokenURL: s.settings.Endpoints.GoogleToken,
			AuthStyle: oauth2.AuthStyleInParams}}
}

func (s *Service) clioBase(region string) (string, error) {
	if s.settings.Endpoints.Clio != "" {
		return s.settings.Endpoints.Clio, nil
	}
	return clio.BaseURL(region)
}

func (s *Service) clioApp(base string) *oauth2.Config {
	return &oauth2.Config{ClientID: s.settings.Clio.ID, ClientSecret: s.settings.Clio.Secret.Reveal(),
		RedirectURL: s.settings.WebURL + connectCallback,
		Endpoint: oauth2.Endpoint{AuthURL: base + "/oauth/authorize", TokenURL: base + "/oauth/token",
			AuthStyle: oauth2.AuthStyleInParams}}
}

func (s *Service) withHTTP(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, s.http)
}

// exchange trades the code for tokens. The provider refuses a code that was used before, or that
// was asked for with another verifier.
func (s *Service) exchange(ctx context.Context, app *oauth2.Config, code, verifier string) (*oauth2.Token, error) {
	if code == "" {
		return nil, ErrExpired
	}
	token, err := app.Exchange(s.withHTTP(ctx), code, oauth2.VerifierOption(verifier))
	if err == nil {
		return token, nil
	}
	s.log.Warn("auth: a code was not exchanged", "reason", reason(err))
	var refused *oauth2.RetrieveError
	if errors.As(err, &refused) && refused.ErrorCode == "invalid_grant" {
		return nil, ErrExpired
	}
	return nil, ErrUnavailable
}

var plainCode = regexp.MustCompile(`^[a-z_]{1,40}$`)

// reason describes a failed token request for the log. The error's own text can hold the
// provider's whole answer, or the address of the request.
func reason(err error) string {
	var refused *oauth2.RetrieveError
	if !errors.As(err, &refused) {
		return "no usable answer"
	}
	text := "refused"
	if refused.Response != nil {
		text = fmt.Sprintf("HTTP %d", refused.Response.StatusCode)
	}
	if plainCode.MatchString(refused.ErrorCode) {
		text += " " + refused.ErrorCode
	}
	return text
}
