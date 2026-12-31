package clio

import (
	"context"
	"net/mail"
	"net/url"
	"slices"
	"strings"

	"luxora/backend/internal/core"
)

// ContactFilter narrows Contacts. A contact without an email address is never listed, whatever
// the filter: the lists these contacts go on are lists of addresses (DECISIONS.md 16.6).
type ContactFilter struct {
	// ClientsOnly keeps what Clio itself counts as a client.
	ClientsOnly bool
	// Query is Clio's own search: name, email address, company and more.
	Query string
	// IDs keeps these contacts only. Empty means every contact.
	IDs []string
	// Limit stops after this many contacts. 0 reads them all.
	Limit int
}

const (
	directoryFields = "id,name,is_client,primary_email_address,email_addresses{address,primary}"
	// idsAtOnce keeps the address of a request short.
	idsAtOnce = 100
)

type wireDirectoryContact struct {
	ID        int64
	Name      string
	IsClient  bool   `json:"is_client"`
	Email     string `json:"primary_email_address"`
	Addresses []struct {
		Address string
		Primary bool
	} `json:"email_addresses"`
}

// emails returns every usable address of the contact once, in lower case, the main one first.
// Clio keeps an address as it was typed, so one that is no address is left out.
func (w wireDirectoryContact) emails() []string {
	all := []string{w.Email}
	for _, a := range w.Addresses {
		if a.Primary {
			all = slices.Insert(all, 1, a.Address)
		} else {
			all = append(all, a.Address)
		}
	}
	var out []string
	for _, typed := range all {
		address := strings.ToLower(strings.TrimSpace(typed))
		if parsed, err := mail.ParseAddress(address); err != nil || parsed.Address != address || slices.Contains(out, address) {
			continue
		}
		out = append(out, address)
	}
	return out
}

func (a *API) Contacts(ctx context.Context, f ContactFilter) ([]core.DirectoryContact, error) {
	q := url.Values{"email_only": {"true"}, "order": {"name(asc)"}, "fields": {directoryFields}}
	if f.ClientsOnly {
		q.Set("client_only", "true")
	}
	if f.Query != "" {
		q.Set("query", f.Query)
	}
	var out []core.DirectoryContact
	read := func(q url.Values) error {
		return list(ctx, a, "contacts.json", q, func(w wireDirectoryContact) bool {
			if emails := w.emails(); w.ID != 0 && len(emails) > 0 {
				out = append(out, core.DirectoryContact{ProviderID: idText(w.ID), Name: w.Name, IsClient: w.IsClient, Emails: emails})
			}
			return f.Limit == 0 || len(out) < f.Limit
		})
	}
	if len(f.IDs) == 0 {
		if err := read(q); err != nil {
			return nil, err // never a part of the address book
		}
		return out, nil
	}
	for some := range slices.Chunk(f.IDs, idsAtOnce) {
		q.Del("ids[]")
		for _, text := range some {
			id, err := parseID("contact", text)
			if err != nil {
				return nil, err
			}
			q.Add("ids[]", idText(id))
		}
		if err := read(q); err != nil {
			return nil, err
		}
	}
	return out, nil
}
