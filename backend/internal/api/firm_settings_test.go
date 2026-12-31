package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/evaluation"
	"luxora/backend/internal/testkit"
)

// evaluated saves a finished evaluation of the firm's provider, with this model and address.
func (s *site) evaluated(t *testing.T, model, endpoint string) {
	t.Helper()
	s.exec(t, `insert into ai_evaluations (firm_id, provider, endpoint, model, status, total, answered, passed, started_at, finished_at)
		select id, ai_provider, $2, $3, 'finished', 12, 12, 11, '2026-12-19T15:00:00Z', '2026-12-19T15:09:00Z' from firms where id = $1`,
		s.FirmID, endpoint, model)
}

func TestClioSettings(t *testing.T) {
	s := newSite(t)
	const path = "/v1/settings/clio"
	form := func(changes map[string]any) map[string]any {
		body := map[string]any{"lawFirmName": " OTHER SIDE ", "lawFirmEmail": "OTHER EMAIL", "lawFirmTelephone": "", "titleCompany": "TITLE COMPANY",
			"lenderAttorney": "LENDER ATTORNEY", "specialInstructions": "SPECIAL INSTRUCTIONS", "dead": "INACTIVE FILE", "bankClosing": "BANK CLOSING",
			"attorneyRoles": []string{" Opposing Counsel "}, "gmailPollSeconds": 120}
		maps.Copy(body, changes)
		return body
	}
	for name, c := range map[string]struct {
		field string
		value any
	}{
		"name too long":        {"dead", strings.Repeat("x", 201)},
		"one field used twice": {"bankClosing", "inactive file"},
		"no roles":             {"attorneyRoles", []string{}},
		"roles missing":        {"attorneyRoles", nil},
		"a role of no letters": {"attorneyRoles", []string{"Seller Attorney", " - "}},
		"a role twice":         {"attorneyRoles", []string{"Seller Attorney", "seller attorney "}},
		"a role too long":      {"attorneyRoles", []string{strings.Repeat("x", 101)}},
		"below a minute":       {"gmailPollSeconds", 59},
		"above an hour":        {"gmailPollSeconds", 3601},
		"a fraction":           {"gmailPollSeconds", 60.5},
		"no number":            {"gmailPollSeconds", nil},
	} {
		status, answer := s.call(t, testkit.AdminEmail, "PUT", path, form(map[string]any{c.field: c.value}))
		var body errorBody
		if err := json.Unmarshal([]byte(answer), &body); err != nil {
			t.Fatal(err)
		}
		if status != 422 || len(body.Error.Fields) != 1 || body.Error.Fields[c.field] == "" {
			t.Errorf("%s: %d %s", name, status, answer)
		}
	}
	if firm := s.Firm(t); firm.CustomFieldNames["dead"] != "DEAD" || firm.GmailPollSeconds != 60 {
		t.Fatalf("a refused form was saved: %+v", firm)
	}

	s.want(t, 403, "", testkit.StaffEmail, "PUT", path, form(nil))
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path, form(nil))
	firm := s.Firm(t)
	if firm.CustomFieldNames["dead"] != "INACTIVE FILE" || firm.CustomFieldNames["law_firm_name"] != "OTHER SIDE" || firm.CustomFieldNames["law_firm_telephone"] != "" ||
		len(firm.CustomFieldNames) != 8 || len(firm.AttorneyRoles) != 1 || firm.AttorneyRoles[0] != "Opposing Counsel" || firm.GmailPollSeconds != 120 {
		t.Errorf("saved: %+v", firm)
	}
	s.want(t, 200, `"dead":"INACTIVE FILE","bankClosing":"BANK CLOSING","attorneyRoles":["Opposing Counsel"],"gmailPollSeconds":120}`, testkit.AdminEmail, "GET", "/v1/settings", nil)
	// The record names what changed and holds no value.
	record := s.one(t, "select summary from audit_events where event_type = 'settings.clio_changed'")
	if record != "Clio settings saved. The names of the custom fields changed. The attorney roles changed. How often Gmail is checked changed." {
		t.Errorf("audit record: %s", record)
	}
}

func TestMailboxes(t *testing.T) {
	s := newSite(t)
	const path = "/v1/connections"
	name := func(n string) map[string]string { return map[string]string{"name": n} }
	idOf := func(n string) string { return s.one(t, "select id::text from integrations where name = $1", n) }
	sender := func(firmID string) string {
		return s.one(t, "select coalesce(string_agg(name, ', '), '') from integrations where is_default and firm_id = $1", firmID)
	}

	s.want(t, 422, `"name":`, testkit.AdminEmail, "POST", path, name(" "))
	s.want(t, 422, `"name":`, testkit.AdminEmail, "POST", path, name(strings.Repeat("x", 101)))
	s.want(t, 422, `"name":`, testkit.AdminEmail, "POST", path, name("closings MAILBOX"))
	s.want(t, 403, "", testkit.StaffEmail, "POST", path, name("Bank"))
	s.want(t, 204, "", testkit.AdminEmail, "POST", path, name(" Bank "))
	bank := idOf("Bank")
	s.want(t, 200, `"name":"Bank","account":null,"status":"not_connected","note":null,"permissions":[],"lastCheckedAt":null,"checkedEvery":"Checked every 60 seconds","isDefault":false,"handlesFields":[],"sendReminders":false,"sendAnswers":false,"canRemove":true`,
		testkit.AdminEmail, "GET", path, nil)

	// Another firm can have the same name, sees only its own, and changes nothing here.
	s.want(t, 204, "", otherAdmin, "POST", path, name("Closings mailbox"))
	if got := sender(s.otherID); got != "Closings mailbox" {
		t.Errorf("a firm's first mailbox must send its reminders, got %q", got)
	}
	s.want(t, 404, "", otherAdmin, "PUT", path+"/"+bank+"/name", name("Stolen"))
	s.want(t, 404, "", otherAdmin, "POST", path+"/"+s.MailboxID+"/make-default", nil)
	s.want(t, 404, "", otherAdmin, "DELETE", path+"/"+bank, nil)

	s.want(t, 422, `"name":`, testkit.AdminEmail, "PUT", path+"/"+bank+"/name", name("Closings mailbox"))
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path+"/"+bank+"/name", name("BANK"))
	s.want(t, 404, "", testkit.AdminEmail, "PUT", path+"/"+s.ClioID+"/name", name("Not Clio"))
	s.want(t, 404, "", testkit.AdminEmail, "DELETE", path+"/"+s.ClioID, nil)
	s.want(t, 404, "", testkit.AdminEmail, "POST", path+"/"+s.ClioID+"/make-default", nil)

	// Exactly one mailbox sends reminders, also when two are chosen at the same moment.
	s.want(t, 409, `"not_connected"`, testkit.AdminEmail, "POST", path+"/"+bank+"/make-default", nil)
	s.exec(t, "update integrations set status = 'connected', account_reference = 'bank@firm.example' where id = $1", bank)
	s.want(t, 204, "", testkit.AdminEmail, "POST", path+"/"+bank+"/make-default", nil)
	if got := sender(s.FirmID); got != "BANK" {
		t.Errorf("reminders are sent from %q", got)
	}
	var group sync.WaitGroup
	for _, id := range []string{bank, s.MailboxID, bank, s.MailboxID} {
		group.Go(func() { s.want(t, 204, "", testkit.AdminEmail, "POST", path+"/"+id+"/make-default", nil) })
	}
	group.Wait()
	if n := s.one(t, "select count(*)::text from integrations where is_default and firm_id = $1", s.FirmID); n != "1" {
		t.Errorf("%s mailboxes send reminders", n)
	}
	s.want(t, 204, "", testkit.AdminEmail, "POST", path+"/"+s.MailboxID+"/make-default", nil)

	// Only a mailbox that is not connected can go. TestDeletingAMailboxDeletesItsData has the rest.
	s.want(t, 409, `"connected"`, testkit.AdminEmail, "DELETE", path+"/"+bank, nil)
	s.want(t, 409, `"connected"`, testkit.AdminEmail, "DELETE", path+"/"+s.MailboxID, nil)
	s.want(t, 204, "", testkit.AdminEmail, "POST", path, name("Mistake"))
	s.want(t, 403, "", testkit.StaffEmail, "DELETE", path+"/"+idOf("Mistake"), nil)
	s.want(t, 204, "", testkit.AdminEmail, "DELETE", path+"/"+idOf("Mistake"), nil)
	// One that was connected before goes too, once it is disconnected.
	s.exec(t, "update integrations set status = 'not_connected' where id = $1", bank)
	s.want(t, 204, "", testkit.AdminEmail, "DELETE", path+"/"+bank, nil)
	if n := s.one(t, "select count(*)::text from integrations where name in ('Mistake', 'BANK')"); n != "0" {
		t.Error("a mailbox was not removed")
	}
	if kinds := s.one(t, "select string_agg(distinct event_type, ' ' order by event_type) from audit_events where firm_id = $1", s.FirmID); kinds != "mailbox.added mailbox.made_default mailbox.removed mailbox.renamed" {
		t.Errorf("audit records: %s", kinds)
	}
}

const evaluationPath = "/v1/settings/ai/evaluation"

// runs reads the evaluations as the settings screen gets them.
func (s *site) runs(t *testing.T, email string) []evaluation.Run {
	t.Helper()
	var answer struct{ AIEvaluations []evaluation.Run }
	if err := json.Unmarshal([]byte(s.want(t, 200, "", email, "GET", "/v1/settings", nil)), &answer); err != nil {
		t.Fatal(err)
	}
	return answer.AIEvaluations
}

func (s *site) startEvaluationWorker(t *testing.T) {
	workers := river.NewWorkers()
	evaluation.Register(workers, evaluation.Deps{Pool: s.DB.App, Connectors: s.Connectors, Clock: s.Clock, Log: slog.New(slog.NewTextHandler(&s.log, nil))})
	s.StartWorkers(t, workers)
}

func TestAnEvaluationRunsOnce(t *testing.T) {
	s := newSite(t)
	s.want(t, 403, "", testkit.StaffEmail, "POST", evaluationPath, nil)
	s.want(t, 409, `"not_configured"`, otherAdmin, "POST", evaluationPath, nil)
	s.want(t, 204, "", testkit.AdminEmail, "POST", evaluationPath, nil)
	s.want(t, 409, `"already_running"`, testkit.AdminEmail, "POST", evaluationPath, nil)
	if runs := s.runs(t, testkit.AdminEmail); len(runs) != 1 || runs[0].Status != "running" || runs[0].Total != 12 || !runs[0].Current {
		t.Fatalf("while it waits: %+v", runs)
	}
	if args := s.one(t, "select string_agg(k, ' ' order by k) from river.river_job, jsonb_object_keys(args) k where queue = 'ai'"); args != "evaluation_id firm_id" {
		t.Errorf("job arguments: %s", args)
	}

	// The firm's one AI slot is taken, so nothing is asked.
	slot, ok, err := ai.AcquireSlot(context.Background(), s.DB.App, s.FirmID, s.Firm(t).AI)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	s.startEvaluationWorker(t)
	s.WaitForJobs(t)
	if len(s.AI.Requests()) != 0 || s.Jobs(t, "ai_evaluation", "scheduled") != 1 {
		t.Fatalf("%d requests without a slot", len(s.AI.Requests()))
	}
	if err := slot.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.RunWaitingJobsNow(t)
	s.WaitForJobs(t)

	runs := s.runs(t, testkit.AdminEmail)
	if len(runs) != 1 || runs[0].Status != "finished" || runs[0].Answered != 12 || runs[0].Passed == 0 || runs[0].Passed == 12 || runs[0].FinishedAt == nil ||
		runs[0].Model != "stand-in" || runs[0].Provider != "local" || !strings.HasPrefix(runs[0].Endpoint, "http") {
		t.Fatalf("the result: %+v", runs)
	}
	if n := len(s.AI.Requests()); n != 12 {
		t.Errorf("%d requests, want one for each case", n)
	}
	finished := "select count(*)::text from audit_events where event_type = 'ai.evaluation_finished'"
	if s.one(t, finished) != "1" || s.one(t, "select count(*)::text from ai_leases") != "0" || s.one(t, "select count(*)::text from ai_calls") != "12" {
		t.Error("want one audit record, no slot in use and twelve recorded calls")
	}

	// The same job again changes nothing.
	s.exec(t, "update river.river_job set state = 'available', finalized_at = null, scheduled_at = now() where kind = 'ai_evaluation'")
	s.WaitForJobs(t)
	if s.one(t, finished) != "1" || len(s.AI.Requests()) != 12 {
		t.Error("the result was saved twice")
	}

	// Another firm sees none of it.
	if other := s.runs(t, otherAdmin); len(other) != 0 {
		t.Errorf("the other firm sees %+v", other)
	}

	// The result is kept but out of date once the model changes, and counts again with the old one.
	s.exec(t, "update firms set ai_model = 'another' where id = $1", s.FirmID)
	if runs = s.runs(t, testkit.AdminEmail); len(runs) != 1 || runs[0].Current {
		t.Errorf("after a change: %+v", runs)
	}
}

func TestAnEvaluationThatCannotFinish(t *testing.T) {
	start := func(t *testing.T) *site {
		s := newSite(t)
		s.evaluated(t, "stand-in", s.Firm(t).AI.Endpoint)
		s.want(t, 204, "", testkit.AdminEmail, "POST", evaluationPath, nil)
		return s
	}
	check := func(t *testing.T, s *site, problem string) {
		t.Helper()
		// The latest finished run still shows beside the failed one.
		runs := s.runs(t, testkit.AdminEmail)
		if len(runs) != 2 || runs[0].Status != "failed" || !strings.Contains(runs[0].Problem, problem) || runs[1].Status != "finished" {
			t.Errorf("got %+v, want a failed run with %q", runs, problem)
		}
	}
	t.Run("the provider is changed meanwhile", func(t *testing.T) {
		s := start(t)
		s.exec(t, "update firms set ai_model = 'another' where id = $1", s.FirmID)
		s.startEvaluationWorker(t)
		s.WaitForJobs(t)
		check(t, s, "was changed")
		if len(s.AI.Requests()) != 0 {
			t.Error("the new provider was asked")
		}
	})
	t.Run("the provider cannot be reached", func(t *testing.T) {
		s := newSite(t)
		gone := httptest.NewServer(nil)
		gone.Close()
		s.exec(t, "update firms set ai_endpoint = $2 where id = $1", s.FirmID, gone.URL)
		s.evaluated(t, "stand-in", gone.URL)
		s.want(t, 204, "", testkit.AdminEmail, "POST", evaluationPath, nil)
		s.startEvaluationWorker(t)
		for deadline := time.Now().Add(30 * time.Second); s.Jobs(t, "ai_evaluation", "completed") == 0; {
			if time.Now().After(deadline) {
				t.Fatal("the job did not end")
			}
			s.RunWaitingJobsNow(t)
			s.WaitForJobs(t)
		}
		check(t, s, "could not be reached")
		if n := s.one(t, "select count(*)::text from audit_events where event_type = 'ai.evaluation_failed'"); n != "1" {
			t.Errorf("%s audit records", n)
		}
	})
	t.Run("the worker was killed", func(t *testing.T) {
		s := start(t)
		s.exec(t, "update river.river_job set state = 'discarded', finalized_at = now()")
		check(t, s, "stopped unexpectedly")
		s.Clock.Advance(time.Minute)
		s.want(t, 204, "", testkit.AdminEmail, "POST", evaluationPath, nil) // it does not block a new one
		if runs := s.runs(t, testkit.AdminEmail); runs[0].Status != "running" {
			t.Errorf("got %+v", runs)
		}
	})
}
