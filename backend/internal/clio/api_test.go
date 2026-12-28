package clio_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
)

var today = core.MustDate("2026-12-23")

func setup(t *testing.T) (*clio.API, *cliofake.Server, *cliofake.Clock) {
	t.Helper()
	clock := cliofake.NewClock(time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))
	fake := cliofake.New(clock)
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := clio.New(server.Client(), server.URL, clock)
	if err != nil {
		t.Fatal(err)
	}
	return client, fake, clock
}

func on(days int) *core.Date {
	d := today.AddDays(days)
	return &d
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestBaseURL(t *testing.T) {
	for region, want := range map[string]string{
		"us": "https://app.clio.com", "EU": "https://eu.app.clio.com",
		"ca": "https://ca.app.clio.com", "au": "https://au.app.clio.com",
	} {
		if got, err := clio.BaseURL(region); err != nil || got != want {
			t.Errorf("BaseURL(%q) = %q, %v", region, got, err)
		}
	}
	if _, err := clio.BaseURL("mars"); err == nil {
		t.Error("an unknown region was accepted")
	}
}

func TestAccount(t *testing.T) {
	client, _, _ := setup(t)
	if got := must[string](t)(client.Account(t.Context())); got != "Example Law Firm (dana@example.com)" {
		t.Errorf("got %q", got)
	}
}

func TestTasksDueByReadsEveryPage(t *testing.T) {
	client, fake, _ := setup(t)
	want := map[string]bool{}
	for i := range 450 {
		want[fake.AddTask(core.Task{Name: "Follow up", DueDate: on(-i % 30)})] = true
	}
	fake.AddTask(core.Task{Name: "No due date"})
	fake.AddTask(core.Task{Name: "Due tomorrow", DueDate: on(1)})
	fake.AddTask(core.Task{Name: "Done", DueDate: on(0), Complete: true})

	got := must[[]core.Task](t)(client.TasksDueBy(t.Context(), today))
	for _, task := range got {
		if !want[task.ProviderID] {
			t.Errorf("unexpected or repeated task %s (%s)", task.ProviderID, task.Name)
		}
		delete(want, task.ProviderID)
	}
	if len(want) != 0 {
		t.Errorf("%d tasks are missing", len(want))
	}
	if fake.Requests() != 3 {
		t.Errorf("made %d requests, want 3", fake.Requests())
	}
}

func TestTask(t *testing.T) {
	client, fake, _ := setup(t)
	matter := fake.AddMatter(core.Matter{DisplayNumber: "00012-Rivera"})
	want := core.Task{
		ProviderID: "7", MatterProviderID: matter, Name: "Follow up", Description: "Asked for the survey",
		DueDate: on(0), ProviderStatus: "in_progress", Priority: "High", AssigneeID: "5", AssigneeName: "Dana Example",
		ETag: `"abc"`, UpdatedAt: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC),
	}
	fake.AddTask(want)
	if got := must[core.Task](t)(client.Task(t.Context(), "7")); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	want.Complete = true
	fake.AddTask(want)
	if got := must[core.Task](t)(client.Task(t.Context(), "7")); !got.Complete || got.ProviderStatus != "complete" {
		t.Errorf("a completed task was read as %q", got.ProviderStatus)
	}

	// No matter, no assignee, no due date.
	bare := must[core.Task](t)(client.Task(t.Context(), fake.AddTask(core.Task{Name: "Bare"})))
	if bare.MatterProviderID != "" || bare.AssigneeID != "" || bare.DueDate != nil {
		t.Errorf("got %+v", bare)
	}

	// A contact's id must not pass for a user's id.
	fake.AssignToContact("7")
	if got := must[core.Task](t)(client.Task(t.Context(), "7")); got.AssigneeID != "" || got.AssigneeName != "Dana Example" {
		t.Errorf("a contact came back as assignee %q %q", got.AssigneeID, got.AssigneeName)
	}
}

func TestMattersInBatchesWithCustomFields(t *testing.T) {
	for _, labels := range []bool{true, false} {
		t.Run(fmt.Sprintf("labels in the matter %v", labels), func(t *testing.T) {
			client, fake, _ := setup(t)
			fake.SetPicklistLabels(labels)
			var ids []string
			for i := range 120 {
				ids = append(ids, fake.AddMatter(core.Matter{
					DisplayNumber: fmt.Sprintf("%05d-Example", i), Status: "Pending",
					CustomFields: []core.CustomField{
						{Name: "LAW FIRM NAME", Value: fmt.Sprintf("Firm %d", i)},
						{Name: "TITLE COMPANY", Value: []string{"Acme Title", "Example Title"}[i%2]},
						{Name: "DEAD"},
					},
				}, "TITLE COMPANY", "DEAD"))
			}
			// A repeated id is asked for once. An unknown id is left out.
			got := must[[]core.Matter](t)(client.Matters(t.Context(), append(ids, ids[0], "999999")))
			if len(got) != 120 {
				t.Fatalf("got %d matters", len(got))
			}
			for i, m := range got {
				firm, _ := m.Field("law firm name")
				title, _ := m.Field("TITLE COMPANY")
				dead, hasDead := m.Field("DEAD")
				if m.ProviderID != ids[i] || m.Status != "Pending" || m.ETag == "" || firm != fmt.Sprintf("Firm %d", i) ||
					title != []string{"Acme Title", "Example Title"}[i%2] || dead != "" || !hasDead ||
					m.CustomFields[0].FieldID != got[0].CustomFields[0].FieldID || m.CustomFields[0].FieldID == "" {
					t.Fatalf("matter %d: %+v", i, m)
				}
			}
			want := 3
			if !labels {
				want = 4
			}
			if fake.Requests() != want {
				t.Errorf("made %d requests, want %d", fake.Requests(), want)
			}
		})
	}
}

func TestMattersWithNoIDsAsksNothing(t *testing.T) {
	client, fake, _ := setup(t)
	fake.AddMatter(core.Matter{})
	if got := must[[]core.Matter](t)(client.Matters(t.Context(), nil)); len(got) != 0 || fake.Requests() != 0 {
		t.Errorf("got %d matters after %d requests", len(got), fake.Requests())
	}
}

func TestRelatedContacts(t *testing.T) {
	client, fake, _ := setup(t)
	matter := fake.AddMatter(core.Matter{})
	want := []core.Contact{
		{ProviderID: "21", Name: "Sam Example", Role: "Seller Attorney", Email: "sam@example.com", Phone: "555-0100"},
		{ProviderID: "22", Name: "Robin Example", Role: "Client", IsClient: true},
	}
	for _, c := range want {
		fake.AddRelatedContact(matter, c)
	}
	if got := must[[]core.Contact](t)(client.RelatedContacts(t.Context(), matter)); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

// In Clio the client belongs to the matter and is not one of its related contacts. A real
// firm's "follow up with client" tasks found nobody until the client was read from the matter.
func TestRelatedContactsIncludeTheMattersOwnClient(t *testing.T) {
	client, fake, _ := setup(t)
	matter, other := fake.AddMatter(core.Matter{}), fake.AddMatter(core.Matter{})
	attorney := core.Contact{ProviderID: "21", Name: "Sam Example", Role: "Seller Attorney", Email: "sam@example.com"}
	fake.AddRelatedContact(matter, attorney)
	fake.SetClient(matter, core.Contact{ProviderID: "30", Name: "Robin Example", Email: "robin@example.com", Phone: "555-0101"})
	fake.SetClient(other, core.Contact{ProviderID: "31", Name: "Kim Example"})
	want := []core.Contact{attorney, {ProviderID: "30", Name: "Robin Example", IsClient: true, Email: "robin@example.com", Phone: "555-0101"}}
	if got := must[[]core.Contact](t)(client.RelatedContacts(t.Context(), matter)); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	// A client whom the firm also related to the matter is one contact, with the role, not two.
	buyer := core.Contact{ProviderID: "40", Name: "Lee Example", Role: "Buyer"}
	fake.AddRelatedContact(other, buyer)
	fake.SetClient(other, buyer)
	buyer.IsClient = true
	if got := must[[]core.Contact](t)(client.RelatedContacts(t.Context(), other)); !reflect.DeepEqual(got, []core.Contact{buyer}) {
		t.Errorf("a client who is also related: got %+v", got)
	}
}

func TestMatterNotesSinceADate(t *testing.T) {
	client, fake, _ := setup(t)
	matter, other := fake.AddMatter(core.Matter{}), fake.AddMatter(core.Matter{})
	for i := range 600 {
		fake.AddNote(matter, core.Note{Subject: "Old", Date: *on(-10 - i)})
	}
	fake.AddNote(other, core.Note{Subject: "Other matter", Date: today})
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	fake.AddNote(matter, core.Note{Subject: "On the day", Date: *on(-3)})
	fake.AddNote(matter, core.Note{Subject: "Morning", Date: today, CreatedAt: at})
	fake.AddNote(matter, core.Note{Subject: "Noon", Detail: "Sent", Date: today, CreatedAt: at.Add(3 * time.Hour)})

	var subjects []string
	for _, n := range must[[]core.Note](t)(client.MatterNotes(t.Context(), matter, *on(-3))) {
		subjects = append(subjects, n.Subject)
	}
	if got := strings.Join(subjects, ","); got != "Noon,Morning,On the day" {
		t.Errorf("got %s", got)
	}
	if fake.Requests() != 1 {
		t.Errorf("read %d pages, want to stop after 1", fake.Requests())
	}
}

func TestOpenTasksNamed(t *testing.T) {
	client, fake, _ := setup(t)
	matter, other := fake.AddMatter(core.Matter{}), fake.AddMatter(core.Matter{})
	name := "Call Sam (Example) - 100% of survey"
	want := fake.AddTask(core.Task{MatterProviderID: matter, Name: strings.ToUpper(name)})
	fake.AddTask(core.Task{MatterProviderID: matter, Name: name + " again"})
	fake.AddTask(core.Task{MatterProviderID: matter, Name: name, Complete: true})
	fake.AddTask(core.Task{MatterProviderID: other, Name: name})

	got := must[[]core.Task](t)(client.OpenTasksNamed(t.Context(), matter, name))
	if len(got) != 1 || got[0].ProviderID != want {
		t.Errorf("got %+v", got)
	}
}

func TestCreateTask(t *testing.T) {
	client, fake, _ := setup(t)
	matter := fake.AddMatter(core.Matter{})
	fake.AddTask(core.Task{AssigneeID: "5", AssigneeName: "Dana Example"})
	valid := clio.NewTask{
		MatterID: matter, Name: "Call Sam", Description: "Three reminders sent", Priority: "High",
		DueDate: *on(1), AssigneeID: "5",
	}
	got := must[core.Task](t)(client.CreateTask(t.Context(), valid))
	want := core.Task{
		ProviderID: got.ProviderID, MatterProviderID: matter, Name: "Call Sam", Description: "Three reminders sent",
		DueDate: on(1), ProviderStatus: "pending", Priority: "High", AssigneeID: "5", AssigneeName: "Dana Example",
		ETag: got.ETag, UpdatedAt: got.UpdatedAt,
	}
	if got.ProviderID == "" || !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if created := fake.CreatedTasks(); len(created) != 1 || !reflect.DeepEqual(created[0], want) {
		t.Errorf("the server holds %+v", created)
	}

	before := fake.Requests()
	for name, change := range map[string]func(*clio.NewTask){
		"no matter":      func(n *clio.NewTask) { n.MatterID = "" },
		"no assignee":    func(n *clio.NewTask) { n.AssigneeID = "" },
		"no name":        func(n *clio.NewTask) { n.Name = " " },
		"no description": func(n *clio.NewTask) { n.Description = "" },
		"odd priority":   func(n *clio.NewTask) { n.Priority = "Urgent" },
	} {
		invalid := valid
		change(&invalid)
		if _, err := client.CreateTask(t.Context(), invalid); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if fake.Requests() != before {
		t.Error("an invalid task was sent to Clio")
	}
}

func TestCreateMatterNote(t *testing.T) {
	client, fake, _ := setup(t)
	matter := fake.AddMatter(core.Matter{})
	got := must[core.Note](t)(client.CreateMatterNote(t.Context(), clio.NewNote{
		MatterID: matter, Subject: "Reminder", Detail: "Drafted", Date: today,
	}))
	if got.ProviderID == "" || got.Subject != "Reminder" || got.Detail != "Drafted" || got.Date != today || got.CreatedAt.IsZero() {
		t.Errorf("got %+v", got)
	}
	if created := fake.CreatedNotes(matter); !reflect.DeepEqual(created, []core.Note{got}) {
		t.Errorf("the server holds %+v", created)
	}
}

func TestStaysUnderTheRateLimit(t *testing.T) {
	client, fake, clock := setup(t)
	fake.SetRateLimit(50)
	id := fake.AddTask(core.Task{Name: "Follow up"})
	start := time.Now()
	for i := range 175 {
		if _, err := client.Task(t.Context(), id); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	if clock.Slept() != 3*time.Minute {
		t.Errorf("slept %s, want 3m", clock.Slept())
	}
	if time.Since(start) > 30*time.Second {
		t.Error("the test really waited")
	}
}

func TestStaysUnderTheRateLimitConcurrently(t *testing.T) {
	client, fake, _ := setup(t)
	fake.SetRateLimit(50)
	id := fake.AddTask(core.Task{Name: "Follow up"})
	must[core.Task](t)(client.Task(t.Context(), id))
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 12 {
				if _, err := client.Task(t.Context(), id); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}

func TestPacingStopsWhenTheContextEnds(t *testing.T) {
	client, fake, clock := setup(t)
	fake.SetRateLimit(1)
	id := fake.AddTask(core.Task{})
	must[core.Task](t)(client.Task(t.Context(), id))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.Task(ctx, id); !errors.Is(err, context.Canceled) || clock.Slept() != 0 {
		t.Errorf("got %v after sleeping %s", err, clock.Slept())
	}
}

func TestFailures(t *testing.T) {
	client, fake, _ := setup(t)
	id := fake.AddTask(core.Task{Description: "private words"})

	fake.FailNext(1, http.StatusTooManyRequests, 37*time.Second)
	_, err := client.Task(t.Context(), id)
	var limited *clio.RateLimitError
	if !errors.As(err, &limited) || limited.RetryAfter != 37*time.Second {
		t.Errorf("429 gave %v", err)
	}
	fake.FailNext(1, http.StatusTooManyRequests, 0)
	_, err = client.Task(t.Context(), id)
	if !errors.As(err, &limited) || limited.RetryAfter != time.Minute {
		t.Errorf("429 without Retry-After gave %v", err)
	}

	fake.FailNext(1, http.StatusBadGateway, 0)
	if _, err = client.TasksDueBy(t.Context(), today); err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("502 gave %v", err)
	}

	if _, err = client.Task(t.Context(), "424242"); !errors.Is(err, clio.ErrNotFound) {
		t.Errorf("a missing task gave %v", err)
	}
	_, err = client.CreateMatterNote(t.Context(), clio.NewNote{MatterID: "424242", Date: today})
	if !errors.Is(err, clio.ErrNotFound) {
		t.Errorf("a note on a missing matter gave %v", err)
	}
	if _, err = client.Task(t.Context(), "../matters"); err == nil {
		t.Error("an id that is not a number was accepted")
	}

	fake.SetRevoked(true)
	if _, err = client.TasksDueBy(t.Context(), today); !errors.Is(err, clio.ErrNeedsReconnect) {
		t.Errorf("revoked access gave %v", err)
	}
	fake.SetRevoked(false)
	must[core.Task](t)(client.Task(t.Context(), id))
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(status int, body string, header http.Header) roundTrip {
	return func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "clio.example.com" {
			return nil, errors.New("another host was contacted")
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
}

// Answers the stand-in would never give.
func TestErrorsHoldNoContentAndTokensStayHome(t *testing.T) {
	refused := func(code string) roundTrip {
		return func(*http.Request) (*http.Response, error) {
			return nil, &oauth2.RetrieveError{Response: &http.Response{StatusCode: 400}, Body: []byte("private"), ErrorCode: code}
		}
	}
	for name, c := range map[string]struct {
		transport roundTrip
		reconnect bool
		want      string
	}{
		"error body":        {transport: respond(422, `{"error":{"message":"private"}}`, nil), want: "422"},
		"not JSON":          {transport: respond(200, `private`, nil), want: "unreadable"},
		"bad date":          {transport: respond(200, `{"data":[{"id":1,"due_at":"private"}]}`, nil), want: "unreadable"},
		"network failure":   {transport: func(*http.Request) (*http.Response, error) { return nil, errors.New("no route") }, want: "no route"},
		"refresh refused":   {transport: refused("invalid_grant"), reconnect: true},
		"refresh failed":    {transport: refused("server_error"), want: "400"},
		"redirect":          {transport: respond(302, "", http.Header{"Location": {"https://elsewhere.example.com/private"}}), want: "302"},
		"next page is away": {transport: respond(200, `{"data":[],"meta":{"paging":{"next":"https://elsewhere.example.com/private"}}}`, nil), want: "next page"},
	} {
		t.Run(name, func(t *testing.T) {
			client, err := clio.New(&http.Client{Transport: c.transport}, "https://clio.example.com", core.SystemClock{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.TasksDueBy(t.Context(), today)
			if err == nil || errors.Is(err, clio.ErrNeedsReconnect) != c.reconnect || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v", err)
			}
			if strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "://") {
				t.Errorf("the error holds content or an address: %v", err)
			}
		})
	}
}

func TestFakeRefusesWhatClioRefuses(t *testing.T) {
	_, fake, _ := setup(t)
	fake.AddMatter(core.Matter{CustomFields: []core.CustomField{{Name: "DEAD", Value: "No"}}})
	for query, want := range map[string]int{
		"fields=id,custom_field_values{id,value}":                      200,
		"fields=id,custom_field_values{id,picklist_option{id,option}}": 400,
		"fields=id,nonsense":  400,
		"fields=id&limit=201": 400,
		"fields=id&limit=0":   400,
		"fields=id&" + url.Values{"unknown_filter": {"1"}}.Encode(): 400,
	} {
		w := httptest.NewRecorder()
		fake.ServeHTTP(w, httptest.NewRequest("GET", "/api/v4/matters.json?"+query, nil))
		if w.Code != want {
			t.Errorf("%s gave %d, want %d", query, w.Code, want)
		}
	}
}

// Clio says that a permission is missing only by refusing a request. The connector asks for one
// record of each kind and names the kinds that were refused.
func TestMissingPermissions(t *testing.T) {
	client, fake, _ := setup(t)
	ctx := context.Background()
	if missing, err := client.MissingPermissions(ctx); err != nil || len(missing) != 0 {
		t.Fatalf("with every permission: %v, %v", missing, err)
	}
	fake.Forbid("tasks", "notes", "users")
	missing, err := client.MissingPermissions(ctx)
	if err != nil || !reflect.DeepEqual(missing, []string{"Tasks", "Notes"}) {
		t.Errorf("without tasks and notes: %v, %v", missing, err)
	}
	if _, err := client.Account(ctx); !errors.Is(err, clio.ErrForbidden) {
		t.Errorf("who am I, without the permission for users: %v", err)
	}
	fake.Forbid("contacts")
	if missing, _ := client.MissingPermissions(ctx); !reflect.DeepEqual(missing, []string{"Contacts"}) {
		t.Errorf("without contacts: %v", missing)
	}
	// Anything else that goes wrong is not an answer about permissions.
	fake.Forbid()
	fake.FailNext(1, 500, 0)
	if missing, err := client.MissingPermissions(ctx); err == nil {
		t.Errorf("Clio failed, and the answer was %v", missing)
	}
}
