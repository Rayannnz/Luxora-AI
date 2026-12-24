package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"luxora/backend/contract"
	"luxora/backend/internal/config"
	"luxora/backend/internal/core"
)

func testServer(cfg config.Config) *Server {
	return &Server{Config: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Clock: core.SystemClock{}}
}

func TestStubAnswersEveryEndpointFromTheContract(t *testing.T) {
	s := testServer(config.Config{StubAPI: true})
	server := httptest.NewServer(s.Handler())
	defer server.Close()

	for _, rt := range s.routes() {
		method, path, _ := strings.Cut(rt.pattern, " ")
		path = strings.NewReplacer("{id}", "R-1042", "{version}", "4").Replace(path)
		request, err := http.NewRequest(method, server.URL+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatalf("%s: %v", rt.pattern, err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()

		if rt.stub == "" {
			if response.StatusCode != http.StatusNoContent {
				t.Errorf("%s: status %d, want 204", rt.pattern, response.StatusCode)
			}
			continue
		}
		if response.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d, want 200", rt.pattern, response.StatusCode)
			continue
		}
		if err := contract.SameShape(body, rt.stub); err != nil {
			t.Errorf("%s: %v", rt.pattern, err)
		}
	}
}

func TestHealthAndUnknownPaths(t *testing.T) {
	server := httptest.NewServer(testServer(config.Config{StubAPI: true}).Handler())
	defer server.Close()

	for path, want := range map[string]int{"/healthz": 200, "/readyz": 200, "/v1/nothing": 404} {
		response, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != want {
			t.Errorf("GET %s: status %d, want %d", path, response.StatusCode, want)
		}
	}
}

// A real handler is never reached without a signed-in user.
func TestAnImplementedEndpointNeedsAUser(t *testing.T) {
	s := testServer(config.Config{})
	reached := false
	handler := s.endpoint(route{pattern: "GET /v1/users", adminOnly: true, handler: func(http.ResponseWriter, *http.Request) {
		reached = true
	}})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "/v1/users", nil))
	if recorder.Code != http.StatusUnauthorized || reached {
		t.Errorf("status %d, handler reached %t; want 401 and not reached", recorder.Code, reached)
	}
	if !strings.Contains(recorder.Body.String(), `"code":"not_signed_in"`) {
		t.Errorf("error body = %s", recorder.Body.String())
	}
}
