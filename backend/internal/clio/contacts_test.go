package clio_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
)

func listed(contacts []core.DirectoryContact) string {
	var out []string
	for _, c := range contacts {
		who := c.Name
		if c.IsClient {
			who += " (client)"
		}
		out = append(out, who+" "+strings.Join(c.Emails, ","))
	}
	return strings.Join(out, " | ")
}

// The lists of priority contacts and VIP clients are lists of addresses taken from Clio's
// address book (DECISIONS.md 16.6): a contact without a usable address is never one of them.
func TestContactsOfTheAddressBook(t *testing.T) {
	client, fake, _ := setup(t)
	matter := fake.AddMatter(core.Matter{DisplayNumber: "2026-0001", Description: "Ibarra sale", Status: "Open"})
	ibarra := fake.SetClient(matter, core.Contact{Name: "Rosa Ibarra", Email: "Rosa@Ibarra.example"})
	fake.SetMoreEmails(ibarra, "rosa.ibarra@work.example", "ROSA@ibarra.example", "not an address", " ")
	fake.AddRelatedContact(matter, core.Contact{Name: "Tomas Varga", Role: "Buyer Attorney", Email: "tomas@varga-law.example"})
	closed := fake.AddMatter(core.Matter{DisplayNumber: "2019-0007", Description: "Okafor sale", Status: "Closed"})
	fake.SetClient(closed, core.Contact{Name: "Ada Okafor", Email: "ada@okafor.example"})
	// A client without an address, one whose only address is none, and a lender whom no matter names.
	silent := fake.AddMatter(core.Matter{DisplayNumber: "2026-0002", Description: "Whitcombe sale", Status: "Open"})
	fake.SetClient(silent, core.Contact{Name: "Sam Whitcombe"})
	fake.AddContact(core.Contact{Name: "Typed Wrongly", IsClient: true, Email: "nobody at example"})
	lender := fake.AddContact(core.Contact{Name: "First Example Bank", Email: "closings@first-bank.example"})

	const (
		ada    = "Ada Okafor (client) ada@okafor.example"
		bank   = "First Example Bank closings@first-bank.example"
		rosa   = "Rosa Ibarra (client) rosa@ibarra.example,rosa.ibarra@work.example"
		varga  = "Tomas Varga tomas@varga-law.example"
		byName = ada + " | " + bank + " | " + rosa + " | " + varga
	)
	for _, c := range []struct {
		filter clio.ContactFilter
		want   string
	}{
		// Each address once, in lower case, the main one first. By name.
		{clio.ContactFilter{}, byName},
		// A client of a closed matter is a client.
		{clio.ContactFilter{ClientsOnly: true}, ada + " | " + rosa},
		{clio.ContactFilter{Query: "varga"}, varga},
		// Found by an address that is not the main one.
		{clio.ContactFilter{Query: "work.example"}, rosa},
		{clio.ContactFilter{Query: "whitcombe"}, ""},
		{clio.ContactFilter{ClientsOnly: true, Query: "bank"}, ""},
		{clio.ContactFilter{IDs: []string{lender, ibarra}}, bank + " | " + rosa},
		{clio.ContactFilter{Limit: 2}, ada + " | " + bank},
	} {
		got, err := client.Contacts(context.Background(), c.filter)
		if err != nil || listed(got) != c.want {
			t.Errorf("%+v:\n got %s\nwant %s (%v)", c.filter, listed(got), c.want, err)
		}
	}

	if _, err := client.Contacts(context.Background(), clio.ContactFilter{IDs: []string{"abc"}}); err == nil {
		t.Error("an id that is no number was asked for")
	}
	// Clio refusing is an error, never an empty address book.
	fake.Forbid("contacts")
	if got, err := client.Contacts(context.Background(), clio.ContactFilter{ClientsOnly: true}); !errors.Is(err, clio.ErrForbidden) || got != nil {
		t.Errorf("without the permission: %v, %v", got, err)
	}
}

// A firm has more clients than one page holds, and more contacts on its lists than one request names.
func TestContactsAreReadPageByPage(t *testing.T) {
	client, fake, _ := setup(t)
	var ids []string
	for i := range 450 {
		ids = append(ids, fake.AddContact(core.Contact{Name: fmt.Sprintf("Client %03d", i), IsClient: true, Email: fmt.Sprintf("client%03d@example.com", i)}))
	}
	before := fake.Requests()
	all, err := client.Contacts(context.Background(), clio.ContactFilter{ClientsOnly: true})
	if err != nil || len(all) != 450 || all[0].Name != "Client 000" || all[449].Name != "Client 449" {
		t.Fatalf("%d clients, %v", len(all), err)
	}
	if pages := fake.Requests() - before; pages != 3 {
		t.Errorf("450 clients took %d requests, want 3 pages of 200", pages)
	}
	before = fake.Requests()
	some, err := client.Contacts(context.Background(), clio.ContactFilter{IDs: ids[:250]})
	if err != nil || len(some) != 250 {
		t.Fatalf("%d of 250 by id, %v", len(some), err)
	}
	if asked := fake.Requests() - before; asked != 3 {
		t.Errorf("250 ids took %d requests, want 3 of 100 ids at most", asked)
	}
}
