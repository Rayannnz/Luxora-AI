// Command luxora is the whole backend: one program that runs as the API, as the background
// worker, or applies database migrations.
//
//	luxora migrate   bring the database up to date
//	luxora api       serve the HTTP API
//	luxora worker    work background jobs
//	luxora add-firm  add a firm and its first administrator
//	luxora seed-dev  add one sample firm to a development database
//	luxora standins  serve stand-in Gmail, Clio and AI servers with a demo scenario, or for a
//	                 trial with a real mailbox only the stand-in Clio and AI
//	luxora eval      run the AI evaluation set against the provider named in the environment
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	// Timezone data is built in, so the program works in a container with none installed.
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/api"
	"luxora/backend/internal/app"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/config"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/secrets"
	"luxora/backend/internal/seed"
	"luxora/backend/internal/standins"
	"luxora/backend/migrations"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: luxora migrate | api | worker | add-firm | seed-dev | standins | eval")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err == nil {
		switch os.Args[1] {
		case "migrate":
			err = migrate(ctx, cfg)
		case "api":
			err = serveAPI(ctx, cfg, log)
		case "worker":
			err = work(ctx, cfg, log)
		case "add-firm":
			err = addFirm(ctx, cfg, log, os.Args[2:])
		case "seed-dev":
			err = seedDev(ctx, cfg, log)
		case "standins":
			err = serveStandIns(ctx, cfg, log)
		case "eval":
			var passed bool
			if passed, err = ai.EvalFromEnv(ctx, os.Stdout); err == nil && !passed {
				err = errors.New("the evaluation set did not pass")
			}
		default:
			err = fmt.Errorf("unknown command %q", os.Args[1])
		}
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("luxora stopped", "command", os.Args[1], "error", err.Error())
		os.Exit(1)
	}
}

func migrate(ctx context.Context, cfg config.Config) error {
	if err := cfg.Require("LUXORA_DATABASE_OWNER_URL"); err != nil {
		return err
	}
	return migrations.Run(ctx, cfg.DatabaseOwnerURL, cfg.AppDBPassword)
}

// seedDev adds the sample firm. It connects as the owner, like migrate, because creating a
// firm is provisioning.
func seedDev(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if cfg.Env == "prod" {
		return errors.New("seed-dev is for development databases only")
	}
	if err := cfg.Require("LUXORA_DATABASE_OWNER_URL"); err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseOwnerURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	firmID, err := seed.Dev(ctx, pool)
	if err != nil {
		return err
	}
	log.Info("sample firm ready", "firm_id", firmID, "name", seed.FirmName)
	return nil
}

// serveStandIns prepares the sample firm for the demo and serves its stand-in Gmail, Clio and
// AI. The firm's AI address is the stand-ins' own, as the API and the worker reach it.
//
// With no stand-in mailbox named it is a trial: the mailbox is a real one, which the trial
// firm's administrator connects, and only Clio and the AI are served here.
func serveStandIns(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if cfg.Env == "prod" {
		return errors.New("standins is for demos only: it adds a sample firm, and LUXORA_ENV is prod")
	}
	if cfg.StandInClioURL == "" {
		return errors.New("missing settings: LUXORA_STANDIN_CLIO_URL, the address of this server, and for the demo LUXORA_STANDIN_GMAIL_URL too")
	}
	trial := cfg.StandInGmailURL == ""
	if trial {
		contact, err := mail.ParseAddress(cfg.TrialContactEmail)
		switch {
		case cfg.TrialAdminEmail == "" || err != nil || contact.Address != cfg.TrialContactEmail:
			return errors.New("a trial needs LUXORA_TRIAL_ADMIN_EMAIL and LUXORA_TRIAL_CONTACT_EMAIL, each a plain email address (see .env.example)")
		case cfg.TrialAdminEmail == cfg.TrialContactEmail:
			// A user's address counts as the firm's own, so that person's replies would not count as answers.
			return errors.New("LUXORA_TRIAL_ADMIN_EMAIL and LUXORA_TRIAL_CONTACT_EMAIL must be two different addresses")
		}
	}
	if err := cfg.Require("LUXORA_DATABASE_OWNER_URL"); err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseOwnerURL)
	if err != nil {
		return err
	}
	var firmID, timezone string
	if trial {
		firmID, timezone, err = seed.Trial(ctx, pool, cfg.TrialAdminEmail, cfg.StandInClioURL+"/v1")
	} else {
		firmID, timezone, err = seed.Demo(ctx, pool, cfg.StandInGmailURL+"/v1")
	}
	pool.Close()
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return err
	}
	var handler http.Handler
	if trial {
		handler = standins.Trial(core.SystemClock{}, loc, cfg.TrialContactEmail)
	} else {
		handler = standins.New(core.SystemClock{}, loc).Handler()
	}
	server := &http.Server{Addr: cfg.HTTPAddr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	log.Info("stand-ins listening", "addr", cfg.HTTPAddr, "firm_id", firmID, "trial", trial)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// connectors opens what a firm is connected to. The AI provider comes from the firm's own
// settings. Gmail and Clio are stand-ins when the environment names them.
func connectors(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, box *secrets.Box, clock core.Clock, signIn *auth.Service) (connect.Connectors, error) {
	// The accounts each firm connected, with their stored access. A stand-in takes the place of
	// Gmail or of Clio where the environment names one.
	c, err := connect.StandIns(ctx, signIn.Connectors(), cfg.StandInGmailURL, cfg.StandInClioURL, clock)
	if err != nil {
		return c, err
	}
	c.AI = connect.AIFromSettings(pool, box, ai.Options{AllowPrivateAddresses: cfg.AIAllowPrivateAddresses, MaxJobsPerFirm: cfg.AIJobsPerFirm})
	// Mail from the address of someone who has left the firm stops counting as the firm's own.
	return connect.FormerStaff(pool, c), nil
}

// signIn builds sign-in with Google and the Gmail and Clio connections. Each is off until its
// client id is set.
func signIn(cfg config.Config, pool *pgxpool.Pool, box *secrets.Box, clock core.Clock, log *slog.Logger) (*auth.Service, error) {
	settings, err := auth.SettingsFromEnv(cfg.Env == "prod")
	if err != nil {
		return nil, err
	}
	return auth.New(settings, pool, box, clock, log), nil
}

// addFirm creates a firm with its first administrator. Like migrate, it connects as the
// owner of the tables, because setting up a firm is not something a firm does itself.
func addFirm(ctx context.Context, cfg config.Config, log *slog.Logger, args []string) error {
	var f auth.NewFirm
	var mailboxes string
	flags := flag.NewFlagSet("add-firm", flag.ContinueOnError)
	flags.StringVar(&f.Name, "name", "", "the firm's name (required)")
	flags.StringVar(&f.AdminName, "admin-name", "", "the first administrator's name (required)")
	flags.StringVar(&f.AdminEmail, "admin-email", "", "the Google account the administrator signs in with (required)")
	flags.StringVar(&f.Timezone, "timezone", "", "IANA name; America/New_York when empty")
	flags.StringVar(&f.SignOffLine, "sign-off", "", "the line after \"Regards,\"; the firm's name when empty")
	flags.StringVar(&f.ClioRegion, "clio-region", "", "us, eu, ca or au; us when empty")
	flags.StringVar(&mailboxes, "mailboxes", "", "a name for each Gmail mailbox, separated by commas; reminders are sent from the first")
	if err := flags.Parse(args); err != nil {
		return err
	}
	for _, name := range strings.Split(mailboxes, ",") {
		if name = strings.TrimSpace(name); name != "" {
			f.Mailboxes = append(f.Mailboxes, name)
		}
	}
	if err := cfg.Require("LUXORA_DATABASE_OWNER_URL"); err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseOwnerURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	firmID, err := auth.AddFirm(ctx, pool, f)
	if err != nil {
		return err
	}
	log.Info("firm added", "firm_id", firmID, "name", f.Name)
	return nil
}

func serveAPI(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	server := &api.Server{Config: cfg, Log: log, Clock: core.SystemClock{}}
	if !cfg.StubAPI {
		if err := cfg.Require("LUXORA_DATABASE_URL", "LUXORA_SECRET_KEY"); err != nil {
			return err
		}
		pool, err := db.Open(ctx, cfg.DatabaseURL)
		if err != nil {
			return err
		}
		defer pool.Close()
		if err := db.CheckApplicationRole(ctx, pool); err != nil {
			return err
		}
		server.Pool = pool
		if server.Box, err = secrets.New(cfg.SecretKey); err != nil {
			return err
		}
		if server.Auth, err = signIn(cfg, pool, server.Box, server.Clock, log); err != nil {
			return err
		}
		if server.Connectors, err = connectors(ctx, cfg, pool, server.Box, server.Clock, server.Auth); err != nil {
			return err
		}
		server.AIOptions = ai.Options{AllowPrivateAddresses: cfg.AIAllowPrivateAddresses}
		// The API adds jobs and works none.
		if server.Queue, err = queue.New(pool, queue.Options{Logger: log}); err != nil {
			return err
		}
	}

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
	}()
	log.Info("api listening", "addr", cfg.HTTPAddr, "stub", cfg.StubAPI)
	if err := httpServer.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func work(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if err := cfg.Require("LUXORA_DATABASE_URL", "LUXORA_SECRET_KEY"); err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.CheckApplicationRole(ctx, pool); err != nil {
		return err
	}

	box, err := secrets.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	clock := core.SystemClock{}
	service, err := signIn(cfg, pool, box, clock, log)
	if err != nil {
		return err
	}
	conns, err := connectors(ctx, cfg, pool, box, clock, service)
	if err != nil {
		return err
	}

	// Which workers run, and what each is given, is in internal/app.
	workers := river.NewWorkers()
	periodic, err := app.Workers(workers, app.Deps{Pool: pool, Connectors: conns, Clock: clock, Log: log, Box: box,
		AlertWebhookURL: os.Getenv("LUXORA_ALERT_WEBHOOK_URL")})
	if err != nil {
		return err
	}
	client, err := queue.New(pool, queue.Options{Workers: workers, PeriodicJobs: periodic, Logger: log, AIWorkers: cfg.AIWorkers})
	if err != nil {
		return err
	}
	if err := client.Start(ctx); err != nil {
		return err
	}
	log.Info("worker started")
	<-ctx.Done()

	// Let running jobs finish. Jobs that are still waiting stay in the database.
	shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return client.Stop(shutdown)
}
