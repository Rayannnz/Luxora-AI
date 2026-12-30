package api

import (
	"strings"
	"testing"

	"luxora/backend/internal/testkit"
)

// PRD section 16, question 23: an administrator says which matters a mailbox handles, by the
// names of Clio matter fields. One field belongs to one mailbox.
func TestTheMattersOfAMailbox(t *testing.T) {
	s := newSite(t)
	const path = "/v1/connections/"
	fields := func(names ...string) map[string]any { return map[string]any{"fields": append([]string{}, names...)} }
	bank := s.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Bank') returning id::text", s.FirmID)
	theirs := s.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Theirs') returning id::text", s.otherID)
	saved := func(id string) string {
		return s.one(t, "select array_to_string(handles_fields, '|') from integrations where id = $1", id)
	}
	s.exec(t, "insert into daily_runs (firm_id, run_date, checked_at) values ($1, '2026-12-23', now())", s.FirmID)

	s.want(t, 403, "", testkit.StaffEmail, "PUT", path+bank+"/matters", fields("BANK CLOSING"))
	s.want(t, 404, "", otherAdmin, "PUT", path+bank+"/matters", fields("BANK CLOSING"))
	s.want(t, 404, "", testkit.AdminEmail, "PUT", path+s.ClioID+"/matters", fields("BANK CLOSING"))
	s.want(t, 422, `"fields":"A field is in the list twice."`, testkit.AdminEmail, "PUT", path+bank+"/matters", fields("Refinance", " REFINANCE "))
	s.want(t, 422, `"fields":"Keep each field name under 200 characters."`, testkit.AdminEmail, "PUT", path+bank+"/matters", fields(strings.Repeat("x", 201)))
	if got := saved(bank); got != "" {
		t.Fatalf("a refused form was saved: %q", got)
	}

	// Saved as typed, without the spaces around it and without empty lines.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path+bank+"/matters", fields(" Bank Closing ", "", "REFINANCE"))
	if got := saved(bank); got != "Bank Closing|REFINANCE" {
		t.Errorf("saved %q", got)
	}
	s.want(t, 200, `"name":"Bank","account":null,"status":"not_connected","note":null,"permissions":[],"lastCheckedAt":null,"checkedEvery":"Checked every 60 seconds","isDefault":false,"handlesFields":["Bank Closing","REFINANCE"]`,
		testkit.AdminEmail, "GET", "/v1/connections", nil)
	// The follow-up monitor compares the tasks at its next tick, not a quarter of an hour later.
	if n := s.one(t, "select count(*)::text from daily_runs where firm_id = $1 and checked_at is null", s.FirmID); n != "1" {
		t.Error("the monitor was not told to look")
	}

	// One field, one mailbox, whatever the capitals. Another firm may use the same name.
	s.want(t, 422, `"fields":"Another mailbox already handles Bank Closing."`, testkit.AdminEmail, "PUT", path+s.MailboxID+"/matters", fields("bank closing"))
	if got := saved(s.MailboxID); got != "" {
		t.Errorf("the default mailbox got %q", got)
	}
	s.want(t, 204, "", otherAdmin, "PUT", path+theirs+"/matters", fields("BANK CLOSING"))
	// The mailbox itself may keep its field, and the default mailbox may handle fields too.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path+bank+"/matters", fields("BANK CLOSING"))
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path+s.MailboxID+"/matters", fields("Refinance"))

	// An empty list takes every field away.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path+bank+"/matters", fields())
	if got := saved(bank); got != "" {
		t.Errorf("after emptying: %q", got)
	}
	// A form that changes nothing leaves no record.
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path+bank+"/matters", fields())

	records := s.one(t, "select string_agg(summary, ' / ' order by created_at, id) from audit_events where event_type = 'mailbox.matters_changed' and firm_id = $1", s.FirmID)
	if records != "Bank now handles the matters with Yes in: Bank Closing, REFINANCE. / Bank now handles the matters with Yes in: BANK CLOSING. / "+
		"Closings mailbox now handles the matters with Yes in: Refinance. / Bank no longer handles matters by a Clio field." {
		t.Errorf("audit records: %s", records)
	}
}
