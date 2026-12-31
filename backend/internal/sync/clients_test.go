package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/core"
)

// listsOf is the two lists as a person reads them, each address with its name and how it came.
const listsOf = `select coalesce(string_agg(kind || ' ' || name || ' ' || email || case when automatic then ' (follows Clio)' else '' end, '; '
	order by kind, name, email collate "C"), '') from watched_contacts where firm_id = $1`

func (w *world) follow(ctx context.Context) error {
	return (&clientsWorker{Deps: w.deps}).Work(ctx, &river.Job[ClientsArgs]{Args: ClientsArgs{FirmID: w.FirmID}})
}

// Every client of Clio with an email address is a priority contact, without anybody adding it,
// and stays one as long as Clio says so (DECISIONS.md 16.6).
func TestThePriorityContactsAreCliosClients(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.insertOnly(t)
	lists := func(what, want string) {
		t.Helper()
		if err := w.follow(ctx); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		w.want(t, what, want, listsOf, w.FirmID)
	}
	open := w.Clio.AddMatter(core.Matter{DisplayNumber: "2026-0001", Status: "Open"})
	rosa := w.Clio.SetClient(open, core.Contact{Name: "Rosa Ibarra", Email: "Rosa@Ibarra.example"})
	w.Clio.SetMoreEmails(rosa, "rosa.ibarra@work.example")
	// Her attorney is no client, the client of a closed matter is one, and two clients have no
	// address that a list could hold.
	w.Clio.AddRelatedContact(open, core.Contact{Name: "Tomas Varga", Role: "Buyer Attorney", Email: "tomas@varga-law.example"})
	closed := w.Clio.AddMatter(core.Matter{DisplayNumber: "2019-0007", Status: "Closed"})
	ada := w.Clio.SetClient(closed, core.Contact{Name: "Ada Okafor", Email: "ada@okafor.example"})
	silent := w.Clio.AddContact(core.Contact{Name: "Sam Whitcombe", IsClient: true})
	w.Clio.AddContact(core.Contact{Name: "Typed Wrongly", IsClient: true, Email: "nobody at example"})
	const (
		adaListed  = "priority Ada Okafor ada@okafor.example (follows Clio)"
		rosaListed = "priority Rosa Ibarra rosa.ibarra@work.example (follows Clio); priority Rosa Ibarra rosa@ibarra.example (follows Clio)"
	)
	lists("the first reading", adaListed+"; "+rosaListed)
	// Reading again changes nothing, and keeps the rows that are there.
	ids := w.value(t, "select string_agg(id::text, ',' order by id) from watched_contacts")
	lists("the second reading", adaListed+"; "+rosaListed)
	w.want(t, "the rows", ids, "select string_agg(id::text, ',' order by id) from watched_contacts")

	// Clio changes: a new name, another second address, an address for the client who had none,
	// and Ada is no client any more.
	w.Clio.SetClient(open, core.Contact{ProviderID: rosa, Name: "Rosa Ibarra-Lund", Email: "rosa@ibarra.example"})
	w.Clio.SetMoreEmails(rosa, "rosa@lund.example")
	w.Clio.AddContact(core.Contact{ProviderID: silent, Name: "Sam Whitcombe", IsClient: true, Email: "sam@whitcombe.example"})
	w.Clio.SetClient(closed, core.Contact{Name: "Nobody"})
	w.Clio.AddContact(core.Contact{ProviderID: ada, Name: "Ada Okafor", Email: "ada@okafor.example"})
	lists("after the changes in Clio", "priority Rosa Ibarra-Lund rosa@ibarra.example (follows Clio); priority Rosa Ibarra-Lund rosa@lund.example (follows Clio); "+
		"priority Sam Whitcombe sam@whitcombe.example (follows Clio)")

	// Two clients with one address: the list holds the address once.
	w.Clio.AddContact(core.Contact{Name: "Alma Whitcombe", IsClient: true, Email: "SAM@whitcombe.example"})
	lists("a shared address", "priority Alma Whitcombe sam@whitcombe.example (follows Clio); "+
		"priority Rosa Ibarra-Lund rosa@ibarra.example (follows Clio); priority Rosa Ibarra-Lund rosa@lund.example (follows Clio)")

	// Another firm's lists are its own.
	other, _ := w.secondFirm(t, "America/New_York")
	w.want(t, "another firm", "", listsOf, other)
}

// A contact that staff took from Clio says what Clio says now, on every list it is on. When
// Clio has no address for it any more, it leaves. A lead source, which is typed, is left alone.
func TestAContactTakenFromClioFollowsClio(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.insertOnly(t)
	title := w.Clio.AddContact(core.Contact{Name: "Northgate Title", Email: "orders@northgate-title.example"})
	bank := w.Clio.AddContact(core.Contact{Name: "First Example Bank", Email: "closings@first-bank.example"})
	morgan := w.Clio.AddContact(core.Contact{Name: "Morgan Ellis", Email: "morgan@ellis.example"})
	for _, picked := range [][]string{{"priority", "Northgate Title", "orders@northgate-title.example", title}, {"vip", "Northgate Title", "orders@northgate-title.example", title},
		{"vip", "First Example Bank", "closings@first-bank.example", bank}, {"vip", "Morgan Ellis", "morgan@ellis.example", morgan}} {
		w.exec(t, "insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, $2, $3, $4, $5)", w.FirmID, picked[0], picked[1], picked[2], picked[3])
	}
	w.exec(t, "insert into watched_contacts (firm_id, kind, name, email) values ($1, 'lead', 'Website form', 'forms@intake.example')", w.FirmID)
	const lead = "lead Website form forms@intake.example"
	follow := func(what, want string) {
		t.Helper()
		if err := w.follow(ctx); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		w.want(t, what, want, listsOf, w.FirmID)
	}
	follow("nothing changed in Clio", lead+"; priority Northgate Title orders@northgate-title.example; vip First Example Bank closings@first-bank.example; "+
		"vip Morgan Ellis morgan@ellis.example; vip Northgate Title orders@northgate-title.example")

	// A new name and a second address for one, another address for the second, and the third
	// is gone from Clio.
	w.Clio.AddContact(core.Contact{ProviderID: title, Name: "Northgate Title Agency", Email: "orders@northgate-title.example"})
	w.Clio.SetMoreEmails(title, "closings@northgate-title.example")
	w.Clio.AddContact(core.Contact{ProviderID: bank, Name: "First Example Bank", Email: "desk@first-bank.example"})
	w.Clio.RemoveContact(morgan)
	follow("after the changes in Clio", lead+"; priority Northgate Title Agency closings@northgate-title.example; priority Northgate Title Agency orders@northgate-title.example; "+
		"vip First Example Bank desk@first-bank.example; vip Northgate Title Agency closings@northgate-title.example; vip Northgate Title Agency orders@northgate-title.example")

	// The bank becomes a client: the system keeps it on the priority list from now on, and it
	// stays the VIP client that staff made it. Then its last address goes: it leaves both.
	w.Clio.AddContact(core.Contact{ProviderID: bank, Name: "First Example Bank", IsClient: true, Email: "desk@first-bank.example"})
	w.exec(t, "insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, 'priority', 'First Example Bank', 'desk@first-bank.example', $2)", w.FirmID, bank)
	follow("a contact that became a client", lead+"; priority First Example Bank desk@first-bank.example (follows Clio); "+
		"priority Northgate Title Agency closings@northgate-title.example; priority Northgate Title Agency orders@northgate-title.example; "+
		"vip First Example Bank desk@first-bank.example; vip Northgate Title Agency closings@northgate-title.example; vip Northgate Title Agency orders@northgate-title.example")
	w.Clio.AddContact(core.Contact{ProviderID: bank, Name: "First Example Bank", IsClient: true})
	follow("a contact without an address", lead+"; priority Northgate Title Agency closings@northgate-title.example; priority Northgate Title Agency orders@northgate-title.example; "+
		"vip Northgate Title Agency closings@northgate-title.example; vip Northgate Title Agency orders@northgate-title.example")
}

// When Clio cannot be read, the lists stay as they are: a reading that failed must never look
// like clients who left. The job fails, and is tried again.
func TestTheListsStayWhenClioCannotBeRead(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.insertOnly(t)
	w.Clio.AddContact(core.Contact{Name: "Rosa Ibarra", IsClient: true, Email: "rosa@ibarra.example"})
	picked := w.Clio.AddContact(core.Contact{Name: "Northgate Title", Email: "orders@northgate-title.example"})
	w.exec(t, "insert into watched_contacts (firm_id, kind, name, email, provider_contact_id) values ($1, 'vip', 'Northgate Title', 'orders@northgate-title.example', $2)", w.FirmID, picked)
	if err := w.follow(ctx); err != nil {
		t.Fatal(err)
	}
	const before = "priority Rosa Ibarra rosa@ibarra.example (follows Clio); vip Northgate Title orders@northgate-title.example"
	w.want(t, "before", before, listsOf, w.FirmID)

	w.Clio.Forbid("contacts")
	if err := w.follow(ctx); !errors.Is(err, clio.ErrForbidden) {
		t.Errorf("without the permission for contacts: %v", err)
	}
	w.want(t, "without the permission", before, listsOf, w.FirmID)
	w.Clio.Forbid()
	// The first of the two readings fails, and then the second: what the first found is not saved alone.
	w.Clio.AddContact(core.Contact{ProviderID: picked, Name: "Northgate Title Agency", Email: "orders@northgate-title.example"})
	open := w.deps.Connectors.Clio
	for _, clientsOnly := range []bool{false, true} {
		reading := &addressBook{Client: w.clio(t), fails: clientsOnly, err: &clio.StatusError{Code: 500}}
		w.deps.Connectors.Clio = func(context.Context, string) (clio.Client, error) { return reading, nil }
		var status *clio.StatusError
		if err := w.follow(ctx); !errors.As(err, &status) {
			t.Errorf("a reading that Clio answered with an error (the clients: %t): %v", clientsOnly, err)
		}
		if reading.failed != 1 {
			t.Errorf("the reading (the clients: %t) failed %d times, want once", clientsOnly, reading.failed)
		}
		w.want(t, "after a failed reading", before, listsOf, w.FirmID)
	}
	w.deps.Connectors.Clio = open
	if err := w.follow(ctx); err != nil {
		t.Fatal(err)
	}
	w.want(t, "with Clio back", "priority Rosa Ibarra rosa@ibarra.example (follows Clio); vip Northgate Title Agency orders@northgate-title.example", listsOf, w.FirmID)

	// A firm without Clio has nothing to follow, and that is no error.
	w.exec(t, "update integrations set status = 'not_connected' where provider = 'clio'")
	asked := w.Clio.Requests()
	if err := w.follow(ctx); err != nil || w.Clio.Requests() != asked {
		t.Errorf("without Clio: %v, %d requests", err, w.Clio.Requests()-asked)
	}
}

// The reading of the address book comes with every refresh of Clio, and stands aside for the
// follow-up monitor as the other Clio work does.
func TestTheAddressBookIsReadWithEveryRefresh(t *testing.T) {
	w := newWorld(t, monday)
	ctx := w.start(t)
	w.Clio.AddContact(core.Contact{Name: "Rosa Ibarra", IsClient: true, Email: "rosa@ibarra.example"})
	w.run(t, ctx, ClioArgs{FirmID: w.FirmID})
	w.want(t, "after a refresh", "priority Rosa Ibarra rosa@ibarra.example (follows Clio)", listsOf, w.FirmID)
	if w.Jobs(t, "clio_clients", "completed") != 1 {
		t.Error("the reading of the address book did not run once")
	}

	w.Clio.AddContact(core.Contact{Name: "Ada Okafor", IsClient: true, Email: "ada@okafor.example"})
	w.exec(t, "insert into daily_runs (firm_id, run_date) values ($1, '2026-12-21')", w.FirmID)
	before := w.Clio.Requests()
	w.run(t, ctx, ClientsArgs{FirmID: w.FirmID})
	if w.Clio.Requests() != before || w.Jobs(t, "clio_clients", "scheduled") != 1 {
		t.Error("the address book was read while the follow-up monitor was at work, or the reading was dropped")
	}
	w.exec(t, "update daily_runs set status = 'completed'")
	w.RunWaitingJobsNow(t)
	w.WaitForJobs(t)
	w.want(t, "after the monitor", "priority Ada Okafor ada@okafor.example (follows Clio); priority Rosa Ibarra rosa@ibarra.example (follows Clio)", listsOf, w.FirmID)
}

// addressBook is a Clio that fails at one of the two readings of its address book: the clients, or
// the contacts that staff took.
type addressBook struct {
	clio.Client
	fails  bool // at the reading of the clients
	err    error
	failed int
}

func (a *addressBook) Contacts(ctx context.Context, f clio.ContactFilter) ([]core.DirectoryContact, error) {
	if f.ClientsOnly == a.fails {
		a.failed++
		return nil, a.err
	}
	return a.Client.Contacts(ctx, f)
}

// What Clio answers decides what becomes of the reading: too many requests puts it off for as long
// as Clio says, and access that ended is for an administrator. The lists stay as they are in both.
func TestWhatBecomesOfAReadingThatClioRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		job    string // the job's state, and whether it waits as long as Clio said
		status string // the connection's
	}{
		"too many requests": {&clio.RateLimitError{RetryAfter: 10 * time.Minute}, "scheduled true", "connected"},
		"access ended":      {clio.ErrNeedsReconnect, "completed false", "needs_reconnecting"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, monday)
			w.Clio.AddContact(core.Contact{Name: "Rosa Ibarra", IsClient: true, Email: "rosa@ibarra.example"})
			w.exec(t, `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id, automatic)
				values ($1, 'priority', 'Ada Okafor', 'ada@okafor.example', '5', true)`, w.FirmID)
			reading := &addressBook{Client: w.clio(t), fails: true, err: c.err}
			w.deps.Connectors.Clio = func(context.Context, string) (clio.Client, error) { return reading, nil }
			ctx := w.start(t)
			w.run(t, ctx, ClientsArgs{FirmID: w.FirmID})
			w.want(t, "the list", "priority Ada Okafor ada@okafor.example (follows Clio)", listsOf, w.FirmID)
			w.want(t, "the job", c.job, "select state || ' ' || (scheduled_at > now() + interval '9 minutes') from river.river_job where kind = 'clio_clients'")
			w.want(t, "the connection", c.status, "select status from integrations where id = $1", w.ClioID)
		})
	}
}

// Clio numbers each account by itself, so two firms can have a client with one id, and the same
// person can be a client of both. The reading of one firm's Clio changes that firm's lists alone.
func TestTheReadingLeavesAnotherFirmsListsAlone(t *testing.T) {
	w := newWorld(t, monday)
	second, _ := w.secondFirm(t, "America/New_York")
	rosa := w.Clio.AddContact(core.Contact{Name: "Rosa Ibarra-Lund", IsClient: true, Email: "rosa@ibarra.example"})
	w.exec(t, `insert into watched_contacts (firm_id, kind, name, email, provider_contact_id, automatic) values
		($1, 'priority', 'Rosa Ibarra', 'rosa@ibarra.example', $2, true), ($1, 'priority', 'Ada Okafor', 'ada@okafor.example', '5', true),
		($1, 'vip', 'Rosa Ibarra', 'rosa@ibarra.example', $2, false)`, second, rosa)
	if err := w.follow(w.insertOnly(t)); err != nil {
		t.Fatal(err)
	}
	w.want(t, "our lists", "priority Rosa Ibarra-Lund rosa@ibarra.example (follows Clio)", listsOf, w.FirmID)
	w.want(t, "the other firm's", "priority Ada Okafor ada@okafor.example (follows Clio); priority Rosa Ibarra rosa@ibarra.example (follows Clio); vip Rosa Ibarra rosa@ibarra.example",
		listsOf, second)
}
