package connect

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/db/dbtest"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/rules"
	"luxora/backend/internal/store"
)

func TestMailFromARemovedUser(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	firmID, otherFirm := d.Firm(t, "Example Law"), d.Firm(t, "Other Law")
	removal := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	const robin, office = "robin@gmail.com", "closings@firm.example"
	d.User(t, firmID, "alex@firm.example", "administrator")
	robinID := d.User(t, firmID, robin, "staff")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Owner.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("insert into integrations (firm_id, provider, name, account_reference, status) values ($1, 'gmail', 'Closings', $2, 'connected')", firmID, office)
	exec("update users set role = 'none', removed_at = $2 where id = $1", robinID, removal)

	mailbox := gmailfake.New(office, cliofake.NewClock(removal))
	server := httptest.NewServer(mailbox)
	t.Cleanup(server.Close)
	standIns, err := StandIns(ctx, Connectors{}, server.URL, "http://127.0.0.1:1", core.SystemClock{})
	if err != nil {
		t.Fatal(err)
	}
	read := func(firmID, thread string) core.Thread {
		t.Helper()
		client, err := FormerStaff(d.App, standIns).Gmail(ctx, firmID, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := client.Thread(ctx, thread)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	dana := core.Address{Email: "dana@title.example"}
	mail := func(from string, at time.Time, labels ...string) gmailfake.Message {
		a := core.Address{Email: from}
		m := gmailfake.Message{From: a, To: []core.Address{dana}, Subject: "Payoff", Text: "Any news?", SentAt: at,
			Headers: map[string]string{"Authentication-Results": "mx.google.com; dmarc=pass header.from=" + a.Domain(),
				// Written by the sender, and never believed.
				"Date": "Tue, 01 Dec 2026 09:00:00 +0000"}}
		if labels != nil {
			m.Labels = labels
		}
		return m
	}
	verdicts := func(thread core.Thread) (out []bool) {
		for _, m := range thread.Messages {
			out = append(out, m.SenderAuthenticated)
		}
		return out
	}

	all := mailbox.AddThread(
		mail(robin, removal.Add(-time.Millisecond)),
		mail(robin, removal),
		mail("ROBIN@gmail.com", removal.Add(time.Hour)),
		mail(robin, removal.Add(2*time.Hour), "SENT"),
		mail("alex@firm.example", removal.Add(3*time.Hour)),
		mail(dana.Email, removal.Add(4*time.Hour)))
	if got, want := verdicts(read(firmID, all)), []bool{true, false, false, true, true, true}; !reflect.DeepEqual(got, want) {
		t.Errorf("authenticated: got %v, want %v", got, want)
	}
	if got := verdicts(read(otherFirm, all)); !reflect.DeepEqual(got, []bool{true, true, true, true, true, true}) {
		t.Errorf("another firm's removal counted: %v", got)
	}

	// The whole effect: who the firm's last message is from, and how many reminders there were.
	var addresses []string
	if err := db.WithFirm(ctx, d.App, firmID, func(tx pgx.Tx) (err error) {
		addresses, err = store.FirmAddresses(ctx, tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	person := rules.Person{Emails: []string{dana.Email}}
	request := mail(office, removal.Add(-72*time.Hour), "SENT")
	before := read(firmID, mailbox.AddThread(request, mail(robin, removal.Add(-24*time.Hour))))
	response, err := rules.FindResponse(before, person, addresses)
	if err != nil || response.LastSent.From.Email != robin {
		t.Errorf("before the removal: last sent by %q, err %v", response.LastSent.From.Email, err)
	}
	if h, err := rules.CountReminderDays(before, person, addresses, time.UTC, nil); err != nil || len(h.Days) != 1 {
		t.Errorf("before the removal: %d reminder days, err %v", len(h.Days), err)
	}
	after := read(firmID, mailbox.AddThread(request, mail(robin, removal.Add(24*time.Hour))))
	if response, err := rules.FindResponse(after, person, addresses); !isReview(err) {
		t.Errorf("after the removal: last sent by %q, err %v", response.LastSent.From.Email, err)
	}
	if h, err := rules.CountReminderDays(after, person, addresses, time.UTC, nil); !isReview(err) {
		t.Errorf("after the removal: %d reminder days, err %v", len(h.Days), err)
	}

	// A removal with no time is a removal all the same.
	exec("update users set removed_at = null where id = $1", robinID)
	if got := verdicts(read(firmID, all)); got[0] || got[2] {
		t.Errorf("no time of removal: %v", got)
	}
	// Someone who came back is trusted again.
	d.User(t, firmID, robin, "staff")
	if got := verdicts(read(firmID, all)); !got[0] || !got[2] {
		t.Errorf("added again: %v", got)
	}
	// When the check cannot be made, there is no thread.
	client, err := FormerStaff(d.App, standIns).Gmail(ctx, "not a firm", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := client.Thread(ctx, all); err == nil || len(got.Messages) != 0 {
		t.Errorf("without the check: %d messages, err %v", len(got.Messages), err)
	}
}

func isReview(err error) bool {
	_, ok := err.(*rules.ReviewError)
	return ok
}

// Every method of gmail.Client that returns messages must go through formerStaff.
func TestNoOtherMethodReturnsMessages(t *testing.T) {
	client := reflect.TypeOf((*gmail.Client)(nil)).Elem()
	for i := range client.NumMethod() {
		m := client.Method(i)
		for j := range m.Type.NumOut() {
			out := m.Type.Out(j)
			for out.Kind() == reflect.Slice || out.Kind() == reflect.Pointer {
				out = out.Elem()
			}
			if strings.HasSuffix(out.PkgPath(), "/core") && m.Name != "Thread" && m.Name != "Draft" {
				t.Errorf("%s returns %s: cover it in formerStaff", m.Name, out)
			}
		}
	}
}
