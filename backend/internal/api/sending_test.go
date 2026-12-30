package api

import (
	"strings"
	"testing"

	"luxora/backend/internal/testkit"
)

type sendingSettings struct{ Reminders, Answers bool }

// sendingPath is where an administrator switches the sending of the firm's first mailbox.
func (s *site) sendingPath() string { return "/v1/connections/" + s.MailboxID + "/sending" }

// shown is what the Connections screen is told about a mailbox's two switches.
func (s *site) shown(t *testing.T, mailboxID string) sendingSettings {
	t.Helper()
	answer := read[struct {
		Connections []struct {
			ID                         string
			SendReminders, SendAnswers bool
		}
	}](t, s, testkit.AdminEmail, "/v1/connections")
	for _, c := range answer.Connections {
		if c.ID == mailboxID {
			return sendingSettings{c.SendReminders, c.SendAnswers}
		}
	}
	t.Fatalf("the connections do not list %s", mailboxID)
	return sendingSettings{}
}

// PRD FR-09: sending is the firm's own decision, made for each mailbox. It is off until an
// administrator switches it on, each kind by itself, and the audit log says who did and what it
// was set to.
func TestSendingIsSwitchedOnByAnAdministrator(t *testing.T) {
	s := newSite(t)
	if got := s.shown(t, s.MailboxID); got.Reminders || got.Answers {
		t.Fatalf("a new mailbox sends by itself: %+v", got)
	}

	s.want(t, 204, "", testkit.AdminEmail, "PUT", s.sendingPath(), `{"reminders":true,"answers":false}`)
	if got := s.shown(t, s.MailboxID); !got.Reminders || got.Answers {
		t.Errorf("after switching reminders on: %+v", got)
	}
	if s.one(t, switches, s.FirmID) != "true false" {
		t.Error("the mailbox's row does not hold the setting")
	}
	line := read[[]auditLine](t, s, testkit.AdminEmail, "/v1/audit-events")[0]
	if line.Event != "settings.sending_changed" || line.Actor != testkit.AdminEmail ||
		!strings.Contains(line.Details, "Automatic sending from Closings mailbox set: reminders on, answers off") {
		t.Errorf("audit record: %+v", line)
	}

	// Staff may not switch it.
	s.want(t, 403, "", testkit.StaffEmail, "PUT", s.sendingPath(), `{"reminders":true,"answers":true}`)
	if s.one(t, switches, s.FirmID) != "true false" {
		t.Error("a setting changed that nobody with the right to change it had saved")
	}

	s.want(t, 204, "", testkit.AdminEmail, "PUT", s.sendingPath(), `{"reminders":false,"answers":true}`)
	if got := s.shown(t, s.MailboxID); got.Reminders || !got.Answers {
		t.Errorf("after switching: %+v", got)
	}
}

// Each mailbox has its own two switches: the firm may let one send and keep another on drafts.
// Clio has none.
func TestEachMailboxHasItsOwnSwitches(t *testing.T) {
	s := newSite(t)
	bank := s.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Bank') returning id::text", s.FirmID)
	of := func(id string) string {
		return s.one(t, "select send_reminders::text || ' ' || send_answers::text from integrations where id = $1", id)
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/connections/"+bank+"/sending", `{"reminders":true}`)
	s.want(t, 204, "", testkit.AdminEmail, "PUT", s.sendingPath(), `{"answers":true}`)
	if of(bank) != "true false" || of(s.MailboxID) != "false true" {
		t.Errorf("the second mailbox: %s, the first: %s", of(bank), of(s.MailboxID))
	}
	if got := s.shown(t, bank); !got.Reminders || got.Answers {
		t.Errorf("the second mailbox as the screen is told: %+v", got)
	}
	s.want(t, 404, `"not_found"`, testkit.AdminEmail, "PUT", "/v1/connections/"+s.ClioID+"/sending", `{"reminders":true}`)
	if of(s.ClioID) != "false false" {
		t.Error("Clio got a switch")
	}
	records := s.one(t, "select string_agg(summary, ' / ' order by created_at, id) from audit_events where event_type = 'settings.sending_changed'")
	if records != "Automatic sending from Bank set: reminders on, answers off. / Automatic sending from Closings mailbox set: reminders off, answers on." {
		t.Errorf("audit records: %s", records)
	}
}

// Each switch is saved by itself. A page that has been open since before a colleague switched
// the answers off must not switch them on again when its reminders switch is used.
func TestOneSwitchIsSavedWithoutTouchingTheOther(t *testing.T) {
	s := newSite(t)
	setting := func() string { return s.one(t, switches, s.FirmID) }
	s.want(t, 204, "", testkit.AdminEmail, "PUT", s.sendingPath(), `{"answers":true}`)
	if setting() != "false true" {
		t.Fatalf("after answers on: %s", setting())
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", s.sendingPath(), `{"reminders":true}`)
	if setting() != "true true" {
		t.Fatalf("after reminders on: %s", setting())
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", s.sendingPath(), `{"answers":false}`)
	if setting() != "true false" {
		t.Fatalf("after answers off: %s", setting())
	}
	// The record says what both are now, not only what was asked.
	line := read[[]auditLine](t, s, testkit.AdminEmail, "/v1/audit-events")[0]
	if line.Event != "settings.sending_changed" || !strings.Contains(line.Details, "reminders on, answers off") {
		t.Errorf("audit record: %+v", line)
	}
}

// A body that names no switch, or does not say on or off, changes nothing: sending must never
// be switched on by a form that was sent half filled.
func TestSendingNeedsAClearAnswer(t *testing.T) {
	s := newSite(t)
	for body, field := range map[string]string{
		`{}`:                                     `"answers":"Choose on or off."`,
		`{"reminders":null}`:                     `"reminders":"Choose on or off."`,
		`{"reminders":null,"answers":null}`:      `"reminders":"Choose on or off."`,
		`{"reminders":"yes","answers":"always"}`: "",
		`{"reminders":1,"answers":1}`:            "",
	} {
		status, answer := s.call(t, testkit.AdminEmail, "PUT", s.sendingPath(), body)
		if status < 400 || status >= 500 || !strings.Contains(answer, field) {
			t.Errorf("%s: %d %s", body, status, answer)
		}
	}
	if s.one(t, switches, s.FirmID) != "false false" {
		t.Error("a refused form switched sending on")
	}
}

// The review screen must say that approving sends an email before a person approves. The API
// tells it: only for a draft, and only when the sending of answers is switched on for the
// mailbox the draft is in.
func TestAReviewItemSaysWhenApprovingSends(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	type item struct {
		ID, Kind      string
		ApprovalSends bool
	}
	sends := func() map[string]bool {
		out := map[string]bool{}
		for _, i := range read[[]item](t, s, testkit.StaffEmail, "/v1/review-items") {
			out[i.Kind] = out[i.Kind] || i.ApprovalSends
			if one := read[item](t, s, testkit.StaffEmail, "/v1/review-items/"+i.ID); one.ApprovalSends != i.ApprovalSends {
				t.Errorf("%s says %t in the list and %t alone", i.ID, i.ApprovalSends, one.ApprovalSends)
			}
		}
		return out
	}
	if got := sends(); len(got) == 0 || got["draft_check"] || got["clio_change"] {
		t.Fatalf("with sending off: %v", got)
	}
	s.exec(t, "update integrations set send_reminders = true where id = $1", s.MailboxID)
	if got := sends(); got["draft_check"] {
		t.Errorf("with only reminders on: %v", got)
	}
	// Another mailbox that sends its answers says nothing about a draft in this one.
	s.exec(t, "insert into integrations (firm_id, provider, name, send_answers) values ($1, 'gmail', 'Bank', true)", s.FirmID)
	if got := sends(); got["draft_check"] {
		t.Errorf("with answers on in another mailbox: %v", got)
	}
	s.exec(t, "update integrations set send_answers = true where id = $1", s.MailboxID)
	if got := sends(); !got["draft_check"] || got["clio_change"] || got["manual"] || got["unclear_match"] {
		t.Errorf("with answers on: %v", got)
	}
}
