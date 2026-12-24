// Package authfake is a stand-in for the sign-in servers of Google and Clio. It never contacts
// either. One Server is both, and it can also stand in front of gmailfake and cliofake, so that
// their APIs answer only to an access token that is still good.
//
//	providers := authfake.New(clock)
//	providers.Gmail, providers.Clio = world.Mailbox, world.Clio
//	server := httptest.NewServer(providers)
//	service := auth.New(auth.Settings{WebURL: "https://app.example", Google: providers.App(), Clio: providers.App(),
//		Endpoints: providers.Endpoints(server.URL)}, ...)
//
// Consent plays the person at the consent page: it takes the address the product sends the
// browser to and returns where the provider sends it back to. Opening the address in a real
// browser does the same.
//
// It is strict: a wrong client secret, redirect address or PKCE verifier, a used code and an
// unknown refresh token are refused, as RFC 6749 and RFC 7636 say. Clio does not document that
// it checks the verifier, nor which error a withdrawn refresh token gets; this stand-in answers
// as the RFCs do.
package authfake

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/core"
)

const (
	clientID     = "stand-in-client"
	clientSecret = "stand-in-client-secret"
)

// Account is the Google account of the person at the sign-in page.
type Account struct {
	Subject, Email string
	Unverified     bool
}

type grant struct {
	provider, redirect, challenge, nonce, scope string
	offline                                     bool
	account                                     Account
}

// Server is safe for concurrent use. Set its fields before it serves.
type Server struct {
	// Gmail and Clio answer the API requests that carry a good access token.
	Gmail, Clio http.Handler

	clock core.Clock
	key   *rsa.PrivateKey

	mu       sync.Mutex
	person   Account
	scope    string // replaces the scope that was asked for, when not empty
	nonce    string // replaces the nonce, when not empty
	lifetime time.Duration
	broken   bool
	codes    map[string]grant
	access   map[string]string // good access tokens, and the refresh token each belongs to
	refresh  map[string]string // good refresh tokens, and their provider
	issued   []string
	renewals int
}

func New(clock core.Clock) *Server {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &Server{clock: clock, key: key, lifetime: time.Hour,
		codes: map[string]grant{}, access: map[string]string{}, refresh: map[string]string{}}
}

// App is the application this server knows.
func (s *Server) App() auth.App {
	return auth.App{ID: clientID, Secret: core.NewSecret(clientSecret)}
}

// Endpoints are the addresses of the Server when it is served at base.
func (s *Server) Endpoints(base string) auth.Endpoints {
	return auth.Endpoints{GoogleIssuer: "https://google.example", GoogleAuth: base + "/google/auth", GoogleToken: base + "/google/token",
		GoogleKeys: base + "/google/keys", GoogleRevoke: base + "/google/revoke", Gmail: base, Clio: base}
}

func (s *Server) set(change func()) { s.mu.Lock(); defer s.mu.Unlock(); change() }

// SetPerson chooses who is at Google's page from now on.
func (s *Server) SetPerson(a Account) { s.set(func() { s.person = a }) }

// SetScope makes Google grant this scope whatever is asked for. SetNonce does it for the nonce.
func (s *Server) SetScope(scope string) { s.set(func() { s.scope = scope }) }
func (s *Server) SetNonce(nonce string) { s.set(func() { s.nonce = nonce }) }

// SetLifetime is how long access tokens given from now on last. Under a minute, the product
// renews them at every use.
func (s *Server) SetLifetime(d time.Duration) { s.set(func() { s.lifetime = d }) }

// SetBroken makes every request fail with a 500.
func (s *Server) SetBroken(broken bool) { s.set(func() { s.broken = broken }) }

// RevokeAll withdraws every token, as a person can do at Google or in Clio.
func (s *Server) RevokeAll() { s.set(func() { clear(s.access); clear(s.refresh) }) }

// Issued lists every code and token ever given, so a test can look for them where they must not
// be. Renewals counts the renewed access tokens.
func (s *Server) Issued() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{clientSecret}, s.issued...)
}

func (s *Server) Renewals() int { s.mu.Lock(); defer s.mu.Unlock(); return s.renewals }

// Good counts the access and refresh tokens that still work.
func (s *Server) Good() (access, refresh int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.access), len(s.refresh)
}

// Consent opens the consent page at address and agrees. It returns the code and state that the
// provider sends the browser back with.
func (s *Server) Consent(address string) (code, state string, err error) {
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, address, nil))
	back, err := url.Parse(recorder.Header().Get("Location"))
	if err != nil || recorder.Code != http.StatusFound {
		return "", "", fmt.Errorf("authfake: the consent page answered %d: %s", recorder.Code, recorder.Body)
	}
	return back.Query().Get("code"), back.Query().Get("state"), nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	broken := s.broken
	s.mu.Unlock()
	if broken {
		http.Error(w, "broken", http.StatusInternalServerError)
		return
	}
	switch path := r.URL.Path; {
	case path == "/google/auth" && r.Method == http.MethodGet:
		s.consent(w, r, "gmail")
	case path == "/oauth/authorize" && r.Method == http.MethodGet:
		s.consent(w, r, "clio")
	case path == "/google/token" && r.Method == http.MethodPost:
		s.token(w, r, "gmail")
	case path == "/oauth/token" && r.Method == http.MethodPost:
		s.token(w, r, "clio")
	case path == "/google/revoke" && r.Method == http.MethodPost:
		s.googleRevoke(w, r)
	case path == "/oauth/deauthorize" && r.Method == http.MethodPost:
		s.clioDeauthorize(w, r)
	case path == "/google/keys":
		answer(w, http.StatusOK, map[string]any{"keys": []any{map[string]string{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
			"n": encode(s.key.N.Bytes()), "e": encode(big.NewInt(int64(s.key.E)).Bytes())}}})
	case strings.HasPrefix(path, "/gmail/") && s.Gmail != nil:
		s.guarded(w, r, "gmail", s.Gmail)
	case strings.HasPrefix(path, "/api/") && s.Clio != nil:
		s.guarded(w, r, "clio", s.Clio)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) guarded(w http.ResponseWriter, r *http.Request, provider string, api http.Handler) {
	s.mu.Lock()
	refresh, good := s.access[bearer(r)]
	s.mu.Unlock()
	if !good || !strings.HasPrefix(refresh, provider) {
		answer(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"code": 401, "message": "Invalid Credentials"}})
		return
	}
	api.ServeHTTP(w, r)
}

func bearer(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token
}

func (s *Server) consent(w http.ResponseWriter, r *http.Request, provider string) {
	q := r.URL.Query()
	if q.Get("client_id") != clientID || q.Get("response_type") != "code" || q.Get("redirect_uri") == "" || q.Get("state") == "" ||
		q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "the request is not valid", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	code := s.secret("code")
	g := grant{provider: provider, redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"), nonce: q.Get("nonce"),
		scope: q.Get("scope"), account: s.person, offline: provider == "clio" ||
			q.Get("access_type") == "offline" && strings.Contains(q.Get("prompt"), "consent")}
	if s.nonce != "" {
		g.nonce = s.nonce
	}
	if s.scope != "" {
		g.scope = s.scope
	}
	s.codes[code] = g
	http.Redirect(w, r, g.redirect+"?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
}

// secret makes a value that must never be seen again outside the exchange. The lock is held.
func (s *Server) secret(kind string) string {
	value := kind + "-" + rand.Text()
	s.issued = append(s.issued, value)
	return value
}

func (s *Server) token(w http.ResponseWriter, r *http.Request, provider string) {
	refuse := func(status int, code string) { answer(w, status, map[string]string{"error": code}) }
	if r.PostFormValue("client_id") != clientID || r.PostFormValue("client_secret") != clientSecret {
		refuse(http.StatusUnauthorized, "invalid_client")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{"token_type": "Bearer", "expires_in": int(s.lifetime.Seconds())}
	var refresh string
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		code := r.PostFormValue("code")
		g, known := s.codes[code]
		delete(s.codes, code) // also after a wrong verifier: a code gets one try
		challenge := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if !known || g.provider != provider || g.redirect != r.PostFormValue("redirect_uri") || g.challenge != encode(challenge[:]) {
			refuse(http.StatusBadRequest, "invalid_grant")
			return
		}
		refresh = provider + "-none"
		if g.offline {
			refresh = s.secret(provider + "-refresh")
			s.refresh[refresh] = provider
			out["refresh_token"] = refresh
		}
		if provider == "gmail" {
			out["scope"] = g.scope
		}
		if strings.Contains(g.scope, "openid") {
			out["id_token"] = s.identity(g)
		}
	case "refresh_token":
		refresh = r.PostFormValue("refresh_token")
		if s.refresh[refresh] != provider {
			refuse(http.StatusBadRequest, "invalid_grant")
			return
		}
		s.renewals++
	default:
		refuse(http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	access := s.secret(provider + "-access")
	s.access[access] = refresh
	out["access_token"] = access
	answer(w, http.StatusOK, out)
}

// identity is a signed OpenID Connect identity token.
func (s *Server) identity(g grant) string {
	now := s.clock.Now()
	claims, _ := json.Marshal(map[string]any{"iss": "https://google.example", "aud": clientID, "sub": g.account.Subject,
		"email": g.account.Email, "email_verified": !g.account.Unverified, "nonce": g.nonce,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	unsigned := encode([]byte(`{"alg":"RS256","kid":"k1","typ":"JWT"}`)) + "." + encode(claims)
	sum := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return unsigned + "." + encode(signature)
}

// googleRevoke withdraws the refresh token and every access token that came from it.
func (s *Server) googleRevoke(w http.ResponseWriter, r *http.Request) {
	token := r.PostFormValue("token")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refresh[token] != "gmail" {
		answer(w, http.StatusBadRequest, map[string]string{"error": "invalid_token"})
		return
	}
	delete(s.refresh, token)
	for access, refresh := range s.access {
		if refresh == token {
			delete(s.access, access)
		}
	}
	w.WriteHeader(http.StatusOK)
}

// clioDeauthorize withdraws the one access token, as Clio documents, and not the refresh token.
func (s *Server) clioDeauthorize(w http.ResponseWriter, r *http.Request) {
	token := r.PostFormValue("token")
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, good := s.access[token]; !good || bearer(r) != token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	delete(s.access, token)
	w.WriteHeader(http.StatusOK)
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func answer(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
