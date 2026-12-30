package api

import (
	"strings"
	"testing"

	"luxora/backend/internal/testkit"
)

// switches reads the two switches of a firm's one Gmail mailbox.
const switches = "select send_reminders::text || ' ' || send_answers::text from integrations where firm_id = $1 and provider = 'gmail'"

// PRD FR-09: "The firm decides." Another firm's administrator decides for their own mailboxes
// only, whatever mailbox or firm the request names.
func TestAnotherFirmsAdministratorCannotSwitchThisFirm(t *testing.T) {
	s := newSite(t)
	const on = `{"reminders":true,"answers":true}`
	theirs := "/v1/connections/" + s.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Theirs') returning id::text", s.otherID) + "/sending"
	s.want(t, 204, "", otherAdmin, "PUT", theirs, on)
	s.want(t, 404, `"not_found"`, otherAdmin, "PUT", s.sendingPath(), on)
	s.call(t, otherAdmin, "PUT", theirs+"?firm="+s.FirmID+"&firm_id="+s.FirmID+"&id="+s.MailboxID, on)
	s.call(t, otherAdmin, "PUT", theirs, `{"reminders":true,"answers":true,"firmId":"`+s.FirmID+`","firm_id":"`+s.FirmID+`","id":"`+s.MailboxID+`"}`)
	if got := s.one(t, switches, s.FirmID); got != "false false" {
		t.Errorf("this firm's switches: %s", got)
	}
	if got := s.one(t, switches, s.otherID); got != "true true" {
		t.Errorf("the other firm's switches: %s", got)
	}
	if n := s.one(t, "select count(*)::text from audit_events where firm_id = $1 and event_type = 'settings.sending_changed'", s.FirmID); n != "0" {
		t.Errorf("%s records of the other firm's decision in this firm's audit log", n)
	}
}

// Whoever is refused changes nothing and leaves no record, in either direction: staff can switch
// sending neither on nor off.
func TestStaffCanSwitchSendingNeitherOnNorOff(t *testing.T) {
	s := newSite(t)
	for _, now := range []string{"false false", "true true"} {
		on := now == "true true"
		s.exec(t, "update integrations set send_reminders = $2, send_answers = $2 where id = $1", s.MailboxID, on)
		for _, body := range []string{`{"reminders":true,"answers":true}`, `{"reminders":false,"answers":false}`} {
			s.want(t, 403, "administrators_only", testkit.StaffEmail, "PUT", s.sendingPath(), body)
		}
		if got := s.one(t, switches, s.FirmID); got != now {
			t.Errorf("the switches went from %s to %s", now, got)
		}
	}
	if n := s.one(t, "select count(*)::text from audit_events where event_type = 'settings.sending_changed'"); n != "0" {
		t.Errorf("%s records of a change that was refused", n)
	}
}

// Each of the four choices is saved as given and recorded as given.
func TestEveryChoiceOfTheSwitchesIsSavedAndRecorded(t *testing.T) {
	s := newSite(t)
	for _, c := range []struct{ body, saved, recorded string }{
		{`{"reminders":true,"answers":false}`, "true false", "reminders on, answers off"},
		{`{"reminders":false,"answers":true}`, "false true", "reminders off, answers on"},
		{`{"reminders":true,"answers":true}`, "true true", "reminders on, answers on"},
		{`{"reminders":false,"answers":false}`, "false false", "reminders off, answers off"},
	} {
		s.want(t, 204, "", testkit.AdminEmail, "PUT", s.sendingPath(), c.body)
		if got := s.one(t, switches, s.FirmID); got != c.saved {
			t.Errorf("%s was saved as %s", c.body, got)
		}
		if line := read[[]auditLine](t, s, testkit.AdminEmail, "/v1/audit-events")[0]; !strings.Contains(line.Details, c.recorded) || line.Actor != testkit.AdminEmail {
			t.Errorf("%s was recorded as %+v", c.body, line)
		}
	}
}

// Other settings leave the switches alone: a form saved on another tab must not switch sending.
func TestOtherSettingsLeaveTheSwitchesAlone(t *testing.T) {
	s := newSite(t)
	s.exec(t, "update integrations set send_answers = true where id = $1", s.MailboxID)
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/business-hours",
		`{"timezone":"America/New_York","opensAt":"08:00","closesAt":"18:00","days":["mon","tue"]}`)
	s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/email-format",
		`{"signOffLine":"Example Law Desk","footer":"A footer.","followUpTaskRule":"follow up","reminderDays":3}`)
	if got := s.one(t, switches, s.FirmID); got != "false true" {
		t.Errorf("the switches are now %s", got)
	}
}

// A draft_check item without a draft in Gmail cannot be sent, so the screen must not promise it.
func TestAnItemWithoutADraftDoesNotSaySending(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.exec(t, "update integrations set send_answers = true where id = $1", s.MailboxID)
	type item struct{ ApprovalSends bool }
	if !read[item](t, s, testkit.StaffEmail, "/v1/review-items/"+s.check).ApprovalSends {
		t.Fatal("the item with a draft does not say that approving sends")
	}
	s.exec(t, "update review_items set payload = payload - 'gmailDraftId' where kind = 'draft_check'")
	if read[item](t, s, testkit.StaffEmail, "/v1/review-items/"+s.check).ApprovalSends {
		t.Error("an item without a draft says that approving sends")
	}
}
