// Package api is the HTTP API the web app talks to. Everything it returns is JSON.
//
// Every endpoint is listed in routes.go. In stub mode each one answers with its contract file,
// so the web app can be developed without a database.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"luxora/backend/contract"
	"luxora/backend/internal/ai"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/config"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/secrets"
)

// Server holds what the handlers need.
type Server struct {
	Config config.Config
	// Pool connects as the application role. It is nil when Config.StubAPI is set.
	Pool  *pgxpool.Pool
	Log   *slog.Logger
	Clock core.Clock

	// The rest is needed whenever Pool is.

	Connectors connect.Connectors
	// Auth is nil where sign-in with Google and connecting accounts are not set up.
	Auth *auth.Service
	// Box encrypts the AI key an administrator saves.
	Box *secrets.Box
	// AIOptions are the installation's own limits on AI endpoints.
	AIOptions ai.Options
	// Queue inserts jobs. The API does not work any.
	Queue *queue.Client
}

// Handler returns the whole API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", s.ready)
	for _, rt := range s.routes() {
		mux.Handle(rt.pattern, s.endpoint(rt))
	}
	return s.recoverAndLog(s.guard(mux))
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if s.Pool != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.Pool.Ping(ctx); err != nil {
			writeError(w, http.StatusServiceUnavailable, "database_unavailable", "The database cannot be reached.")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// endpoint wraps one route: who is asking, may they, then the handler or the stub.
func (s *Server) endpoint(rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Config.StubAPI || rt.handler == nil {
			s.stub(w, rt)
			return
		}
		var user auth.Who
		if !rt.public {
			var err error
			user, err = s.identify(r)
			if errors.Is(err, errNotSignedIn) {
				writeError(w, http.StatusUnauthorized, "not_signed_in", "Sign in to continue.")
				return
			}
			if err != nil {
				s.fail(w, r, err)
				return
			}
		}
		// An administrator of any firm can add any address, so being added is not consent.
		if !rt.public && !rt.beforeJoining && !user.Joined {
			writeError(w, http.StatusForbidden, "confirm_firm", "Confirm your firm first. Reload the page to do so.")
			return
		}
		if rt.adminOnly && user.Role != core.RoleAdministrator {
			writeError(w, http.StatusForbidden, "administrators_only", "Only an administrator can do this.")
			return
		}
		ctx := queue.WithClient(withUser(r.Context(), user), s.Queue)
		limit := int64(maxBodyBytes)
		if rt.takesFiles && hasFiles(r) {
			limit = maxBodyWithFiles
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		rt.handler(w, r.WithContext(ctx))
	})
}

// stub answers from the contract file, or with "no content" for an action.
func (s *Server) stub(w http.ResponseWriter, rt route) {
	if rt.stub == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	body, err := contract.File(rt.stub)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

var errNotSignedIn = errors.New("not signed in")

// devLogin reports whether every request counts as one development user. It is only so where
// sign-in with Google is not set up, and config refuses it when LUXORA_ENV is prod.
func (s *Server) devLogin() bool { return s.Config.DevLogin != "" && !s.Auth.SignInEnabled() }

// identify says who is making the request, from the session token the web app sends.
func (s *Server) identify(r *http.Request) (auth.Who, error) {
	var who auth.Who
	var found bool
	var err error
	switch {
	case s.Auth.SignInEnabled():
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		who, found, err = s.Auth.UseSession(r.Context(), token)
	case s.devLogin() && s.Pool != nil:
		who.User, found, err = db.FindUserByEmail(r.Context(), s.Pool, s.Config.DevLogin)
		who.Joined = true // whoever set up the development login chose the user
	}
	if err == nil && !found {
		err = errNotSignedIn
	}
	return who, err
}

type userKey struct{}

func withUser(ctx context.Context, u auth.Who) context.Context {
	return context.WithValue(ctx, userKey{}, u)
}

// UserFrom returns the signed-in user of a request that passed through endpoint.
func UserFrom(ctx context.Context) core.User {
	return whoFrom(ctx).User
}

func whoFrom(ctx context.Context) auth.Who {
	who, _ := ctx.Value(userKey{}).(auth.Who)
	return who
}

// recoverAndLog turns a panic into a 500 and logs each request: method, path, status and
// time taken. It never logs a body, a query string, or a header.
func (s *Server) recoverAndLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if p := recover(); p != nil {
				s.Log.Error("panic in handler", "path", r.URL.Path, "panic", p)
				writeError(rec, http.StatusInternalServerError, "internal", "Something went wrong.")
			}
			s.Log.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
				"ms", time.Since(started).Milliseconds())
		}()
		next.ServeHTTP(rec, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// errorBody is the one shape every error answer has. Fields names the form fields that were
// wrong, when the request was a form.
type errorBody struct {
	Error struct {
		Code    string            `json:"code"`
		Message string            `json:"message"`
		Fields  map[string]string `json:"fields,omitempty"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeFieldErrors(w, status, code, message, nil)
}

func writeFieldErrors(w http.ResponseWriter, status int, code, message string, fields map[string]string) {
	var body errorBody
	body.Error.Code, body.Error.Message, body.Error.Fields = code, message, fields
	writeJSON(w, status, body)
}
