package api

import (
	"encoding/json"
	"strings"
	"testing"

	"luxora/backend/internal/testkit"
)

// offered says, for each connection, what the Connections screen may offer: "name: delete" when
// the mailbox can be deleted now, "name: disconnect+delete" when it could be once disconnected.
func (s *site) offered(t *testing.T) string {
	t.Helper()
	var answer struct {
		Connections []struct {
			Name                                 string
			CanRemove, CanRemoveOnceDisconnected bool
		}
	}
	if err := json.Unmarshal([]byte(s.want(t, 200, "", testkit.AdminEmail, "GET", "/v1/connections", nil)), &answer); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range answer.Connections {
		switch {
		case c.CanRemove && c.CanRemoveOnceDisconnected:
			out = append(out, c.Name+": both at once")
		case c.CanRemove:
			out = append(out, c.Name+": delete")
		case c.CanRemoveOnceDisconnected:
			out = append(out, c.Name+": disconnect+delete")
		default:
			out = append(out, c.Name+": neither")
		}
	}
	return strings.Join(out, "; ")
}

// DECISIONS.md 5.8: "Disconnect and delete data" is the two existing requests one after the
// other. The API says beforehand whether the second would be allowed, by the same rule as for a
// mailbox that is already disconnected: the default mailbox goes only while no other is connected.
func TestAMailboxCanBeDisconnectedAndDeletedInOneStep(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	s.exec(t, "update integrations set credentials_encrypted = 'secret' where provider = 'gmail'")

	// One connected mailbox, the default: nothing else is connected, so it could go.
	if got := s.offered(t); got != "Closings mailbox: disconnect+delete; Clio: neither" {
		t.Fatalf("one mailbox: %s", got)
	}
	// A second connected mailbox. The default must now stay, and the second could go.
	bank := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference, credentials_encrypted)
		values ($1, 'gmail', 'Bank', 'connected', 'bank@firm.example', 'secret') returning id::text`, s.FirmID)
	s.exec(t, `insert into email_threads (firm_id, integration_id, provider_thread_id, subject, from_email, incoming_message_id, incoming_at, waiting, unread)
		values ($1, $2, 't-bank', 'In the bank mailbox', 'dana@pike-law.example', 'm-1', $3, true, true)`, s.FirmID, bank, morning)
	if got := s.offered(t); got != "Closings mailbox: neither; Bank: disconnect+delete; Clio: neither" {
		t.Fatalf("two mailboxes: %s", got)
	}
	// One that needs reconnecting can be disconnected too, and so offered the same.
	s.exec(t, "update integrations set status = 'needs_reconnecting' where id = $1", bank)
	if got := s.offered(t); got != "Closings mailbox: disconnect+delete; Bank: disconnect+delete; Clio: neither" {
		t.Fatalf("the second needs reconnecting: %s", got)
	}
	s.exec(t, "update integrations set status = 'connected' where id = $1", bank)

	// The two requests, as the screen sends them for the second mailbox.
	s.want(t, 409, `"connected"`, testkit.AdminEmail, "DELETE", "/v1/connections/"+bank, nil) // never in one request
	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/connections/"+bank+"/disconnect", nil)
	if got := s.offered(t); got != "Closings mailbox: disconnect+delete; Bank: delete; Clio: neither" {
		t.Errorf("after the first request: %s", got)
	}
	s.want(t, 204, "", testkit.AdminEmail, "DELETE", "/v1/connections/"+bank, nil)
	if got := s.one(t, "select count(*)::text from integrations where id = $1", bank) + s.one(t, "select count(*)::text from email_threads where provider_thread_id = 't-bank'"); got != "00" {
		t.Errorf("the mailbox and its data after both requests: %s", got)
	}
	log := s.want(t, 200, "", testkit.AdminEmail, "GET", "/v1/audit-events", nil)
	for _, line := range []string{"Bank was disconnected and its saved access was erased.", "Bank was deleted"} {
		if !strings.Contains(log, line) {
			t.Errorf("the audit log lacks %q", line)
		}
	}

	// When the second request is refused, the first has still happened: the mailbox is
	// disconnected, with everything that is kept about it. Here the default mailbox, while
	// another mailbox is connected: the screen does not offer it, and the API holds the rule.
	other := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference)
		values ($1, 'gmail', 'Post', 'connected', 'post@firm.example') returning id::text`, s.FirmID)
	before := s.one(t, "select count(*)::text from email_threads where integration_id = $1", s.MailboxID)
	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/connections/"+s.MailboxID+"/disconnect", nil)
	s.want(t, 409, `"is_default"`, testkit.AdminEmail, "DELETE", "/v1/connections/"+s.MailboxID, nil)
	if got := s.one(t, "select status from integrations where id = $1", s.MailboxID) + " " + s.one(t, "select count(*)::text from email_threads where integration_id = $1", s.MailboxID); got != "not_connected "+before || before == "0" {
		t.Errorf("after a refused delete: %s, with %s conversations before", got, before)
	}
	// With the other mailbox disconnected as well, the default can go.
	s.exec(t, "update integrations set status = 'not_connected' where id = $1", other)
	if got := s.offered(t); got != "Closings mailbox: delete; Post: delete; Clio: neither" {
		t.Errorf("no mailbox connected: %s", got)
	}
	// Neither request is for staff.
	s.want(t, 403, `"administrators_only"`, testkit.StaffEmail, "POST", "/v1/connections/"+other+"/disconnect", nil)
	s.want(t, 403, `"administrators_only"`, testkit.StaffEmail, "DELETE", "/v1/connections/"+other, nil)
}
