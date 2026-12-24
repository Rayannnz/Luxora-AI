package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
)

// The firm marks its dead matters in a field with another name than the settings say.
func TestTheFieldForDeadMattersIsRenamed(t *testing.T) {
	s, o := newSystem(t)
	const old, renamed = "DEAD", "INACTIVE FILE"
	fields := func(f followUp, number, inOld, inNew string) {
		o.clio.AddMatter(core.Matter{ProviderID: f.matter, DisplayNumber: number,
			CustomFields: []core.CustomField{{Name: old, Value: inOld}, {Name: renamed, Value: inNew}}})
	}
	alive := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	fields(alive, "2026-0101", "Yes", "No")
	s.begin(wednesday + " 09:00")
	if r := o.report(); len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "excluded_matter" || len(o.drafts()) != 0 {
		t.Fatalf("with the old name: %+v", r)
	}

	var settings struct{ Clio map[string]any }
	s.read(o.admin, "/v1/settings", &settings)
	settings.Clio["dead"] = renamed
	s.want(204, "", o.admin, "PUT", "/v1/settings/clio", settings.Clio)
	dead := o.followUp(wednesday, "2026-0102", priya, "title report", 2)
	fields(dead, "2026-0102", "No", "Yes")
	s.pass(15 * time.Minute)

	r := o.report()
	if len(r.Reminders) != 1 || !strings.HasPrefix(r.Reminders[0].Matter, "2026-0101") ||
		len(r.Exceptions) != 1 || r.Exceptions[0].Kind != "excluded_matter" || !strings.HasPrefix(r.Exceptions[0].Matter, "2026-0102") {
		t.Errorf("with the new name: %+v", r)
	}
	o.draftIn(alive.thread, taskLabel)
	if n := len(o.drafts()); n != 1 {
		t.Errorf("%d drafts, want none for the dead matter", n)
	}
	o.wantStory("settings.clio_changed", "gmail.create_draft")
}

func TestRemindersMoveToAnotherMailbox(t *testing.T) {
	s, o := newSystem(t)
	// A second mailbox of the firm. Connecting one through the API is part of
	// TestANewFirmFromSignInToItsFirstReport.
	second := gmailfake.New("bank@firm.example", s.world.Clock)
	for range 50 {
		second.AddThread() // so that its ids are not those of the first mailbox: the stand-ins count alike
	}
	second.AddLabel(taskLabel)
	second.AddLabel(mailLabel)
	_, url := newDoor(t, second)
	s.exec(`insert into integrations (firm_id, provider, name, account_reference, status) values ($1, 'gmail', 'Bank mailbox', 'bank@firm.example', 'connected')`, o.id)
	secondID := s.text("select id::text from integrations where name = 'Bank mailbox'")
	conns, err := connect.StandIns(context.Background(), connect.Connectors{}, url, url, s.world.Clock)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := conns.Gmail(context.Background(), o.id, secondID)
	s.mailboxes[o.id+"/"+secondID] = client

	first := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin(wednesday + " 09:00")
	o.draftIn(first.thread, taskLabel)

	s.want(403, "administrators_only", o.staff, "POST", "/v1/connections/"+secondID+"/send-reminders", nil)
	s.want(204, "", o.admin, "POST", "/v1/connections/"+secondID+"/send-reminders", nil)
	for _, c := range o.connections() {
		if c.SendsReminders != (c.ID == secondID) {
			t.Errorf("%s sends reminders: %t", c.Name, c.SendsReminders)
		}
	}
	next := o.followUpIn(second, wednesday, "2026-0102", priya, "title report", 2)
	s.pass(15 * time.Minute)
	drafts := o.draftsIn(second)
	if len(drafts) != 1 || drafts[0].ThreadID != next.thread || len(o.drafts()) != 1 {
		t.Errorf("%d drafts in the new mailbox, %d in the old one", len(drafts), len(o.drafts()))
	}
	if r := o.report(); len(r.Reminders) != 2 || len(r.Errors)+len(r.Exceptions) != 0 {
		t.Errorf("the report: %+v", r)
	}

	// A reply in the new mailbox is noticed there. The monitor leaves two minutes between two
	// looks at one follow-up.
	second.AddMessage(next.thread, letterFrom(o, priya, "Attached.", wednesday+" 09:17"))
	s.pass(3 * time.Minute)
	if r := o.report(); len(r.Responses) != 1 || len(r.Reminders) != 1 {
		t.Errorf("after a reply in the new mailbox: %+v", r)
	}
	if left := o.draftsIn(second); len(left) != 1 || o.labelsOf(second, left[0])[0] != mailLabel {
		t.Errorf("the drafts in the new mailbox: %+v", left)
	}
}

// The administrator changes the AI provider, and then runs the evaluation set against it.
func TestAnotherAIProviderIsChosenAndEvaluated(t *testing.T) {
	s, o := newSystem(t)
	first := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	s.begin(wednesday + " 09:00")
	o.draftIn(first.thread, taskLabel)
	before := len(o.ai.Requests())

	cloud := aifake.New()
	_, url := newDoor(t, cloud)
	s.want(204, "", o.admin, "PUT", "/v1/settings/ai", map[string]any{"provider": "openai", "endpoint": url + "/v1", "model": "cloud-model",
		"apiKey": "sk-invented", "timeoutSeconds": 30, "contextTokens": 16384, "concurrentJobs": 1})
	second := o.followUp(wednesday, "2026-0102", priya, "title report", 2)
	s.pass(15 * time.Minute)
	o.draftIn(second.thread, taskLabel)
	asked := cloud.Requests()
	if len(o.ai.Requests()) != before || len(asked) != 1 || asked[0].Model != "cloud-model" || asked[0].Authorization != "Bearer sk-invented" {
		t.Errorf("%d new questions to the old provider, %d to the new one", len(o.ai.Requests())-before, len(asked))
	}

	type run struct {
		Status, Provider, Model string
		Total, Answered, Passed int
		Current                 bool
	}
	runs := func() []run {
		var settings struct{ AIEvaluations []run }
		body := s.want(200, "", o.admin, "GET", "/v1/settings", nil)
		if err := json.Unmarshal(body, &settings); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "sk-invented") {
			t.Error("the key is in the settings the API gives")
		}
		return settings.AIEvaluations
	}
	s.want(403, "administrators_only", o.staff, "POST", "/v1/settings/ai/evaluation", nil)
	s.want(204, "", o.admin, "POST", "/v1/settings/ai/evaluation", nil)
	s.settle()
	got := runs()
	if len(got) != 1 || got[0].Status != "finished" || got[0].Total == 0 || got[0].Answered != got[0].Total || got[0].Passed == 0 ||
		got[0].Model != "cloud-model" || !got[0].Current {
		t.Errorf("the evaluation: %+v", got)
	}
	if n := len(cloud.Requests()); n < 1+got[0].Total {
		t.Errorf("%d questions to the provider for %d cases", n, got[0].Total)
	}
	o.wantStory("settings.ai_provider_changed", "ai.evaluation_started", "ai.evaluation_finished")
	for _, e := range o.story() {
		if e.Event == "settings.ai_provider_changed" && (e.Actor != o.admin || !strings.Contains(e.Details, "from local to openai")) {
			t.Errorf("the audit log says %+v", e)
		}
	}
}
