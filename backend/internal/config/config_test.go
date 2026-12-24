package config

import (
	"strings"
	"testing"
)

func TestAILimits(t *testing.T) {
	for _, c := range []struct {
		workers, perFirm         string
		wantWorkers, wantPerFirm int
		problem                  string
	}{
		{"", "", 4, 0, ""},
		{"1", "", 1, 0, ""},
		{"8", "2", 8, 2, ""},
		{"", "3", 4, 3, ""},
		{"", "4", 0, 0, "LUXORA_AI_JOBS_PER_FIRM"},
		{"2", "5", 0, 0, "LUXORA_AI_JOBS_PER_FIRM"},
		{"8", "-1", 0, 0, "LUXORA_AI_JOBS_PER_FIRM"},
		{"8", "two", 0, 0, "LUXORA_AI_JOBS_PER_FIRM"},
		{"0", "", 0, 0, "LUXORA_AI_WORKERS"},
		{"many", "", 0, 0, "LUXORA_AI_WORKERS"},
	} {
		t.Setenv("LUXORA_AI_WORKERS", c.workers)
		t.Setenv("LUXORA_AI_JOBS_PER_FIRM", c.perFirm)
		got, err := Load()
		if c.problem != "" {
			if err == nil || !strings.Contains(err.Error(), c.problem+" must") {
				t.Errorf("%q and %q: %v, want a problem with %s", c.workers, c.perFirm, err, c.problem)
			}
		} else if err != nil || got.AIWorkers != c.wantWorkers || got.AIJobsPerFirm != c.wantPerFirm {
			t.Errorf("%q and %q: %d and %d, %v", c.workers, c.perFirm, got.AIWorkers, got.AIJobsPerFirm, err)
		}
	}
}

// What is only for development and demos must stop the program in production.
func TestProductionRefusesDevelopmentShortcuts(t *testing.T) {
	for name, value := range map[string]string{
		"LUXORA_DEV_LOGIN":         "alex.morgan@example.com",
		"LUXORA_STUB_API":          "1",
		"LUXORA_STANDIN_GMAIL_URL": "http://standins:8080",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("LUXORA_ENV", "prod")
			t.Setenv(name, value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("in prod: %v", err)
			}
			t.Setenv("LUXORA_ENV", "dev")
			if name == "LUXORA_STANDIN_GMAIL_URL" {
				t.Setenv("LUXORA_STANDIN_CLIO_URL", value) // a stand-in mailbox needs the stand-in Clio
			}
			if _, err := Load(); err != nil {
				t.Errorf("in dev: %v", err)
			}
		})
	}
}

// The demo uses both stand-ins. A trial uses a real mailbox with the stand-in Clio. A stand-in
// mailbox with a real Clio is not built.
func TestStandInsTogetherAndAlone(t *testing.T) {
	const address = "http://standins:8080"
	for _, c := range []struct {
		gmail, clio string
		ok          bool
	}{
		{"", "", true},
		{address, address, true},
		{"", address, true},
		{address, "", false},
	} {
		t.Setenv("LUXORA_STANDIN_GMAIL_URL", c.gmail)
		t.Setenv("LUXORA_STANDIN_CLIO_URL", c.clio)
		if _, err := Load(); (err == nil) != c.ok {
			t.Errorf("Gmail %q and Clio %q: %v", c.gmail, c.clio, err)
		}
	}
}
