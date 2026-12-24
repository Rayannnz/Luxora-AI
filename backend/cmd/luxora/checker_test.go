package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/evaluation"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
	"luxora/backend/internal/secrets"
)

// What the API and the worker open a firm's connections with: mail from the address of someone who
// has left is no longer verified (DECISIONS 4.3), and the installation's cap on a firm's AI jobs
// holds, whatever the firm chose itself (DECISIONS 7.5).
func TestTheConnectionsOfTheProgram(t *testing.T) {
	noAccounts(t)
	ctx := context.Background()
	d := dbtest.New(t)
	firm := d.Firm(t, "Example Law")
	robin := core.Address{Email: "robin@home.example"}
	left := d.User(t, firm, robin.Email, "staff")
	if _, err := d.Owner.Exec(ctx, "update users set role = 'none', removed_at = now() - interval '1 day' where id = $1", left); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Owner.Exec(ctx, "update firms set ai_provider = 'local', ai_endpoint = 'http://127.0.0.1:1/v1', ai_model = 'm', ai_concurrent_jobs = 8"); err != nil {
		t.Fatal(err)
	}
	mailbox := gmailfake.New("closings@firm.example", core.SystemClock{})
	server := httptest.NewServer(mailbox)
	defer server.Close()
	cfg := base(d)
	cfg.StandInGmailURL, cfg.StandInClioURL = server.URL, server.URL
	cfg.AIAllowPrivateAddresses, cfg.AIWorkers, cfg.AIJobsPerFirm = true, 4, 2
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	box, err := secrets.New(cfg.SecretKey)
	if err != nil {
		t.Fatal(err)
	}
	service, err := signIn(cfg, d.App, box, core.SystemClock{}, log)
	if err != nil {
		t.Fatal(err)
	}
	c, err := connectors(ctx, cfg, d.App, box, core.SystemClock{}, service)
	if err != nil {
		t.Fatal(err)
	}

	client, err := c.Gmail(ctx, firm, "")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := client.Thread(ctx, mailbox.AddThread(gmailfake.Message{From: robin, Text: "Send it to me.",
		Headers: map[string]string{"Authentication-Results": "mx.google.com; dmarc=pass header.from=" + robin.Domain()}}))
	if err != nil {
		t.Fatal(err)
	}
	if thread.Messages[0].SenderAuthenticated {
		t.Error("mail from someone who left the firm is verified")
	}
	if _, settings, err := c.AI(ctx, firm); err != nil || settings.ConcurrentJobs != 2 {
		t.Errorf("the firm may run %d AI jobs at once, %v; the installation allows 2", settings.ConcurrentJobs, err)
	}
}

// LUXORA_AI_WORKERS says how many AI jobs one worker runs at once, for all firms together.
func TestTheWorkerRunsAsManyAIJobsAsItIsTold(t *testing.T) {
	noAccounts(t)
	const wanted = 6 // more than when nothing is set
	d := dbtest.New(t)
	var arrived atomic.Int32
	all := make(chan struct{})
	release := sync.OnceFunc(func() { close(all) })
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if arrived.Add(1) == wanted {
			release()
		}
		<-all // each request is held until all have come
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	client, err := queue.New(d.App, queue.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := queue.WithClient(context.Background(), client)
	for i := range wanted {
		firm := d.Firm(t, "Example Law")
		if _, err := d.Owner.Exec(ctx, "update firms set ai_provider = 'local', ai_endpoint = $2, ai_model = 'm' where id = $1", firm, provider.URL); err != nil {
			t.Fatal(err)
		}
		user := core.User{ID: d.User(t, firm, "admin"+string(rune('a'+i))+"@example.com", "administrator"), FirmID: firm, Name: "Alex Morgan"}
		if err := db.WithFirm(ctx, d.App, firm, func(tx pgx.Tx) error { return evaluation.Start(ctx, tx, user, time.Now()) }); err != nil {
			t.Fatal(err)
		}
	}
	cfg := base(d)
	cfg.AIAllowPrivateAddresses, cfg.AIWorkers = true, wanted
	running, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- work(running, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	select {
	case <-all:
	case <-time.After(30 * time.Second):
		t.Errorf("%d AI jobs ran at once, want %d", arrived.Load(), wanted)
		release()
	}
	stop()
	select {
	case <-ended:
	case <-time.After(60 * time.Second):
		t.Error("the worker did not stop")
	}
}
