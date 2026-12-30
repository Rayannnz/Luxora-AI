package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/config"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/seed"
)

// A command that cannot do its work ends with an error that says why, and never goes on with half
// of what it needs. The process around it turns the error into exit code 1 (TestCommandsThatAreRefused).
func TestWhatStopsACommand(t *testing.T) {
	noAccounts(t)
	const nowhere = "postgres://owner:hunter2secret@127.0.0.1:1/luxora?connect_timeout=2"
	d := dbtest.New(t)
	broken := dbtest.New(t) // the sample firm cannot be added here
	if _, err := broken.Owner.Exec(context.Background(), "alter table firms rename column sign_off_line to out_of_reach"); err != nil {
		t.Fatal(err)
	}
	mars := dbtest.New(t) // someone wrote a timezone into the database that there is not
	if _, err := seed.Dev(context.Background(), mars.Owner); err != nil {
		t.Fatal(err)
	}
	if _, err := mars.Owner.Exec(context.Background(), "update firms set timezone = 'Mars/Olympus'"); err != nil {
		t.Fatal(err)
	}
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()

	standIns := func(c *config.Config) {
		c.StandInGmailURL, c.StandInClioURL = "http://127.0.0.1:1", "http://127.0.0.1:1"
	}
	seedDevCommand := func(ctx context.Context, cfg config.Config, log *slog.Logger) error { return seedDev(ctx, cfg, log) }
	addFirmCommand := func(ctx context.Context, cfg config.Config, log *slog.Logger) error {
		return addFirm(ctx, cfg, log, []string{"-name", "Example Law", "-admin-name", "Kim", "-admin-email", "kim@example.com"})
	}
	type command func(context.Context, config.Config, *slog.Logger) error
	for _, c := range []struct {
		name   string
		run    command
		env    map[string]string
		change func(c *config.Config)
		says   string
	}{
		{"seed-dev without a database", seedDevCommand, nil, func(c *config.Config) { c.DatabaseOwnerURL = nowhere }, "cannot reach the database"},
		{"seed-dev that cannot add the firm", seedDevCommand, nil, func(c *config.Config) { c.DatabaseOwnerURL = broken.OwnerURL }, "seed: "},
		{"add-firm without a database", addFirmCommand, nil, func(c *config.Config) { c.DatabaseOwnerURL = nowhere }, "cannot reach the database"},
		{"standins without the owner's address", serveStandIns, nil, func(c *config.Config) { standIns(c); c.DatabaseOwnerURL = "" }, "LUXORA_DATABASE_OWNER_URL"},
		{"standins that cannot add the firm", serveStandIns, nil, func(c *config.Config) { standIns(c); c.DatabaseOwnerURL = broken.OwnerURL }, "seed: "},
		{"standins for a firm nowhere on Earth", serveStandIns, nil, func(c *config.Config) { standIns(c); c.DatabaseOwnerURL = mars.OwnerURL }, "Mars/Olympus"},
		{"standins on a port that is taken", serveStandIns, nil, func(c *config.Config) { standIns(c); c.HTTPAddr = taken.Addr().String() }, "listen tcp"},
		{"api without a database", serveAPI, nil, func(c *config.Config) { c.DatabaseURL = nowhere }, "cannot reach the database"},
		{"api with half a Google client", serveAPI, map[string]string{"LUXORA_GOOGLE_CLIENT_ID": "id"}, nil, "LUXORA_GOOGLE_CLIENT_SECRET"},
		{"api with a stand-in at no address", serveAPI, nil, func(c *config.Config) { c.StandInClioURL = "nowhere" }, "base URL is not valid"},
		{"api on a port that is taken", serveAPI, nil, func(c *config.Config) { c.HTTPAddr = taken.Addr().String() }, "listen tcp"},
		{"worker with half a Clio client", work, map[string]string{"LUXORA_CLIO_CLIENT_SECRET": "hunter2secret"}, nil, "LUXORA_CLIO_CLIENT_ID"},
		{"worker with a stand-in at no address", work, nil, func(c *config.Config) { c.StandInClioURL = "nowhere" }, "base URL is not valid"},
		{"worker with a webhook at no address", work, map[string]string{"LUXORA_ALERT_WEBHOOK_URL": "hunter2secret"}, nil, "LUXORA_ALERT_WEBHOOK_URL must be"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for name, value := range c.env {
				t.Setenv(name, value)
			}
			cfg := base(d)
			cfg.HTTPAddr = "127.0.0.1:0"
			if c.change != nil {
				c.change(&cfg)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := c.run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err == nil || ctx.Err() != nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("got %v, want an error that says %q", err, c.says)
			}
			if strings.Contains(err.Error(), "hunter2secret") {
				t.Errorf("the error shows a secret: %v", err)
			}
		})
	}
	if n := one(t, broken, "select count(*) from firms"); n != "0" {
		t.Errorf("%s firms in the database that refused them", n)
	}
}
