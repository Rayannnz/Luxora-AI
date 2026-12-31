package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
)

// The priority contacts and the VIP clients are contacts of Clio's address book, with a row
// for each email address Clio has for one (DECISIONS.md 16.6). A list never holds an address
// twice: of two contacts with the same address, the first keeps it.

// PickedContacts returns Clio's ids of the contacts that staff put on a list themselves.
func PickedContacts(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `select distinct provider_contact_id from watched_contacts
		where provider_contact_id <> '' and not automatic order by 1`)
	if err != nil {
		return nil, fmt.Errorf("store: reading the contacts taken from Clio: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// PickContact puts a contact of Clio on a list, with every address it has that the list does
// not hold yet, and returns how many those were.
func PickContact(ctx context.Context, tx pgx.Tx, kind string, c core.DirectoryContact) (int64, error) {
	added, err := tx.Exec(ctx, `
		insert into watched_contacts (firm_id, kind, name, email, provider_contact_id)
		select current_firm(), $1, $2, email, $3 from unnest($4::text[]) as email
		on conflict (firm_id, kind, lower(email)) do nothing`, kind, c.Name, c.ProviderID, c.Emails)
	if err != nil {
		return 0, fmt.Errorf("store: adding a contact from Clio: %w", err)
	}
	return added.RowsAffected(), nil
}

// FollowPicked makes the contacts that staff put on a list say what Clio says now. asked are
// the ids Clio was asked about, found is its answer: a contact that is not in it is gone from
// Clio or has no address there any more, and leaves the lists. It returns how many rows went
// and how many came.
func FollowPicked(ctx context.Context, tx pgx.Tx, asked []string, found []core.DirectoryContact) (gone, added int64, err error) {
	// Read before anything goes: a contact whose addresses all changed is still on its lists.
	rows, err := tx.Query(ctx, `select distinct kind, provider_contact_id from watched_contacts
		where not automatic and provider_contact_id = any($1)`, asked)
	if err != nil {
		return 0, 0, fmt.Errorf("store: following Clio's contacts: %w", err)
	}
	type listed struct{ Kind, ID string }
	lists, err := pgx.CollectRows(rows, pgx.RowToStructByPos[listed])
	if err != nil {
		return 0, 0, fmt.Errorf("store: following Clio's contacts: %w", err)
	}
	byID := map[string]core.DirectoryContact{}
	// Never nil: PostgreSQL reads a nil list as "unknown", and then nothing leaves.
	ids, emails := []string{}, []string{}
	for _, c := range found {
		byID[c.ProviderID] = c
		for _, email := range c.Emails {
			ids, emails = append(ids, c.ProviderID), append(emails, email)
		}
	}
	left, err := tx.Exec(ctx, `
		delete from watched_contacts c where not c.automatic and c.provider_contact_id = any($1::text[])
		  and not exists (select from unnest($2::text[], $3::text[]) as clio(id, email)
		                  where clio.id = c.provider_contact_id and clio.email = lower(c.email))`, asked, ids, emails)
	if err != nil {
		return 0, 0, fmt.Errorf("store: following Clio's contacts: %w", err)
	}

	kinds, names := []string{}, []string{}
	ids, emails = []string{}, []string{}
	taken := map[string]bool{}
	for _, l := range lists {
		c := byID[l.ID]
		for _, email := range c.Emails {
			if key := l.Kind + " " + email; !taken[key] {
				taken[key] = true
				kinds, ids, names, emails = append(kinds, l.Kind), append(ids, c.ProviderID), append(names, c.Name), append(emails, email)
			}
		}
	}
	// A row of another contact with the same address stays as it is.
	err = tx.QueryRow(ctx, `
		with put as (
			insert into watched_contacts as c (firm_id, kind, name, email, provider_contact_id)
			select current_firm(), clio.kind, clio.name, clio.email, clio.id
			from unnest($1::text[], $2::text[], $3::text[], $4::text[]) as clio(kind, id, name, email)
			on conflict (firm_id, kind, lower(email)) do update set name = excluded.name, updated_at = now()
			  where c.provider_contact_id = excluded.provider_contact_id and c.name <> excluded.name
			returning (xmax = 0) as added)
		select count(*) filter (where added) from put`, kinds, ids, names, emails).Scan(&added)
	if err != nil {
		return 0, 0, fmt.Errorf("store: following Clio's contacts: %w", err)
	}
	return left.RowsAffected(), added, nil
}

// FollowClients makes the part of the priority list that the system keeps equal to Clio's
// clients: every address of every client is on it, and what is no client's address any more
// leaves. A contact that staff had put on the list and that is a client becomes the system's.
// It returns how many rows went and how many came.
func FollowClients(ctx context.Context, tx pgx.Tx, clients []core.DirectoryContact) (gone, added int64, err error) {
	// Never nil: PostgreSQL reads a nil list as "unknown", and then no address would ever leave a
	// firm whose last client is gone.
	ids, names, emails := []string{}, []string{}, []string{}
	taken := map[string]bool{}
	for _, c := range clients {
		for _, email := range c.Emails {
			if !taken[email] {
				taken[email] = true
				ids, names, emails = append(ids, c.ProviderID), append(names, c.Name), append(emails, email)
			}
		}
	}
	left, err := tx.Exec(ctx, `delete from watched_contacts c where c.kind = 'priority' and c.automatic
		and lower(c.email) <> all($1::text[])`, emails)
	if err != nil {
		return 0, 0, fmt.Errorf("store: following Clio's clients: %w", err)
	}
	err = tx.QueryRow(ctx, `
		with put as (
			insert into watched_contacts as c (firm_id, kind, name, email, provider_contact_id, automatic)
			select current_firm(), 'priority', clio.name, clio.email, clio.id, true
			from unnest($1::text[], $2::text[], $3::text[]) as clio(id, name, email)
			on conflict (firm_id, kind, lower(email)) do update
			  set name = excluded.name, provider_contact_id = excluded.provider_contact_id, automatic = true, updated_at = now()
			  where (c.name, c.provider_contact_id, c.automatic) is distinct from (excluded.name, excluded.provider_contact_id, true)
			returning (xmax = 0) as added)
		select count(*) filter (where added) from put`, ids, names, emails).Scan(&added)
	if err != nil {
		return 0, 0, fmt.Errorf("store: following Clio's clients: %w", err)
	}
	return left.RowsAffected(), added, nil
}
