package api

import (
	"strings"
	"testing"

	"luxora/backend/internal/testkit"
)

type sendingSettings struct {
	Sending struct{ Reminders, Answers bool }
}

// PRD FR-09: sending is the firm's own decision. It is off until an administrator switches it
// on, each kind by itself, and the audit log says who did and what it was set to.
func TestSendingIsSwitchedOnByAnAdministrator(t *testing.T) {
	s := newSite(t)
	if got := read[sendingSettings](t, s, testkit.AdminEmail, "/v1/settings").Sending; got.Reminders || got.Answers {
		t.Fatalf("a new firm sends by itself: %+v", got)
	}

	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/sending", `{"reminders":true,"answers":false}`)
	if got := read[sendingSettings](t, s, testkit.AdminEmail, "/v1/settings").Sending; !got.Reminders || got.Answers {
		t.Errorf("after switching reminders on: %+v", got)
	}
	if s.one(t, "select send_reminders::text || ' ' || send_answers::text from firms where id = $1", s.FirmID) != "true false" {
		t.Error("the firm's row does not hold the setting")
	}
	line := read[[]auditLine](t, s, testkit.AdminEmail, "/v1/audit-events")[0]
	if line.Event != "settings.sending_changed" || line.Actor != testkit.AdminEmail ||
		!strings.Contains(line.Details, "reminders on, answers off") {
		t.Errorf("audit record: %+v", line)
	}

	// Staff may not switch it, and the other firm's setting is its own.
	s.want(t, 403, "", testkit.StaffEmail, "PUT", "/v1/settings/sending", `{"reminders":true,"answers":true}`)
	if s.one(t, "select send_reminders::text || ' ' || send_answers::text from firms where id = $1", s.otherID) != "false false" ||
		s.one(t, "select send_answers::text from firms where id = $1", s.FirmID) != "false" {
		t.Error("a setting changed that nobody with the right to change it had saved")
	}

	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/sending", `{"reminders":false,"answers":true}`)
	if got := read[sendingSettings](t, s, testkit.AdminEmail, "/v1/settings").Sending; got.Reminders || !got.Answers {
		t.Errorf("after switching: %+v", got)
	}
}

// Each switch is saved by itself. A page that has been open since before a colleague switched
// the answers off must not switch them on again when its reminders switch is used.
func TestOneSwitchIsSavedWithoutTouchingTheOther(t *testing.T) {
	s := newSite(t)
	setting := func() string {
		return s.one(t, "select send_reminders::text || ' ' || send_answers::text from firms where id = $1", s.FirmID)
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/sending", `{"answers":true}`)
	if setting() != "false true" {
		t.Fatalf("after answers on: %s", setting())
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/sending", `{"reminders":true}`)
	if setting() != "true true" {
		t.Fatalf("after reminders on: %s", setting())
	}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/sending", `{"answers":false}`)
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
		status, answer := s.call(t, testkit.AdminEmail, "PUT", "/v1/settings/sending", body)
		if status < 400 || status >= 500 || !strings.Contains(answer, field) {
			t.Errorf("%s: %d %s", body, status, answer)
		}
	}
	if s.one(t, "select send_reminders::text || ' ' || send_answers::text from firms where id = $1", s.FirmID) != "false false" {
		t.Error("a refused form switched sending on")
	}
}

// The review screen must say that approving sends an email before a person approves. The API
// tells it: only for a draft, and only for a firm that switched the sending of answers on.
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
	s.exec(t, "update firms set send_reminders = true where id = $1", s.FirmID)
	if got := sends(); got["draft_check"] {
		t.Errorf("with only reminders on: %v", got)
	}
	s.exec(t, "update firms set send_answers = true where id = $1", s.FirmID)
	if got := sends(); !got["draft_check"] || got["clio_change"] || got["manual"] || got["unclear_match"] {
		t.Errorf("with answers on: %v", got)
	}
}
