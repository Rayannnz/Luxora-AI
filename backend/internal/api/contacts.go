package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
	"luxora/backend/internal/store"
)

// The three lists of contacts behind the email dashboard (PRD FR-18, DECISIONS.md 16.6). The
// priority contacts and the VIP clients are contacts of Clio's address book: nobody types one,
// and name and address are Clio's. Every client of Clio with an email address is a priority
// contact by itself (internal/sync); staff take the others from Clio here. The addresses new
// client leads come from are still typed.

// contactKinds are the three lists, with the words the audit log uses for each.
var contactKinds = map[string]string{"priority": "priority contacts", "vip": "VIP clients", "lead": "new client lead sources"}

const (
	// mostContacts is how much of a list one answer holds. A firm's clients can be thousands.
	mostContacts = 100
	// mostOffered is how many contacts of Clio one search offers.
	mostOffered = 50
)

type contactAnswer struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Email string `json:"email"`
	// FromClio is true for a contact of Clio's address book: name and address are Clio's.
	FromClio bool `json:"fromClio"`
	// Automatic is true for a client that the system put on the priority list. It follows Clio
	// and cannot be removed here.
	Automatic bool `json:"automatic"`
}

type contactsAnswer struct {
	Kind string `json:"kind"`
	// Total is how many addresses the list holds, and Matching how many of them the search finds.
	Total    int `json:"total"`
	Matching int `json:"matching"`
	// Contacts are the first of the matching ones, by name.
	Contacts []contactAnswer `json:"contacts"`
}

// listAndSearch reads ?kind= and ?q=.
func listAndSearch(r *http.Request, kinds ...string) (kind, search string, err error) {
	kind, search = r.URL.Query().Get("kind"), oneLine(r.URL.Query().Get("q"))
	if !slices.Contains(kinds, kind) {
		return "", "", &apiError{status: http.StatusBadRequest, code: "bad_request", message: "This list does not exist. Open the page again from the menu."}
	}
	// PostgreSQL cannot store the NUL character, and refuses to look for it.
	if strings.ContainsRune(search, 0) {
		return "", "", errUnreadable
	}
	if utf8.RuneCountInString(search) > 100 || !utf8.ValidString(search) {
		return "", "", &apiError{status: http.StatusBadRequest, code: "bad_request", message: "The search is too long. Use at most 100 characters."}
	}
	return kind, search, nil
}

// contacts lists one of the three lists, by name.
func (s *Server) contacts(r *http.Request) (any, error) {
	kind, search, err := listAndSearch(r, "priority", "vip", "lead")
	if err != nil {
		return nil, err
	}
	out := contactsAnswer{Kind: kind, Contacts: []contactAnswer{}}
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		const found = "(position(lower($2) in lower(name)) > 0 or position(lower($2) in lower(email)) > 0)"
		err := tx.QueryRow(ctx, "select count(*), count(*) filter (where "+found+") from watched_contacts where kind = $1", kind, search).
			Scan(&out.Total, &out.Matching)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `select id::text, kind, name, email, provider_contact_id <> '', automatic from watched_contacts
			where kind = $1 and `+found+` order by lower(name), lower(email) collate "C", id limit $3`, kind, search, mostContacts)
		if err != nil {
			return err
		}
		listed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[contactAnswer])
		out.Contacts = append(out.Contacts, listed...)
		return err
	})
	return out, err
}

type clioContactAnswer struct {
	// ClioID is Clio's id of the contact: what POST /v1/contacts takes.
	ClioID string `json:"clioId"`
	Name   string `json:"name"`
	// Emails are the addresses Clio has for the contact, the main one first. Never empty.
	Emails   []string `json:"emails"`
	IsClient bool     `json:"isClient"`
}

type clioContactsAnswer struct {
	Contacts []clioContactAnswer `json:"contacts"`
	// More is true when Clio has further contacts that match: the search should be narrower.
	More bool `json:"more"`
}

// clioContacts searches Clio's address book for contacts that can go on a list: those with an
// email address that the list does not hold yet. It is read from Clio for this answer.
func (s *Server) clioContacts(r *http.Request) (any, error) {
	kind, search, err := listAndSearch(r, "priority", "vip")
	if err != nil {
		return nil, err
	}
	client, err := s.Connectors.Clio(r.Context(), UserFrom(r.Context()).FirmID)
	if err != nil {
		return nil, s.clioFailed(err)
	}
	// One page of Clio's, which is more than is offered: some of it may be on the list already.
	const page = 200
	found, err := client.Contacts(r.Context(), clio.ContactFilter{Query: search, Limit: page})
	if err != nil {
		return nil, s.clioFailed(err)
	}
	var listed []string
	err = s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		rows, err := tx.Query(ctx, "select distinct provider_contact_id from watched_contacts where kind = $1 and provider_contact_id <> ''", kind)
		if err != nil {
			return err
		}
		listed, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, err
	}
	out := clioContactsAnswer{Contacts: []clioContactAnswer{}, More: len(found) == page}
	for _, c := range found {
		switch {
		case slices.Contains(listed, c.ProviderID):
		case len(out.Contacts) == mostOffered:
			out.More = true
		default:
			out.Contacts = append(out.Contacts, clioContactAnswer{ClioID: c.ProviderID, Name: oneLine(c.Name), Emails: c.Emails, IsClient: c.IsClient})
		}
	}
	return out, nil
}

// checkedContact reads the name and the address of a lead source as the Users screen reads a
// person's: the same rules, and the address in lower case.
func checkedContact(name, email string) (string, string, map[string]string) {
	person := auth.NewUser{Name: name, Email: email, Role: core.RoleStaff}
	fields := person.Check()
	return person.Name, person.Email, fields
}

// taken says that the list has the address already.
func taken(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return invalid(map[string]string{"email": "This address is already on this list."})
	}
	return err
}

func (s *Server) addContact(r *http.Request) error {
	var body struct {
		Kind string `json:"kind"`
		// ClioContactID is for the priority contacts and the VIP clients, Name and Email for a lead source.
		ClioContactID string `json:"clioContactId"`
		Name          string `json:"name"`
		Email         string `json:"email"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	list, known := contactKinds[body.Kind]
	switch {
	case !known:
		return invalid(map[string]string{"kind": "Choose priority, vip or lead."})
	case body.Kind != "lead":
		return s.addFromClio(r, body.Kind, list, body.ClioContactID, body.Name != "" || body.Email != "")
	case body.ClioContactID != "":
		return invalid(map[string]string{"clioContactId": "A lead source is typed in. It is not taken from Clio."})
	}
	name, email, fields := checkedContact(body.Name, body.Email)
	if len(fields) > 0 {
		return invalid(fields)
	}
	return taken(s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		var id string
		err := tx.QueryRow(ctx, "insert into watched_contacts (firm_id, kind, name, email) values (current_firm(), $1, $2, $3) returning id::text",
			body.Kind, name, email).Scan(&id)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "contact.added",
			ResourceType: "contact", ResourceID: id, Summary: fmt.Sprintf("%s was added to the %s.", name, list)})
	}))
}

// addFromClio puts a contact of Clio's address book on a list. Name and addresses are read
// from Clio here: what a browser sends beside the id counts for nothing, and is refused.
func (s *Server) addFromClio(r *http.Request, kind, list, clioID string, typed bool) error {
	if id, err := strconv.ParseInt(clioID, 10, 64); typed || err != nil || id <= 0 {
		return invalid(map[string]string{"clioContactId": "Choose a contact from Clio. A name or an address cannot be typed in on this list."})
	}
	client, err := s.Connectors.Clio(r.Context(), UserFrom(r.Context()).FirmID)
	if err != nil {
		return s.clioFailed(err)
	}
	found, err := client.Contacts(r.Context(), clio.ContactFilter{IDs: []string{clioID}})
	if err != nil {
		return s.clioFailed(err)
	}
	if len(found) != 1 || found[0].ProviderID != clioID {
		return invalid(map[string]string{"clioContactId": "Clio has no contact with an email address under this id. Give the contact an email address in Clio first."})
	}
	contact := found[0]
	contact.Name = oneLine(contact.Name)
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		added, err := store.PickContact(ctx, tx, kind, contact)
		if err != nil {
			return err
		}
		if added == 0 {
			return invalid(map[string]string{"clioContactId": "This contact is already on this list."})
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "contact.added",
			ResourceType: "contact", ResourceID: clioID, Summary: fmt.Sprintf("%s was added to the %s from Clio.", contact.Name, list)})
	})
}

var errFromClio = &apiError{status: http.StatusConflict, code: "from_clio",
	message: "This contact comes from Clio. Change the name or the address in Clio, and it changes here at the next reading of Clio."}

// saveContact changes a lead source. A contact of the other two lists is changed in Clio.
func (s *Server) saveContact(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	name, email, fields := checkedContact(body.Name, body.Email)
	if len(fields) > 0 {
		return invalid(fields)
	}
	return taken(s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		var kind string
		err := tx.QueryRow(ctx, "select kind from watched_contacts where id = $1 for update", id).Scan(&kind)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return errNotFound
		case err != nil:
			return err
		case kind != "lead":
			return errFromClio
		}
		if _, err := tx.Exec(ctx, "update watched_contacts set name = $2, email = $3, updated_at = now() where id = $1", id, name, email); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "contact.changed",
			ResourceType: "contact", ResourceID: id, Summary: fmt.Sprintf("%s was changed in the %s.", name, contactKinds[kind])})
	}))
}

// removeContact takes a lead source off its list, or a contact that staff took from Clio with
// every address it has there. A client that the system put on the priority list stays.
func (s *Server) removeContact(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		var kind, name, clioID string
		var automatic bool
		err := tx.QueryRow(ctx, "select kind, name, provider_contact_id, automatic from watched_contacts where id = $1 for update", id).
			Scan(&kind, &name, &clioID, &automatic)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return errNotFound
		case err != nil:
			return err
		case automatic:
			return &apiError{status: http.StatusConflict, code: "follows_clio",
				message: "This client is on the list because Clio has it as a client with an email address. It leaves the list when that changes in Clio."}
		}
		// One address of a contact of Clio would come back at the next reading of Clio.
		if _, err := tx.Exec(ctx, `delete from watched_contacts where id = $1
			or ($3 <> '' and kind = $2 and provider_contact_id = $3 and not automatic)`, id, kind, clioID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "contact.removed",
			ResourceType: "contact", ResourceID: id, Summary: fmt.Sprintf("%s was removed from the %s.", name, contactKinds[kind])})
	})
}
