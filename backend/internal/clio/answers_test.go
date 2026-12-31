package clio_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
)

// answering is a client whose Clio is this handler.
func answering(t *testing.T, clock core.Clock, handler http.HandlerFunc) *clio.API {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return must[*clio.API](t)(clio.New(server.Client(), server.URL, clock))
}

func saying(t *testing.T, body string) *clio.API {
	return answering(t, core.SystemClock{}, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
}

type request struct {
	name string
	do   func(*clio.API, context.Context, string) error // for one matter or task
}

var requests = []request{
	{"account", func(c *clio.API, ctx context.Context, _ string) error { _, err := c.Account(ctx); return err }},
	{"due tasks", func(c *clio.API, ctx context.Context, _ string) error { _, err := c.TasksDueBy(ctx, today); return err }},
	{"one task", func(c *clio.API, ctx context.Context, id string) error { _, err := c.Task(ctx, id); return err }},
	{"matters", func(c *clio.API, ctx context.Context, id string) error {
		_, err := c.Matters(ctx, []string{id})
		return err
	}},
	{"related contacts", func(c *clio.API, ctx context.Context, id string) error {
		_, err := c.RelatedContacts(ctx, id)
		return err
	}},
	{"notes", func(c *clio.API, ctx context.Context, id string) error {
		_, err := c.MatterNotes(ctx, id, today)
		return err
	}},
	{"one matter", func(c *clio.API, ctx context.Context, id string) error { _, err := c.Matter(ctx, id); return err }},
	{"contacts by id", func(c *clio.API, ctx context.Context, id string) error {
		_, err := c.Contacts(ctx, clio.ContactFilter{IDs: []string{id}})
		return err
	}},
	{"tasks by name", func(c *clio.API, ctx context.Context, id string) error {
		_, err := c.OpenTasksNamed(ctx, id, "Call Sam")
		return err
	}},
	{"a new task", func(c *clio.API, ctx context.Context, id string) error {
		_, err := c.CreateTask(ctx, clio.NewTask{MatterID: id, Name: "Call Sam", Description: "Three reminders sent", AssigneeID: "5"})
		return err
	}},
	{"a new note", func(c *clio.API, ctx context.Context, id string) error {
		_, err := c.CreateMatterNote(ctx, clio.NewNote{MatterID: id, Subject: "Reminder", Date: today})
		return err
	}},
}

// The caller reconnects, waits, asks for a permission or tries again by what the error is. Each
// request is sent once: Clio cannot tell a repeated "create" from a second one.
func TestEveryRequestReportsHowItFailed(t *testing.T) {
	for _, r := range requests {
		t.Run(r.name, func(t *testing.T) {
			client, fake, _ := setup(t)
			matter := fake.AddMatter(core.Matter{})
			for _, status := range []int{400, 401, 403, 404, 409, 422, 429, 500, 502, 503} {
				before := fake.Requests()
				fake.FailNext(1, status, 9*time.Second)
				err := r.do(client, t.Context(), matter)
				var limited *clio.RateLimitError
				var other *clio.StatusError
				want := map[int]error{401: clio.ErrNeedsReconnect, 403: clio.ErrForbidden, 404: clio.ErrNotFound}[status]
				switch {
				case want != nil && !errors.Is(err, want),
					status == 429 && (!errors.As(err, &limited) || limited.RetryAfter != 9*time.Second),
					want == nil && status != 429 && (!errors.As(err, &other) || other.Code != status):
					t.Errorf("%d gave %v", status, err)
				}
				if sent := fake.Requests() - before; sent != 1 {
					t.Errorf("%d: sent %d times", status, sent)
				}
			}
			if len(fake.CreatedTasks())+len(fake.CreatedNotes(matter)) != 0 {
				t.Error("a refused request created something")
			}
		})
	}
}

// An id from outside must not reach the address of a request.
func TestAnIDThatIsNotANumberIsNotSent(t *testing.T) {
	for _, r := range requests {
		if r.name == "account" || r.name == "due tasks" {
			continue
		}
		client, fake, _ := setup(t)
		for _, id := range []string{"", "0", "-7", "12a", "../users", "7?fields=id", "99999999999999999999"} {
			if err := r.do(client, t.Context(), id); err == nil {
				t.Errorf("%s: the id %q was accepted", r.name, id)
			}
		}
		if n := fake.Requests(); n != 0 {
			t.Errorf("%s: %d requests were sent", r.name, n)
		}
	}
	client, fake, _ := setup(t)
	matter := fake.AddMatter(core.Matter{})
	for _, assignee := range []string{"", "0", "Dana"} {
		if _, err := client.CreateTask(t.Context(), clio.NewTask{MatterID: matter, Name: "Call", Description: "x", AssigneeID: assignee}); err == nil {
			t.Errorf("the assignee %q was accepted", assignee)
		}
	}
	if _, err := client.CreateMatterNote(t.Context(), clio.NewNote{MatterID: matter, Subject: "No date"}); err == nil {
		t.Error("a note without a date was accepted")
	}
	if n := fake.Requests(); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

// The check that prevents a second call task, and the contacts that mail is matched by, must
// see past the first page.
func TestListsAreReadToTheLastPage(t *testing.T) {
	client, fake, _ := setup(t)
	matter := fake.AddMatter(core.Matter{})
	for i := range 401 {
		fake.AddTask(core.Task{MatterProviderID: matter, Name: fmt.Sprintf("Other %d", i)})
		fake.AddRelatedContact(matter, core.Contact{Name: fmt.Sprintf("Contact %d", i), Email: fmt.Sprintf("c%d@example.com", i)})
		fake.AddNote(matter, core.Note{Subject: "Note", Date: today})
	}
	call := fake.AddTask(core.Task{MatterProviderID: matter, Name: " call sam "})
	found := must[[]core.Task](t)(client.OpenTasksNamed(t.Context(), matter, "Call Sam"))
	if len(found) != 1 || found[0].ProviderID != call {
		t.Errorf("the call task on the last page: got %+v", found)
	}
	contacts := must[[]core.Contact](t)(client.RelatedContacts(t.Context(), matter))
	if len(contacts) != 401 || contacts[400].Email != "c400@example.com" {
		t.Errorf("%d contacts", len(contacts))
	}
	if notes := must[[]core.Note](t)(client.MatterNotes(t.Context(), matter, today)); len(notes) != 401 {
		t.Errorf("%d notes", len(notes))
	}
}

// A list that breaks off is an error, never a short list: a call task on the missing page would
// be created a second time.
func TestAListThatBreaksOffGivesNothing(t *testing.T) {
	for _, r := range []struct {
		name string
		do   func(*clio.API) (int, error)
	}{
		{"due tasks", func(c *clio.API) (int, error) {
			got, err := c.TasksDueBy(context.Background(), today)
			return len(got), err
		}},
		{"tasks by name", func(c *clio.API) (int, error) {
			got, err := c.OpenTasksNamed(context.Background(), "7", "Call Sam")
			return len(got), err
		}},
		{"matters", func(c *clio.API) (int, error) {
			got, err := c.Matters(context.Background(), []string{"7"})
			return len(got), err
		}},
		{"related contacts", func(c *clio.API) (int, error) {
			got, err := c.RelatedContacts(context.Background(), "7")
			return len(got), err
		}},
		{"notes", func(c *clio.API) (int, error) {
			got, err := c.MatterNotes(context.Background(), "7", today)
			return len(got), err
		}},
		{"clients", func(c *clio.API) (int, error) {
			got, err := c.Contacts(context.Background(), clio.ContactFilter{ClientsOnly: true})
			return len(got), err
		}},
		{"contacts by id", func(c *clio.API) (int, error) {
			got, err := c.Contacts(context.Background(), clio.ContactFilter{IDs: []string{"9"}})
			return len(got), err
		}},
	} {
		for _, c := range []struct{ name, next string }{
			{"the second page fails", "http://%s/api/v4/second.json"},
			{"the next page is the same page", "http://%s%s"},
			{"the next page is on another port", "http://%s0/api/v4/second.json"},
			{"the next page has no host", "/api/v4/second.json"},
		} {
			t.Run(r.name+", "+c.name, func(t *testing.T) {
				var asked atomic.Int32
				client := answering(t, core.SystemClock{}, func(w http.ResponseWriter, r *http.Request) {
					if asked.Add(1) > 1 {
						w.WriteHeader(500)
						return
					}
					next := strings.Replace(c.next, "%s", r.Host, 1)
					next = strings.Replace(next, "%s", r.URL.String(), 1)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"data": []any{map[string]any{"id": 9, "name": "Call Sam", "due_at": "2026-12-01", "date": "2026-12-23",
							"is_client": true, "primary_email_address": "sam@example.com"}},
						"meta": map[string]any{"paging": map[string]string{"next": next}}})
				})
				if n, err := r.do(client); err == nil || n != 0 {
					t.Errorf("got %d records, %v", n, err)
				}
				if n := asked.Load(); n > 2 || n == 2 && !strings.Contains(c.name, "fails") {
					t.Errorf("asked %d times", n)
				}
			})
		}
	}
}

// The access token goes with every request, so a next page without encryption is never asked for.
func TestTheNextPageStaysEncrypted(t *testing.T) {
	var asked []string
	client := must[*clio.API](t)(clio.New(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.Scheme)
		return respond(200, `{"data":[],"meta":{"paging":{"next":"http://clio.example.com/api/v4/second.json"}}}`, nil)(r)
	})}, "https://clio.example.com", core.SystemClock{}))
	if _, err := client.TasksDueBy(t.Context(), today); err == nil || !reflect.DeepEqual(asked, []string{"https"}) {
		t.Errorf("asked over %v, %v", asked, err)
	}
}

// PRD section 11: a completed task can still appear in a cached result. The dates and the
// status are compared here as well.
func TestTasksThatClioShouldNotHaveListed(t *testing.T) {
	client := saying(t, `{"data":[
		{"id":1,"name":"Call Sam","status":"pending","due_at":"2026-12-23"},
		{"id":2,"name":"Call Sam","status":"complete","due_at":"2026-12-22"},
		{"id":3,"name":"Call Sam","status":"in_progress","due_at":"2026-12-24"},
		{"id":4,"name":"Call Sam","status":"in_review","due_at":null},
		{"id":5,"name":"Call Sam","status":"Complete","due_at":"2026-12-22"}]}`)
	idsOf := func(tasks []core.Task) (ids []string) {
		for _, task := range tasks {
			ids = append(ids, task.ProviderID)
		}
		return ids
	}
	if got := idsOf(must[[]core.Task](t)(client.TasksDueBy(t.Context(), today))); !reflect.DeepEqual(got, []string{"1"}) {
		t.Errorf("due by today: %v, want only task 1", got)
	}
	if got := idsOf(must[[]core.Task](t)(client.OpenTasksNamed(t.Context(), "7", "Call Sam"))); !reflect.DeepEqual(got, []string{"1", "3", "4"}) {
		t.Errorf("open with that name: %v, want 1, 3 and 4", got)
	}
}

func TestCustomFieldValues(t *testing.T) {
	const options = `{"data":[{"id":3,"picklist_options":[{"id":31,"option":"Yes"},{"id":32,"option":"No"}]}]}`
	matter := func(fields string) string {
		return `{"data":[{"id":7,"display_number":"00007","custom_field_values":[` + fields + `]}]}`
	}
	for _, c := range []struct{ name, field, want string }{
		{"text", `{"field_name":"F","field_type":"text_line","value":"Acme Title","custom_field":{"id":3}}`, "Acme Title"},
		{"a number", `{"field_name":"F","field_type":"numeric","value":42.5,"custom_field":{"id":3}}`, "42.5"},
		{"a ticked box", `{"field_name":"F","field_type":"checkbox","value":true,"custom_field":{"id":3}}`, "true"},
		{"no value", `{"field_name":"F","field_type":"text_line","value":null,"custom_field":{"id":3}}`, ""},
		{"a choice with its label", `{"field_name":"F","field_type":"picklist","value":"31","custom_field":{"id":3},"picklist_option":{"id":31,"option":"Label"}}`, "Label"},
		{"a choice with its id only", `{"field_name":"F","field_type":"picklist","value":"32","custom_field":{"id":3},"picklist_option":{"id":32}}`, "No"},
		{"a choice whose id is a number", `{"field_name":"F","field_type":"picklist","value":31,"custom_field":{"id":3},"picklist_option":null}`, "Yes"},
		{"no choice made", `{"field_name":"F","field_type":"picklist","value":null,"custom_field":{"id":3},"picklist_option":null}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			client := answering(t, core.SystemClock{}, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/custom_fields.json") {
					_, _ = io.WriteString(w, options)
					return
				}
				_, _ = io.WriteString(w, matter(c.field))
			})
			got := must[[]core.Matter](t)(client.Matters(t.Context(), []string{"7"}))
			if want := []core.CustomField{{FieldID: "3", Name: "F", Value: c.want}}; len(got) != 1 || !reflect.DeepEqual(got[0].CustomFields, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}

	// A choice that cannot be named is an error. A bare number could hide that a matter is dead.
	for _, c := range []struct {
		name   string
		status int
		want   error
	}{{"an unknown choice", 200, nil}, {"the choices may not be read", 403, clio.ErrForbidden}} {
		client := answering(t, core.SystemClock{}, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/custom_fields.json") {
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, options)
				return
			}
			_, _ = io.WriteString(w, matter(`{"field_name":"PRIVATE","field_type":"picklist","value":"99","custom_field":{"id":3},"picklist_option":{"id":99}}`))
		})
		got, err := client.Matters(t.Context(), []string{"7"})
		if err == nil || len(got) != 0 || c.want != nil && !errors.Is(err, c.want) || strings.Contains(err.Error(), "PRIVATE") {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
}

// Clio leaves out what a record does not have.
func TestRecordsWithPartsMissing(t *testing.T) {
	contacts := must[[]core.Contact](t)(saying(t, `{"data":[
		{"id":21,"name":"Sam Example","is_matter_client":null,"primary_email_address":null,"primary_phone_number":null,"relationship":null}]}`).
		RelatedContacts(t.Context(), "7"))
	if want := []core.Contact{{ProviderID: "21", Name: "Sam Example"}}; !reflect.DeepEqual(contacts, want) {
		t.Errorf("contacts: %+v", contacts)
	}
	// A note without a date says nothing about the notes after it.
	notes := must[[]core.Note](t)(saying(t, `{"data":[{"id":1,"subject":"No date","date":null},{"id":2,"subject":"Today","date":"2026-12-23"},
		{"id":3,"subject":"Before","date":"2026-12-22"}]}`).MatterNotes(t.Context(), "7", today))
	if len(notes) != 1 || notes[0].Subject != "Today" {
		t.Errorf("notes: %+v", notes)
	}
	for body, want := range map[string]string{
		`{"data":{"name":"Dana Example","email":"dana@example.com"}}`:                        "dana@example.com",
		`{"data":{"name":"Dana Example","account":{"name":"Example Law"}}}`:                  "Example Law (Dana Example)",
		`{"data":{"name":"Dana Example","email":null,"account":null}}`:                       "Dana Example",
		`{"data":{"name":"Dana","email":"dana@example.com","account":{"name":"Other Law"}}}`: "Other Law (dana@example.com)",
	} {
		if got := must[string](t)(saying(t, body).Account(t.Context())); got != want {
			t.Errorf("account: %q, want %q", got, want)
		}
	}
}

// A call task without a due date or a priority leaves both to Clio, and is assigned to a user.
func TestATaskWithOnlyWhatClioNeeds(t *testing.T) {
	client, fake, _ := setup(t)
	matter := fake.AddMatter(core.Matter{})
	got := must[core.Task](t)(client.CreateTask(t.Context(), clio.NewTask{MatterID: matter, Name: "Call Sam", Description: "x", AssigneeID: "5"}))
	if got.DueDate != nil || got.Priority != "Normal" || got.AssigneeID != "5" || len(fake.CreatedTasks()) != 1 {
		t.Errorf("got %+v, %d created", got, len(fake.CreatedTasks()))
	}
}

func TestHowLongToWait(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"37": 37 * time.Second, "1": time.Second, "0": time.Minute, "-3": time.Minute, "soon": time.Minute, "": time.Minute,
	} {
		client := answering(t, core.SystemClock{}, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", value)
			w.WriteHeader(429)
		})
		_, err := client.Account(t.Context())
		var limited *clio.RateLimitError
		if !errors.As(err, &limited) || limited.RetryAfter != want {
			t.Errorf("Retry-After %q: %v, want %s", value, err, want)
		}
	}
}

// Each case is what Clio says about its limit in the answers to successive requests, and how
// long the client waits in all before the last request.
func TestPacingFollowsWhatClioSays(t *testing.T) {
	start := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	type said struct {
		remaining string
		reset     time.Duration // from the start
	}
	for _, c := range []struct {
		name    string
		answers []said
		waits   time.Duration
	}{
		{"one is left", []said{{"1", 20 * time.Second}}, 0},
		{"none is left", []said{{"0", 20 * time.Second}}, 20 * time.Second},
		{"none is left, and the minute is over", []said{{"0", -time.Second}}, 0},
		{"Clio's clock runs ahead of ours", []said{{"0", time.Hour}}, time.Minute},
		{"used up by our own count", []said{{"1", 20 * time.Second}, {"9", 20 * time.Second}}, 20 * time.Second},
		{"another program used the rest", []said{{"30", 20 * time.Second}, {"0", 20 * time.Second}}, 20 * time.Second},
		{"a late answer about an earlier minute", []said{{"5", time.Minute}, {"0", 30 * time.Second}}, 0},
		{"a new minute", []said{{"5", 20 * time.Second}, {"0", 45 * time.Second}}, 45 * time.Second},
		{"no usable number", []said{{"none", 20 * time.Second}}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			clock := cliofake.NewClock(start)
			asked := 0
			client := answering(t, clock, func(w http.ResponseWriter, _ *http.Request) {
				if asked < len(c.answers) {
					w.Header().Set("X-RateLimit-Remaining", c.answers[asked].remaining)
					w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(start.Add(c.answers[asked].reset).Unix(), 10))
				}
				asked++
				_, _ = io.WriteString(w, `{"data":{"name":"Dana"}}`)
			})
			for range len(c.answers) + 1 {
				must[string](t)(client.Account(t.Context()))
			}
			if clock.Slept() != c.waits {
				t.Errorf("waited %s, want %s", clock.Slept(), c.waits)
			}
		})
	}
}

// On the real clock the wait really happens, and a job that is stopped does not sit it out.
func TestAStoppedJobStopsWaiting(t *testing.T) {
	var asked atomic.Int32
	client := answering(t, core.SystemClock{}, func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		_, _ = io.WriteString(w, `{"data":{"name":"Dana"}}`)
	})
	must[string](t)(client.Account(t.Context()))
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := client.Account(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("%d requests were sent, although none was left", n)
	}
}

// Only a refusal says that a permission is missing.
func TestWhatIsNotAMissingPermission(t *testing.T) {
	for _, c := range []struct {
		status  int
		missing int
		fails   bool
	}{{200, 0, false}, {403, 5, false}, {400, 0, false}, {404, 0, false}, {422, 0, false}, {401, 0, true}, {429, 0, true}, {500, 0, true}} {
		client := answering(t, core.SystemClock{}, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, `{"data":[]}`)
		})
		if missing, err := client.MissingPermissions(t.Context()); len(missing) != c.missing || (err != nil) != c.fails {
			t.Errorf("%d: missing %v, %v", c.status, missing, err)
		}
	}
}

func TestAnAddressThatIsNone(t *testing.T) {
	for _, base := range []string{"", "app.clio.com", "/api", "http://[bad"} {
		if client, err := clio.New(http.DefaultClient, base, core.SystemClock{}); err == nil || client != nil {
			t.Errorf("%q was accepted", base)
		}
	}
}

// The other side of it: a job that is not stopped waits until Clio's minute is over, and then asks.
func TestTheRealClockWaitsForClio(t *testing.T) {
	var reset, second time.Time
	client := answering(t, core.SystemClock{}, func(w http.ResponseWriter, _ *http.Request) {
		if reset.IsZero() {
			reset = time.Unix(time.Now().Add(time.Second).Unix(), 0) // Clio names whole seconds
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		} else {
			second = time.Now()
		}
		_, _ = io.WriteString(w, `{"data":{"name":"Dana"}}`)
	})
	must[string](t)(client.Account(t.Context()))
	if name := must[string](t)(client.Account(t.Context())); name != "Dana" || second.Before(reset) {
		t.Errorf("%q, asked %s before the minute was over", name, reset.Sub(second))
	}
}

// Clio is reached over TLS, and its next pages are too.
func TestPagesAreReadOverTLS(t *testing.T) {
	fake := cliofake.New(core.SystemClock{})
	server := httptest.NewTLSServer(fake)
	t.Cleanup(server.Close)
	client := must[*clio.API](t)(clio.New(server.Client(), server.URL, core.SystemClock{}))
	for i := range 201 {
		fake.AddContact(core.Contact{Name: "Client", IsClient: true, Email: fmt.Sprintf("client%d@example.com", i)})
	}
	if got := must[[]core.DirectoryContact](t)(client.Contacts(t.Context(), clio.ContactFilter{ClientsOnly: true})); len(got) != 201 || fake.Requests() != 2 {
		t.Errorf("%d clients after %d requests, want 201 after 2", len(got), fake.Requests())
	}
}

// Another program with the same access used up the minute before this one asked anything. The first
// answer is a refusal, and it says how long to wait.
func TestAnotherProgramUsedUpTheMinute(t *testing.T) {
	client, fake, clock := setup(t)
	fake.SetRateLimit(2)
	for range 2 {
		fake.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v4/users/who_am_i.json", nil))
	}
	clock.Advance(20 * time.Second)
	_, err := client.Account(t.Context())
	var limited *clio.RateLimitError
	if !errors.As(err, &limited) || limited.RetryAfter != 40*time.Second {
		t.Fatalf("got %v, want to wait 40 seconds", err)
	}
	// Whoever asks again at once waits for the new minute, instead of being refused again.
	if must[string](t)(client.Account(t.Context())); clock.Slept() != 40*time.Second {
		t.Errorf("waited %s", clock.Slept())
	}
}

// Without its labels Clio gives a picklist's value as a number. The options of every field are read
// once, and each value gets the words of its own field.
func TestEachPicklistHasItsOwnWords(t *testing.T) {
	client, fake, _ := setup(t)
	fake.SetPicklistLabels(false)
	id := fake.AddMatter(core.Matter{CustomFields: []core.CustomField{{Name: "DEAD", Value: "Yes"}, {Name: "BANK CLOSING", Value: "No"}, {Name: "TITLE COMPANY", Value: "Acme Title"}}},
		"DEAD", "BANK CLOSING", "TITLE COMPANY")
	m := must[[]core.Matter](t)(client.Matters(t.Context(), []string{id}))[0]
	for name, want := range map[string]string{"DEAD": "Yes", "BANK CLOSING": "No", "TITLE COMPANY": "Acme Title"} {
		if got, _ := m.Field(name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
}
