// Package config reads the program's settings from environment variables.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	// Env is "dev" or "prod". Development-only shortcuts are refused in prod.
	Env string
	// DatabaseURL connects as the application role, which row-level security applies to.
	DatabaseURL string
	// DatabaseOwnerURL connects as the role that owns the tables. Only `luxora migrate` uses it.
	DatabaseOwnerURL string
	// AppDBPassword, when set, becomes the application role's password during `luxora migrate`.
	AppDBPassword string
	// SecretKey encrypts OAuth tokens and AI keys at rest: 32 bytes, given as base64.
	SecretKey []byte
	HTTPAddr  string
	// DevLogin is an email address. In dev, every request is treated as this user, because
	// sign-in is not configured. It is refused in prod.
	DevLogin string
	// DevLoginHosts are names, besides localhost, under which the API answers while the
	// development login is on. The demo names its API container here.
	DevLoginHosts []string
	// StubAPI makes every endpoint answer from the contract files instead of the database.
	StubAPI bool
	// AIAllowPrivateAddresses lets a firm's AI endpoint be on this machine or a private network,
	// which a local model needs. Leave it off on an installation shared by several firms.
	AIAllowPrivateAddresses bool
	// AIWorkers is how many AI jobs one worker process runs at once, for all firms together.
	AIWorkers int
	// AIJobsPerFirm is the most AI jobs one firm may run at once. 0 leaves it to the firm's own
	// setting, which is right for an installation with one firm.
	AIJobsPerFirm int
	// StandInGmailURL and StandInClioURL point every firm's Gmail and Clio at stand-in servers,
	// for development and demos. Both are refused in prod. The demo sets both. A trial sets only
	// the second: its mailbox is a real one.
	StandInGmailURL string
	StandInClioURL  string
	// TrialAdminEmail and TrialContactEmail are for `luxora standins` in a trial: the Google
	// account that signs in as the trial firm's administrator, and the address of the person
	// whom the stand-in Clio says the firm is waiting for.
	TrialAdminEmail   string
	TrialContactEmail string
}

// Load reads the environment. It returns every problem at once.
func Load() (Config, error) {
	c := Config{
		Env:              value("LUXORA_ENV", "dev"),
		DatabaseURL:      os.Getenv("LUXORA_DATABASE_URL"),
		DatabaseOwnerURL: os.Getenv("LUXORA_DATABASE_OWNER_URL"),
		AppDBPassword:    os.Getenv("LUXORA_APP_DB_PASSWORD"),
		HTTPAddr:         value("LUXORA_HTTP_ADDR", ":8080"),
		DevLogin:         strings.TrimSpace(os.Getenv("LUXORA_DEV_LOGIN")),
		DevLoginHosts:    strings.FieldsFunc(os.Getenv("LUXORA_DEV_LOGIN_HOSTS"), func(r rune) bool { return r == ',' || r == ' ' }),
		StubAPI:          os.Getenv("LUXORA_STUB_API") == "1",

		AIAllowPrivateAddresses: os.Getenv("LUXORA_AI_ALLOW_PRIVATE_ADDRESSES") == "1",
		StandInGmailURL:         os.Getenv("LUXORA_STANDIN_GMAIL_URL"),
		StandInClioURL:          os.Getenv("LUXORA_STANDIN_CLIO_URL"),
		TrialAdminEmail:         strings.ToLower(strings.TrimSpace(os.Getenv("LUXORA_TRIAL_ADMIN_EMAIL"))),
		TrialContactEmail:       strings.ToLower(strings.TrimSpace(os.Getenv("LUXORA_TRIAL_CONTACT_EMAIL"))),
	}

	var problems []string
	if c.Env != "dev" && c.Env != "prod" {
		problems = append(problems, `LUXORA_ENV must be "dev" or "prod"`)
	}
	if c.Env == "prod" && c.DevLogin != "" {
		problems = append(problems, "LUXORA_DEV_LOGIN is not allowed when LUXORA_ENV is prod")
	}
	if c.Env == "prod" && c.StubAPI {
		// The stub answers every request with sample data, and asks nobody who they are.
		problems = append(problems, "LUXORA_STUB_API is not allowed when LUXORA_ENV is prod")
	}
	if c.Env == "prod" && (c.StandInGmailURL != "" || c.StandInClioURL != "") {
		problems = append(problems, "LUXORA_STANDIN_GMAIL_URL and LUXORA_STANDIN_CLIO_URL are not allowed when LUXORA_ENV is prod")
	}
	if c.StandInGmailURL != "" && c.StandInClioURL == "" {
		// The other way round is a trial: a real mailbox with the stand-in Clio.
		problems = append(problems, "LUXORA_STANDIN_GMAIL_URL needs LUXORA_STANDIN_CLIO_URL as well: a stand-in mailbox with a real Clio is not built")
	}
	var err error
	if c.AIWorkers, err = strconv.Atoi(value("LUXORA_AI_WORKERS", "4")); err != nil || c.AIWorkers < 1 || c.AIWorkers > 1000 {
		problems = append(problems, "LUXORA_AI_WORKERS must be a whole number from 1 to 1000")
	} else if c.AIJobsPerFirm, err = strconv.Atoi(value("LUXORA_AI_JOBS_PER_FIRM", "0")); err != nil || c.AIJobsPerFirm < 0 || c.AIJobsPerFirm >= c.AIWorkers {
		problems = append(problems, "LUXORA_AI_JOBS_PER_FIRM must be 0 for no limit, or a whole number smaller than LUXORA_AI_WORKERS, so that one firm cannot hold every AI worker")
	}
	if raw := os.Getenv("LUXORA_SECRET_KEY"); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != 32 {
			problems = append(problems, "LUXORA_SECRET_KEY must be 32 bytes in base64 (openssl rand -base64 32)")
		}
		c.SecretKey = key
	}
	if len(problems) > 0 {
		return Config{}, errors.New(strings.Join(problems, "; "))
	}
	return c, nil
}

// Require reports which of the named settings are missing, for a mode that needs them.
func (c Config) Require(names ...string) error {
	have := map[string]bool{
		"LUXORA_DATABASE_URL":       c.DatabaseURL != "",
		"LUXORA_DATABASE_OWNER_URL": c.DatabaseOwnerURL != "",
		"LUXORA_SECRET_KEY":         len(c.SecretKey) == 32,
	}
	var missing []string
	for _, name := range names {
		if !have[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing settings: %s", strings.Join(missing, ", "))
	}
	return nil
}

func value(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
