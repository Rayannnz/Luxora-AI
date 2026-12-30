package api

import (
	"encoding/json"
	"strings"
	"testing"

	"luxora/backend/internal/core"
	"luxora/backend/internal/drafts"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/testkit"
)

// PRD 1.6, "who sent it": a conversation says for each of the firm's own emails who sent it,
// when that is proven, and says "unknown" when it is not. It never takes a name from a header
// that the writer could fill in.
func TestAConversationSaysWhoSentEachEmail(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	sent := func(text string, headers map[string]string, from core.Address) string {
		return s.Mailbox.AddMessage(s.threadID, gmailfake.Message{From: from, To: []core.Address{dana}, Subject: "Re: Survey", Text: text,
			Labels: []string{"SENT"}, Headers: headers})
	}
	sent("By a delegate.", map[string]string{"X-Google-Sender-Delegation": strings.ToUpper(testkit.StaffEmail) + " Trusted Delivery"}, office)
	sent("By a delegate who is no user.", map[string]string{"Sender": "Temp <temp@agency.example>"}, office)
	sent("As another address.", map[string]string{"Sender": testkit.MailboxAddress}, core.Address{Name: testkit.StaffEmail, Email: "info@firm.example"})
	approved := sent("Approved.", nil, office)
	automatic := sent("By the system.", nil, office)
	// A header names nobody on mail that arrived: anyone can write it.
	s.Mailbox.AddMessage(s.threadID, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: Survey", Text: "Arrived.",
		Headers: map[string]string{"X-Google-Sender-Delegation": testkit.StaffEmail + " Trusted Delivery", "Sender": testkit.AdminEmail}})

	// What the ledger holds about the two emails the system sent: one after an approval.
	approval := s.one(t, `insert into approvals (firm_id, review_item_id, reviewer_id, decision)
		select $1, id, $2, 'approve' from review_items where number = $3 returning id::text`, s.FirmID, s.StaffID, strings.TrimPrefix(s.check, "R-"))
	for key, row := range map[string][]any{"k-approved": {approved, drafts.Answer, approval}, "k-automatic": {automatic, drafts.Reminder, nil}} {
		s.exec(t, `insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, provider_response_reference, approval_id)
			values ($1, $2, 'gmail', $3, $4, 'succeeded', $5, $6)`, s.FirmID, row[1], s.threadID, key, row[0], row[2])
	}
	// The same message id in a sending of another firm says nothing here.
	s.exec(t, `insert into action_executions (firm_id, action_type, target_provider, target_record_id, idempotency_key, execution_status, provider_response_reference)
		values ($1, $2, 'gmail', $3, 'k-theirs', 'succeeded', $4)`, s.otherID, drafts.Answer, s.threadID, s.one(t, "select $1::text", approved))

	var item itemAnswer
	if err := json.Unmarshal([]byte(s.want(t, 200, "", testkit.StaffEmail, "GET", "/v1/review-items/"+s.change, nil)), &item); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range item.Thread {
		line := m.Body + ": nobody"
		if by := m.SentBy; by != nil {
			line = m.Body + ": " + by.How + " " + by.Name + " " + by.Address
		}
		got = append(got, line)
	}
	want := []string{
		"Please send the <b>survey</b>.: unknown  " + testkit.MailboxAddress, // a shared mailbox with no trace of the person
		"Next week.: nobody",
		"By a delegate.: delegation " + testkit.StaffEmail + " " + testkit.StaffEmail, // the test's users are named by their address
		"By a delegate who is no user.: delegation  temp@agency.example",
		"As another address.: unknown  info@firm.example", // the name in From is what somebody typed
		"Approved.: approved " + testkit.StaffEmail + " " + testkit.StaffEmail,
		"By the system.: automatic  ",
		"Arrived.: nobody",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("who sent each email:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
