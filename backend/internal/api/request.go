package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/auth"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
)

// maxBodyBytes is far more than the longest instructions or draft a person writes.
const maxBodyBytes = 256 << 10

// How long a request may take. The web app gives up after 10 seconds for a GET and 30 for an
// action, and an answer from us says more than its own "no answer".
const (
	getTimeout    = 8 * time.Second
	actionTimeout = 25 * time.Second
)

// apiError is an answer other than success. message is for the person using the web app.
type apiError struct {
	status        int
	code, message string
	fields        map[string]string
}

func (e *apiError) Error() string { return e.code }

var (
	errNotFound   = &apiError{status: http.StatusNotFound, code: "not_found", message: "This record does not exist."}
	errUnreadable = &apiError{status: http.StatusBadRequest, code: "bad_request", message: "The request could not be read. Reload the page and try again."}
)

// invalid is the 422 for a form: each wrong field with what to do about it.
func invalid(fields map[string]string) error {
	return &apiError{http.StatusUnprocessableEntity, "invalid", "Some fields need to be corrected.", fields}
}

// get makes the handler of a GET: whatever fn returns is the answer.
func (s *Server) get(fn func(r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), getTimeout)
		defer cancel()
		answer, err := fn(r.WithContext(ctx))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, answer)
	}
}

// act makes the handler of an action: 204 when fn succeeds.
func (s *Server) act(fn func(r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), actionTimeout)
		defer cancel()
		if err := fn(r.WithContext(ctx)); err != nil {
			s.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// answer makes the handler of a POST that has something to say: 200 with whatever fn returns.
func (s *Server) answer(fn func(r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), actionTimeout)
		defer cancel()
		value, err := fn(r.WithContext(ctx))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, value)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var known *apiError
	if errors.As(err, &known) {
		writeFieldErrors(w, known.status, known.code, known.message, known.fields)
		return
	}
	var refused *auth.Refusal
	if errors.As(err, &refused) {
		writeError(w, refused.Status, refused.Code, refused.Message)
		return
	}
	s.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	writeError(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again in a moment.")
}

// inFirm runs fn in a transaction that sees only the rows of the signed-in user's firm.
func (s *Server) inFirm(r *http.Request, fn func(ctx context.Context, tx pgx.Tx, user core.User) error) error {
	user := UserFrom(r.Context())
	return db.WithFirm(r.Context(), s.Pool, user.FirmID, func(tx pgx.Tx) error { return fn(r.Context(), tx, user) })
}

// lockFirm makes changes to a firm's settings and users take turns.
func lockFirm(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "select from firms where id = current_firm() for update")
	return err
}

// readBody reads a JSON object into the struct at into. Unknown fields are refused. The errors
// never quote the body.
func readBody(r *http.Request, into any) error {
	return readJSON(r.Body, into)
}

func readJSON(from io.Reader, into any) error {
	body, err := io.ReadAll(from)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &apiError{status: http.StatusBadRequest, code: "too_large", message: "The text is too long. Shorten it and try again."}
	}
	// PostgreSQL cannot store the NUL character.
	if err != nil || bytes.Contains(body, []byte(`\u0000`)) {
		return errUnreadable
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(into) != nil {
		return errUnreadable
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errUnreadable
	}
	return nil
}

// The ids people see are a letter and a number: R-1042, J-20866, v4.
var shownID = regexp.MustCompile(`^(R-|J-|v)([0-9]{1,18})$`)

// numberIn reads the number of such an id from the path. An id of another form names nothing.
func numberIn(r *http.Request, name, prefix string) (int64, error) {
	m := shownID.FindStringSubmatch(r.PathValue(name))
	if m == nil || m[1] != prefix {
		return 0, errNotFound
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return 0, errNotFound
	}
	return n, nil
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// uuidIn reads one of our own ids from the path.
func uuidIn(r *http.Request, name string) (string, error) {
	id := r.PathValue(name)
	if !uuidPattern.MatchString(id) {
		return "", errNotFound
	}
	return id, nil
}
