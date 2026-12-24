package config

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
)

// names are the settings Load reads. A test starts with none of them, whatever the machine has.
var names = []string{"ENV", "DATABASE_URL", "DATABASE_OWNER_URL", "APP_DB_PASSWORD", "HTTP_ADDR", "DEV_LOGIN", "DEV_LOGIN_HOSTS",
	"STUB_API", "AI_ALLOW_PRIVATE_ADDRESSES", "STANDIN_GMAIL_URL", "STANDIN_CLIO_URL", "TRIAL_ADMIN_EMAIL", "TRIAL_CONTACT_EMAIL",
	"AI_WORKERS", "AI_JOBS_PER_FIRM", "SECRET_KEY"}

func with(t *testing.T, settings map[string]string) (Config, error) {
	t.Helper()
	for _, name := range names {
		t.Setenv("LUXORA_"+name, settings[name])
	}
	return Load()
}

// An installation that sets nothing gets the development defaults, with every shortcut off.
func TestDefaults(t *testing.T) {
	got, err := with(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	got.DevLoginHosts = nil // none, whether nil or empty
	if want := (Config{Env: "dev", HTTPAddr: ":8080", AIWorkers: 4}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestEverySettingIsRead(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	got, err := with(t, map[string]string{
		"ENV": "dev", "DATABASE_URL": "postgres://app@db.example/luxora", "DATABASE_OWNER_URL": "postgres://owner@db.example/luxora",
		"APP_DB_PASSWORD": "app-password", "HTTP_ADDR": "127.0.0.1:9000", "DEV_LOGIN": " alex.morgan@example.com ",
		"DEV_LOGIN_HOSTS": "api, web,,demo", "STUB_API": "1", "AI_ALLOW_PRIVATE_ADDRESSES": "1",
		"STANDIN_GMAIL_URL": "http://gmail.example", "STANDIN_CLIO_URL": "http://clio.example",
		"TRIAL_ADMIN_EMAIL": " Owner@Example.com", "TRIAL_CONTACT_EMAIL": "Other@Example.com ",
		"AI_WORKERS": "6", "AI_JOBS_PER_FIRM": "5", "SECRET_KEY": base64.StdEncoding.EncodeToString(key),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Env: "dev", DatabaseURL: "postgres://app@db.example/luxora", DatabaseOwnerURL: "postgres://owner@db.example/luxora",
		AppDBPassword: "app-password", SecretKey: key, HTTPAddr: "127.0.0.1:9000", DevLogin: "alex.morgan@example.com",
		DevLoginHosts: []string{"api", "web", "demo"}, StubAPI: true, AIAllowPrivateAddresses: true, AIWorkers: 6, AIJobsPerFirm: 5,
		StandInGmailURL: "http://gmail.example", StandInClioURL: "http://clio.example",
		// Compared with the addresses of users, which are in lower case.
		TrialAdminEmail: "owner@example.com", TrialContactEmail: "other@example.com",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestSettingsThatStopTheProgram(t *testing.T) {
	goodKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, c := range []struct {
		name     string
		settings map[string]string
		problem  string // "" when the program starts
	}{
		{"production with nothing else", map[string]string{"ENV": "prod"}, ""},
		{"production with a private AI address, as a local model has", map[string]string{"ENV": "prod", "AI_ALLOW_PRIVATE_ADDRESSES": "1"}, ""},
		{"a name for the environment that is not known", map[string]string{"ENV": "production"}, "LUXORA_ENV"},
		{"the environment in capitals", map[string]string{"ENV": "PROD"}, "LUXORA_ENV"},
		{"the stand-in Clio alone in production", map[string]string{"ENV": "prod", "STANDIN_CLIO_URL": "http://clio.example"}, "LUXORA_STANDIN_CLIO_URL"},
		{"both stand-ins in production", map[string]string{"ENV": "prod", "STANDIN_CLIO_URL": "http://a.example", "STANDIN_GMAIL_URL": "http://a.example"}, "LUXORA_STANDIN_GMAIL_URL"},
		{"a login that is only spaces, in production", map[string]string{"ENV": "prod", "DEV_LOGIN": "  "}, ""},
		{"a stub that is not switched on, in production", map[string]string{"ENV": "prod", "STUB_API": "0"}, ""},
		{"a key of 32 bytes", map[string]string{"SECRET_KEY": goodKey}, ""},
		{"a key of 31 bytes", map[string]string{"SECRET_KEY": base64.StdEncoding.EncodeToString(make([]byte, 31))}, "LUXORA_SECRET_KEY"},
		{"a key of 33 bytes", map[string]string{"SECRET_KEY": base64.StdEncoding.EncodeToString(make([]byte, 33))}, "LUXORA_SECRET_KEY"},
		{"a key that is not base64", map[string]string{"SECRET_KEY": "not base64, 32 characters long!!"}, "LUXORA_SECRET_KEY"},
		{"the most AI workers", map[string]string{"AI_WORKERS": "1000"}, ""},
		{"one AI worker more", map[string]string{"AI_WORKERS": "1001"}, "LUXORA_AI_WORKERS"},
		{"half an AI worker", map[string]string{"AI_WORKERS": "1.5"}, "LUXORA_AI_WORKERS"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := with(t, c.settings)
			if c.problem == "" {
				if err != nil {
					t.Errorf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.problem) {
				t.Errorf("got %v, want a problem with %s", err, c.problem)
			}
			// Nobody may go on with half the settings, and the log may not show the key.
			if !reflect.DeepEqual(got, Config{}) {
				t.Errorf("a refused configuration was returned: %+v", got)
			}
			if key := c.settings["SECRET_KEY"]; key != "" && strings.Contains(err.Error(), key) {
				t.Error("the message repeats the key")
			}
		})
	}
}

// Whoever installs the program learns of every mistake in one go.
func TestEveryProblemIsReportedAtOnce(t *testing.T) {
	_, err := with(t, map[string]string{"ENV": "prod", "DEV_LOGIN": "alex.morgan@example.com", "STUB_API": "1",
		"STANDIN_GMAIL_URL": "http://gmail.example", "AI_WORKERS": "none", "SECRET_KEY": "short"})
	if err == nil {
		t.Fatal("accepted")
	}
	for _, name := range []string{"LUXORA_DEV_LOGIN", "LUXORA_STUB_API", "LUXORA_STANDIN_GMAIL_URL needs", "LUXORA_STANDIN_CLIO_URL are not allowed",
		"LUXORA_AI_WORKERS", "LUXORA_SECRET_KEY"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%q is missing in: %v", name, err)
		}
	}
}

func TestRequireNamesWhatIsMissing(t *testing.T) {
	all := []string{"LUXORA_DATABASE_URL", "LUXORA_DATABASE_OWNER_URL", "LUXORA_SECRET_KEY"}
	full := Config{DatabaseURL: "a", DatabaseOwnerURL: "b", SecretKey: make([]byte, 32)}
	if err := full.Require(all...); err != nil {
		t.Errorf("nothing is missing: %v", err)
	}
	if err := (Config{}).Require(); err != nil {
		t.Errorf("a mode that needs nothing: %v", err)
	}
	err := Config{DatabaseURL: "a"}.Require(all...)
	if err == nil || strings.Contains(err.Error(), "LUXORA_DATABASE_URL") ||
		!strings.Contains(err.Error(), "LUXORA_DATABASE_OWNER_URL") || !strings.Contains(err.Error(), "LUXORA_SECRET_KEY") {
		t.Errorf("got %v, want the two that are missing and not the one that is there", err)
	}
	// A setting this program does not know must not pass as present.
	if err := full.Require("LUXORA_TYPO"); err == nil {
		t.Error("an unknown name was taken for a setting that is there")
	}
}
