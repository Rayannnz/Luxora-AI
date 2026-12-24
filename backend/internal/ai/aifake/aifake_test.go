package aifake

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// A parameter that some provider rejects must fail here too, so tests notice it.
func TestRefusesUnsupportedParameters(t *testing.T) {
	const body = `{"model":"m","max_completion_tokens":5,"messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],
		"response_format":{"type":"json_schema","json_schema":{"name":"x","strict":true,"schema":{}}}`
	for suffix, want := range map[string]int{"}": 200, `,"temperature":0}`: 400} {
		w := httptest.NewRecorder()
		New().ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body+suffix)))
		if w.Code != want {
			t.Errorf("%s: got %d", suffix, w.Code)
		}
	}
}
