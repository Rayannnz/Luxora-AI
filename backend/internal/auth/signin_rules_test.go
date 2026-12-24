package auth_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/auth/authfake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/testkit"
)

// through puts a handler between the product and the providers' stand-ins, for answers that the
// stand-ins never give, and returns a service that talks to it. Call next to pass a request on.
func (w *world) through(t *testing.T, handle func(rw http.ResponseWriter, r *http.Request, next http.Handler)) *auth.Service {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { handle(rw, r, w.providers) }))
	t.Cleanup(server.Close)
	settings := w.settings
	settings.Endpoints = w.providers.Endpoints(server.URL)
	return auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger)
}

func reply(rw http.ResponseWriter, status int, value any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(value)
}

func query(t *testing.T, address string) url.Values {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func segment(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// identityToken signs claims as Google does. A nil key leaves the token unsigned.
func identityToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	if key == nil {
		return segment([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + segment(payload) + "."
	}
	unsigned := segment([]byte(`{"alg":"RS256","kid":"g1","typ":"JWT"}`)) + "." + segment(payload)
	sum := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return unsigned + "." + segment(signature)
}

// Google's word about who signed in counts only when Google signed it, for this product, now.
func TestAnIdentityThatGoogleDidNotGiveIsRefused(t *testing.T) {
	w := newWorld(t)
	google, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var token string // what the token endpoint gives next
	service := w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		switch r.URL.Path {
		case "/google/keys":
			reply(rw, 200, map[string]any{"keys": []any{map[string]string{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "g1",
				"n": segment(google.N.Bytes()), "e": segment(big.NewInt(int64(google.E)).Bytes())}}})
		case "/google/token":
			reply(rw, 200, map[string]any{"access_token": "access-x", "token_type": "Bearer", "expires_in": 3600, "id_token": token})
		default:
			next.ServeHTTP(rw, r)
		}
	})
	now := w.Clock.Now()
	sessions := func() string { return w.one(t, "select count(*)::text from sessions") }
	try := func(make func(claims map[string]any) string) error {
		t.Helper()
		start, err := service.StartSignIn("/")
		if err != nil {
			t.Fatal(err)
		}
		asked := query(t, start.URL)
		token = make(map[string]any{"iss": "https://google.example", "aud": asked.Get("client_id"), "sub": "g-alex",
			"email": testkit.AdminEmail, "email_verified": true, "nonce": asked.Get("nonce"),
			"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(time.Hour).Unix()})
		_, err = service.FinishSignIn(ctx, "code-x", asked.Get("state"), start.Flow)
		return err
	}
	signed := func(key *rsa.PrivateKey, changes map[string]any) func(map[string]any) string {
		return func(claims map[string]any) string { maps.Copy(claims, changes); return identityToken(t, key, claims) }
	}

	for name, make := range map[string]func(map[string]any) string{
		"signed by someone else":   signed(stranger, nil),
		"not signed":               signed(nil, nil),
		"made for another product": signed(google, map[string]any{"aud": "another-client"}),
		"made by another service":  signed(google, map[string]any{"iss": "https://elsewhere.example"}),
		"out of date":              signed(google, map[string]any{"exp": now.Add(-time.Minute).Unix()}),
		"with no nonce":            signed(google, map[string]any{"nonce": ""}),
		"no identity token at all": func(map[string]any) string { return "" },
		"changed after it was signed": func(c map[string]any) string {
			honest := strings.Split(identityToken(t, google, c), ".")
			c["email"] = testkit.StaffEmail
			changed := strings.Split(identityToken(t, google, c), ".")
			return honest[0] + "." + changed[1] + "." + honest[2]
		},
	} {
		t.Run(name, func(t *testing.T) {
			wantCode(t, name, try(make), "expired")
			if n := sessions(); n != "0" {
				t.Errorf("%s sessions were started", n)
			}
		})
	}
	wantCode(t, "no Google account id", try(signed(google, map[string]any{"sub": ""})), "not_allowed")
	// The same token without the fault is accepted, so each refusal above is for its own reason.
	if err := try(signed(google, nil)); err != nil || sessions() != "1" {
		t.Errorf("an honest token: %v, %s sessions", err, sessions())
	}
	if log := w.log.String(); strings.Contains(log, testkit.AdminEmail) || strings.Contains(log, "g-alex") {
		t.Error("the log names the person")
	}
}

// The person has ten minutes at Google's page.
func TestAnAnswerJustInTime(t *testing.T) {
	w := newWorld(t)
	start, err := w.StartSignIn("/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	code, state, err := w.providers.Consent(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	w.Clock.Advance(10*time.Minute - time.Second)
	if in, err := w.FinishSignIn(ctx, code, state, start.Flow); err != nil || in.To != "/dashboard" {
		t.Errorf("one second before the limit: %v, to %q", err, in.To)
	}

	who, _ := w.mustSignIn(t)
	connecting, err := w.StartConnect(ctx, who, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	code, state, err = w.providers.Consent(connecting.URL)
	if err != nil {
		t.Fatal(err)
	}
	before := w.one(t, integration, w.MailboxID)
	w.Clock.Advance(10 * time.Minute)
	wantCode(t, "a connection at the limit", w.FinishConnect(ctx, who, code, state, connecting.Flow), "expired")
	if after := w.one(t, integration, w.MailboxID); after != before {
		t.Errorf("changed from %s to %s", before, after)
	}
}

// The audit log says who signed in, and that someone was turned away, without calling the
// stranger by the user's name.
func TestSignInsAreInTheAuditLog(t *testing.T) {
	w := newWorld(t)
	w.mustSignIn(t)
	w.providers.SetPerson(authfake.Account{Subject: "g-stranger", Email: testkit.AdminEmail})
	_, err := w.signIn(t)
	wantCode(t, "another Google account", err, "not_allowed")

	const events = `select coalesce(string_agg(concat_ws('|', event_type, actor_id = $1, actor_name, resource_id = $1::text), ', ' order by event_type), '')
		from audit_events where firm_id = $2`
	name := w.one(t, "select name from users where id = $1", w.AdminID)
	if got, want := w.one(t, events, w.AdminID, w.FirmID), "user.signed_in|t|"+name+"|t, user.sign_in_refused|System|t"; got != want {
		t.Errorf("audit log: %s\nwant %s", got, want)
	}
	if got := w.one(t, "select google_subject from users where id = $1", w.AdminID); got != "g-alex" {
		t.Errorf("the user now belongs to the Google account %s", got)
	}
}

// Both providers are asked for as little as the product needs, and signing in is not connecting.
func TestWhatThePersonIsAskedFor(t *testing.T) {
	w := newWorld(t)
	who, _ := w.mustSignIn(t)
	if n := w.one(t, "select count(*)::text from integrations where credentials_encrypted is not null"); n != "0" {
		t.Errorf("signing in saved access to %s accounts", n)
	}
	signIn, err := w.StartSignIn("/")
	if err != nil {
		t.Fatal(err)
	}
	if q := query(t, signIn.URL); q.Get("scope") != "openid email" || q.Get("access_type") != "" {
		t.Errorf("signing in asks for %q, access %q", q.Get("scope"), q.Get("access_type"))
	}
	mailbox, err := w.StartConnect(ctx, who, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	q := query(t, mailbox.URL)
	if q.Get("scope") != "https://www.googleapis.com/auth/gmail.modify" || q.Get("login_hint") != testkit.MailboxAddress ||
		q.Get("redirect_uri") != "https://app.example/connect/callback" {
		t.Errorf("connecting a mailbox asks for %v", q)
	}
	office, err := w.StartConnect(ctx, who, w.ClioID)
	if err != nil {
		t.Fatal(err)
	}
	// Without it a person who declines stays on a page of Clio's.
	if q := query(t, office.URL); q.Get("redirect_on_decline") != "true" || q.Get("redirect_uri") != "https://app.example/connect/callback" {
		t.Errorf("connecting Clio asks for %v", q)
	}
}

// With nothing replaced, the browser goes to the real Google and to the Clio of the firm's
// region. Starting makes no request, so no test reaches either.
func TestTheRealAddresses(t *testing.T) {
	w := newWorld(t)
	settings := w.settings
	settings.Endpoints = auth.Endpoints{}
	real := auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger)
	who := auth.Who{User: core.User{ID: w.AdminID, FirmID: w.FirmID}}
	starts := func(id, want string) {
		t.Helper()
		start, err := real.StartConnect(ctx, who, id)
		if err != nil || !strings.HasPrefix(start.URL, want+"?") {
			t.Errorf("sent to %.60s, %v; want %s", start.URL, err, want)
		}
	}
	if start, err := real.StartSignIn("/"); err != nil || !strings.HasPrefix(start.URL, "https://accounts.google.com/o/oauth2/v2/auth?") {
		t.Errorf("sign-in: %.60s, %v", start.URL, err)
	}
	starts(w.MailboxID, "https://accounts.google.com/o/oauth2/v2/auth")
	for region, host := range map[string]string{"us": "app.clio.com", "eu": "eu.app.clio.com", "ca": "ca.app.clio.com", "au": "au.app.clio.com"} {
		w.exec(t, "update integrations set region = $2 where id = $1", w.ClioID, region)
		starts(w.ClioID, "https://"+host+"/oauth/authorize")
	}
}

// An installation may have only one of the two clients. The other service then says so, and
// does not send the person to a page that cannot work.
func TestOnlyOneProviderIsSetUp(t *testing.T) {
	w := newWorld(t)
	who := auth.Who{User: core.User{ID: w.AdminID, FirmID: w.FirmID}}
	for _, c := range []struct {
		name     string
		change   func(*auth.Settings)
		on, off  string
		signInOn bool
	}{
		{"Google only", func(s *auth.Settings) { s.Clio = auth.App{} }, w.MailboxID, w.ClioID, true},
		{"Clio only", func(s *auth.Settings) { s.Google = auth.App{} }, w.ClioID, w.MailboxID, false},
	} {
		settings := w.settings
		c.change(&settings)
		service := auth.New(settings, w.DB.App, w.Box, w.Clock, w.logger)
		if _, err := service.StartConnect(ctx, who, c.on); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		_, err := service.StartConnect(ctx, who, c.off)
		wantCode(t, c.name, err, "not_configured")
		if service.SignInEnabled() != c.signInOn {
			t.Errorf("%s: sign-in on: %t", c.name, service.SignInEnabled())
		}
	}
}

// What Google says when it refuses can hold anything. The person gets our words, the log gets a
// status and, only when it is a plain one, the code.
func TestARefusedExchange(t *testing.T) {
	w := newWorld(t)
	var status int
	var answer map[string]string
	service := w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if r.URL.Path == "/google/token" {
			reply(rw, status, answer)
			return
		}
		next.ServeHTTP(rw, r)
	})
	for _, c := range []struct {
		name   string
		status int
		code   string
		want   string
		logged string
	}{
		{"the code is not good", 400, "invalid_grant", "expired", "HTTP 400 invalid_grant"},
		{"our secret is wrong", 401, "invalid_client", "provider_unavailable", "HTTP 401 invalid_client"},
		{"Google is down", 503, "", "provider_unavailable", "HTTP 503"},
		{"a code that is not a code", 400, "PRIVATE dana@example.com", "provider_unavailable", "HTTP 400"},
	} {
		status, answer = c.status, map[string]string{"error": c.code, "error_description": "PRIVATE words"}
		start, err := service.StartSignIn("/")
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.FinishSignIn(ctx, "code-x", stateOf(start.URL), start.Flow)
		wantCode(t, c.name, err, c.want)
		if !strings.Contains(w.log.String(), c.logged) {
			t.Errorf("%s: the log has no %q", c.name, c.logged)
		}
	}
	if strings.Contains(w.log.String(), "PRIVATE") {
		t.Error("the log repeats Google's words")
	}
}

// A redirect would carry the code and our secret to whatever address it names (SECURITY.md,
// section 8).
func TestACodeIsNotSentToARedirectsTarget(t *testing.T) {
	w := newWorld(t)
	reached := make(chan string, 9)
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { reached <- r.URL.Path }))
	t.Cleanup(elsewhere.Close)
	redirecting := false
	service := w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if redirecting {
			http.Redirect(rw, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
			return
		}
		next.ServeHTTP(rw, r)
	})
	who, _ := w.mustSignIn(t)
	if err := w.connect(t, who, w.MailboxID); err != nil {
		t.Fatal(err)
	}

	redirecting = true
	start, _ := service.StartSignIn("/")
	_, err := service.FinishSignIn(ctx, "code-x", stateOf(start.URL), start.Flow)
	wantCode(t, "a redirect", err, "provider_unavailable")
	if service.Withdraw(ctx, w.FirmID, w.MailboxID) {
		t.Error("a redirect counted as withdrawn")
	}
	select {
	case path := <-reached:
		t.Errorf("%s was sent to the redirect's target", path)
	default:
	}
}

func TestASessionFollowsItsUser(t *testing.T) {
	w := newWorld(t)
	_, token := w.mustSignIn(t)
	use := func() (auth.Who, bool) {
		t.Helper()
		who, found, err := w.UseSession(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return who, found
	}

	// The role is read at every request, and so is whether the person accepted the firm.
	if who, _ := use(); who.Role != core.RoleAdministrator || who.Joined {
		t.Errorf("at first: role %s, joined %t", who.Role, who.Joined)
	}
	w.exec(t, "update users set role = 'staff', joined_at = $2 where id = $1", w.AdminID, w.Clock.Now())
	if who, _ := use(); who.Role != core.RoleStaff || !who.Joined {
		t.Errorf("after the change: role %s, joined %t", who.Role, who.Joined)
	}
	// Even a session that a removal left behind is worth nothing.
	w.exec(t, "update users set role = 'none' where id = $1", w.AdminID)
	if who, found := use(); found {
		t.Errorf("a removed user is still %+v", who)
	}
}

// Ended sessions are cleared at the person's next sign-in. Nobody else's are touched.
func TestEndedSessionsAreCleared(t *testing.T) {
	w := newWorld(t)
	w.mustSignIn(t)
	w.Clock.Advance(auth.IdleLimit - time.Hour)
	_, current := w.mustSignIn(t)
	w.providers.SetPerson(authfake.Account{Subject: "g-sam", Email: testkit.StaffEmail})
	w.Clock.Advance(time.Hour) // the first session is idle for exactly the limit now
	_, others := w.mustSignIn(t)
	w.providers.SetPerson(authfake.Account{Subject: "g-alex", Email: testkit.AdminEmail})
	w.mustSignIn(t)

	const count = "select count(*)::text from sessions where user_id = $1"
	if got := w.one(t, count, w.AdminID); got != "2" {
		t.Errorf("%s sessions of the person, want the current one and the new one", got)
	}
	for _, token := range []string{current, others} {
		if _, found, err := w.UseSession(ctx, token); err != nil || !found {
			t.Errorf("a live session was cleared: %v", err)
		}
	}
}

// Someone who left and is added again starts from nothing: they accept the firm again, may use
// another Google account, and the sessions from before stay ended.
func TestAPersonWhoIsAddedAgain(t *testing.T) {
	w := newWorld(t)
	w.exec(t, "update users set joined_at = now()")
	_, old := w.mustSignIn(t)
	w.exec(t, "update users set role = 'none', removed_at = $2 where id = $1", w.AdminID, w.Clock.Now())

	add := func(firmID string) (id string) {
		t.Helper()
		if err := db.WithFirm(ctx, w.DB.App, firmID, func(tx pgx.Tx) (err error) {
			id, err = auth.AddUser(ctx, tx, firmID, auth.NewUser{Name: "Alex Morgan", Email: testkit.AdminEmail, Role: core.RoleStaff})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	again := add(w.FirmID)
	w.providers.SetPerson(authfake.Account{Subject: "g-alex-new", Email: testkit.AdminEmail})
	who, _ := w.mustSignIn(t)
	if who.ID != again || who.ID == w.AdminID || who.Role != core.RoleStaff || who.Joined {
		t.Errorf("signed in as %+v, want the new user %s, who has not accepted yet", who, again)
	}
	if _, found, _ := w.UseSession(ctx, old); found {
		t.Error("a session from before the removal works again")
	}

	// Removed here and hired by another firm: the sign-in lands there.
	w.exec(t, "update users set role = 'none' where id = $1", again)
	other := w.DB.Firm(t, "Other Law")
	add(other)
	if who, _ := w.mustSignIn(t); who.FirmID != other || who.Joined {
		t.Errorf("signed in as %+v, want a new user of the other firm", who)
	}
}

func TestCheckingANewUser(t *testing.T) {
	good := auth.NewUser{Name: "Kim Park", Email: "kim@example.com", Role: core.RoleStaff}
	for _, c := range []struct {
		name   string
		change func(*auth.NewUser)
		field  string // the one that is wrong; empty when none is
	}{
		{"staff", func(*auth.NewUser) {}, ""},
		{"an administrator", func(u *auth.NewUser) { u.Role = core.RoleAdministrator }, ""},
		{"a long name in two-byte letters", func(u *auth.NewUser) { u.Name = strings.Repeat("é", 99) }, ""},
		{"no name", func(u *auth.NewUser) { u.Name = " \t" }, "name"},
		{"a name that is too long", func(u *auth.NewUser) { u.Name = strings.Repeat("a", 101) }, "name"},
		{"a name on two lines", func(u *auth.NewUser) { u.Name = "Kim\nPark" }, "name"},
		{"no address", func(u *auth.NewUser) { u.Email = "" }, "email"},
		{"no at sign", func(u *auth.NewUser) { u.Email = "kim.example.com" }, "email"},
		{"no dot in the domain", func(u *auth.NewUser) { u.Email = "kim.park@localhost" }, "email"},
		{"a name with the address", func(u *auth.NewUser) { u.Email = "Kim <kim@example.com>" }, "email"},
		{"two addresses", func(u *auth.NewUser) { u.Email = "kim@example.com, sam@example.com" }, "email"},
		{"a letter that looks alike", func(u *auth.NewUser) { u.Email = "k\u0456m@example.com" }, "email"},
		{"an address that is too long", func(u *auth.NewUser) { u.Email = strings.Repeat("a", 243) + "@example.com" }, "email"},
		{"no role", func(u *auth.NewUser) { u.Role = "" }, "role"},
		{"the role of a removed user", func(u *auth.NewUser) { u.Role = "none" }, "role"},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := good
			c.change(&u)
			problems := u.Check()
			if c.field == "" && len(problems) != 0 || c.field != "" && (len(problems) != 1 || problems[c.field] == "") {
				t.Errorf("got %v, want a problem with %q", problems, c.field)
			}
		})
	}
	u := auth.NewUser{Name: "  Kim Park ", Email: " KIM@Example.COM ", Role: core.RoleStaff}
	if problems := u.Check(); len(problems) != 0 || u.Name != "Kim Park" || u.Email != "kim@example.com" {
		t.Errorf("tidied to %q %q, %v", u.Name, u.Email, problems)
	}
}

func TestAFirmWithOnlyWhatIsRequired(t *testing.T) {
	w := newWorld(t)
	id, err := auth.AddFirm(ctx, w.DB.Owner, auth.NewFirm{Name: "Plain Law", AdminName: "Kim Park", AdminEmail: "kim@plain.example"})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.one(t, "select concat_ws('|', timezone, sign_off_line, to_char(opens_at, 'HH24:MI'), to_char(closes_at, 'HH24:MI'), attorney_roles) from firms where id = $1", id); got !=
		`America/New_York|Plain Law|09:00|19:00|{"Seller Attorney","Buyer Attorney"}` {
		t.Errorf("firm: %s", got)
	}
	if got := w.one(t, "select string_agg(concat_ws(' ', provider, name, region, sends_reminders), ', ' order by provider) from integrations where firm_id = $1", id); got !=
		"clio Clio Manage us f, gmail Main mailbox us t" {
		t.Errorf("connections: %s", got)
	}
}

// routes.go: 503 when Google cannot be reached, 400 expired when the person must start again.
// Google's keys are fetched to check the identity token, and that request can fail like any other.
func TestGooglesKeysCannotBeReached(t *testing.T) {
	w := newWorld(t)
	down := true
	w.Service = w.through(t, func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
		if down && r.URL.Path == "/google/keys" {
			rw.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(rw, r)
	})
	_, err := w.signIn(t)
	wantCode(t, "Google's keys are not there", err, "provider_unavailable")
	down = false
	if _, err := w.signIn(t); err != nil {
		t.Errorf("with the keys back: %v", err)
	}
}
