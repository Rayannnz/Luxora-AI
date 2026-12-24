package rules

import (
	"testing"

	"luxora/backend/internal/core"
)

// PRD FR-10: the early hours of a day off are not "just before opening". Work that waits from a
// Saturday or Sunday morning starts on Monday.
func TestTheMorningOfADayOffWaitsForTheNextWorkingDay(t *testing.T) {
	h, err := NewBusinessHours(testFirm())
	if err != nil {
		t.Fatal(err)
	}
	for _, now := range []string{"2026-12-19 00:00", "2026-12-19 08:00", "2026-12-20 08:59"} {
		if got, want := h.NextOpening(at(now)), at("2026-12-21 09:00"); !got.Equal(want) {
			t.Errorf("next opening after %s: %s, want %s", now, got.In(newYork), want)
		}
	}
}

// Mail sent with blind copies only shows no recipient. The firm did write to somebody, so it is
// the message a follow-up starts from.
func TestAMessageWithBlindCopiesOnlyWasSent(t *testing.T) {
	m := mail("ask", mailbox, "", "2026-12-14 10:00")
	m.To = nil
	if !SentOutsideByFirm(m, []string{mailbox}) {
		t.Error("a sent message without a shown recipient does not count as sent")
	}
}

// PRD 6A step 3: who must answer comes before "for", and what is asked for after it. A role that
// the matter does not fill leaves the task to a person, also beside one that it does.
func TestWhoATaskIsAboutAndWhatFor(t *testing.T) {
	matter := core.Matter{ProviderID: "m"}
	contacts := []core.Contact{
		{ProviderID: "2", Name: "Marcus Harlow", IsClient: true},
		{ProviderID: "3", Name: "Calder Bank", Role: "Lender"},
	}
	if p, err := IdentifyPerson(testFirm(), "Follow up with client for lender letter", matter, contacts); err != nil || p.Name != "Marcus Harlow" {
		t.Errorf("a letter for the lender: %q, %v", p.Name, err)
	}
	if p, err := IdentifyPerson(testFirm(), "Follow up with client and title company", matter, contacts); !isReview(err) {
		t.Errorf("a title company the matter does not list: %q, %v, want review", p.Name, err)
	}
}

// Two customers of one internet provider are not one office. A stranger there must not pass for the
// person a follow-up waits for.
func TestCustomersOfAnInternetProviderAreNotOneOffice(t *testing.T) {
	for _, domain := range []string{"comcast.net", "verizon.net", "optonline.net", "att.net", "yahoo.com", "icloud.com", "aol.com", "outlook.com"} {
		if IsPersonAddress(Person{Emails: []string{"dana@" + domain}}, "stranger@"+domain) {
			t.Errorf("a stranger at %s was taken for the person's office", domain)
		}
	}
}
