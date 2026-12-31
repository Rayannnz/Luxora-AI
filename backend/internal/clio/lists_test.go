package clio_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"luxora/backend/internal/clio"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
)

func numbers(rows []clio.MatterRow) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Number)
	}
	return strings.Join(out, " ")
}

func names(rows []clio.TaskRow) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return strings.Join(out, " ")
}

func TestListMatters(t *testing.T) {
	client, fake, _ := setup(t)
	add := func(number, status, client, attorney, area string, opened int) string {
		id := fake.AddMatter(core.Matter{DisplayNumber: number, Description: "About " + number, Status: status})
		if client != "" {
			fake.SetClient(id, core.Contact{Name: client})
		}
		fake.SetMatterDetails(id, cliofake.MatterDetails{ResponsibleAttorney: attorney, PracticeArea: area, Opened: on(opened)})
		return id
	}
	first := add("B", "Open", "Rivera", "Alex", "Real Estate", -3)
	add("A", "Pending", "Okafor", "Sam", "Estates", -1)
	add("C", "Closed", "", "", "", -2)

	for _, c := range []struct {
		filter clio.MatterFilter
		want   string
	}{
		{clio.MatterFilter{}, "B A C"},
		{clio.MatterFilter{Status: "open"}, "B"},
		{clio.MatterFilter{Status: "pending"}, "A"},
		{clio.MatterFilter{Status: "closed"}, "C"},
		{clio.MatterFilter{Query: "okaf"}, "A"},
		{clio.MatterFilter{Query: "about c"}, "C"},
		{clio.MatterFilter{Query: "nothing"}, ""},
		{clio.MatterFilter{Status: "open", Query: "okafor"}, ""},
		{clio.MatterFilter{Order: "display_number(asc)"}, "A B C"},
		{clio.MatterFilter{Order: "display_number(desc)"}, "C B A"},
		{clio.MatterFilter{Order: "client.name(asc)"}, "A B C"},
		{clio.MatterFilter{Order: "responsible_attorney.name(desc)"}, "A B C"},
		{clio.MatterFilter{Order: "practice_area.name(asc)"}, "A B C"},
		{clio.MatterFilter{Order: "open_date(desc)"}, "A C B"},
	} {
		c.filter.Page = 1
		rows, more, err := client.ListMatters(t.Context(), c.filter)
		if err != nil || more || numbers(rows) != c.want {
			t.Errorf("%+v: %q %v %v, want %q", c.filter, numbers(rows), more, err, c.want)
		}
	}

	rows, _, _ := client.ListMatters(t.Context(), clio.MatterFilter{Page: 1})
	got := rows[0]
	if got.ID != first || got.Description != "About B" || got.Client != "Rivera" || got.ResponsibleAttorney != "Alex" || got.PracticeArea != "Real Estate" ||
		got.Status != "Open" || *got.Opened != *on(-3) || got.Pending != nil || got.Closed != nil || !strings.HasSuffix(got.WebURL, "/nc/#/matters/"+first) {
		t.Errorf("a matter: %+v", got)
	}
	if bare := rows[2]; bare.Client != "" || bare.ResponsibleAttorney != "" || bare.PracticeArea != "" {
		t.Errorf("a matter without people: %+v", bare)
	}
	if _, _, err := client.ListMatters(t.Context(), clio.MatterFilter{Page: 1, Status: "dead"}); err == nil {
		t.Error("an unknown status was accepted")
	}
}

func TestListPages(t *testing.T) {
	client, fake, _ := setup(t)
	for i := range 2*clio.ListPageSize + 1 {
		fake.AddMatter(core.Matter{DisplayNumber: fmt.Sprintf("%03d", i)})
	}
	for page, want := range map[int]struct {
		first string
		count int
		more  bool
	}{1: {"000", 50, true}, 2: {"050", 50, true}, 3: {"100", 1, false}} {
		rows, more, err := client.ListMatters(t.Context(), clio.MatterFilter{Order: "display_number(asc)", Page: page})
		if err != nil || len(rows) != want.count || rows[0].Number != want.first || more != want.more {
			t.Errorf("page %d: %d rows, more %v, %v", page, len(rows), more, err)
		}
	}
	if rows, more, err := client.ListMatters(t.Context(), clio.MatterFilter{Page: clio.MaxListPage}); err != nil || more || len(rows) != 0 {
		t.Errorf("the last page: %d %v %v", len(rows), more, err)
	}
	before := fake.Requests()
	for _, page := range []int{0, -1, clio.MaxListPage + 1} {
		if _, _, err := client.ListMatters(t.Context(), clio.MatterFilter{Page: page}); err == nil {
			t.Errorf("page %d was accepted", page)
		}
	}
	if fake.Requests() != before {
		t.Error("Clio was asked for a page that it does not have")
	}
}

func TestListTasks(t *testing.T) {
	client, fake, clock := setup(t)
	matter := fake.AddMatter(core.Matter{DisplayNumber: "00012-Rivera", Description: "Rivera purchase"})
	add := func(name, status string, due *core.Date, matter string) {
		fake.AddTask(core.Task{Name: name, Description: "About " + name, ProviderStatus: status, DueDate: due, MatterProviderID: matter, AssigneeID: "5", AssigneeName: "Dana"})
	}
	add("yesterday", "pending", on(-1), matter)
	add("today", "pending", on(0), "")
	add("older", "in_progress", on(-9), matter)
	add("done", "complete", on(-5), matter)
	add("undated", "in_review", nil, "")

	for _, c := range []struct {
		filter clio.TaskFilter
		want   string
	}{
		{clio.TaskFilter{}, "yesterday today older done undated"},
		{clio.TaskFilter{Order: "id(desc)"}, "undated done older today yesterday"},
		{clio.TaskFilter{Order: "due_at(asc)"}, "older done yesterday today undated"},
		{clio.TaskFilter{Status: "pending"}, "yesterday today"},
		{clio.TaskFilter{Status: "in_progress"}, "older"},
		{clio.TaskFilter{Status: "complete", Order: "completed_at(desc)"}, "done"},
		{clio.TaskFilter{DueBefore: on(0)}, "older yesterday"}, // not what is due today, whatever due_at_to includes
		{clio.TaskFilter{DueBefore: on(0), Query: "YESTER"}, "yesterday"},
		{clio.TaskFilter{MatterID: matter}, "yesterday older done"},
		{clio.TaskFilter{Query: "about un"}, "undated"},
	} {
		c.filter.Page = 1
		rows, more, err := client.ListTasks(t.Context(), c.filter)
		if err != nil || more || names(rows) != c.want {
			t.Errorf("%+v: %q %v %v, want %q", c.filter, names(rows), more, err, c.want)
		}
	}

	rows, _, _ := client.ListTasks(t.Context(), clio.TaskFilter{Page: 1})
	got, bare := rows[2], rows[4]
	if got.Status != "in_progress" || got.Complete || *got.Due != *on(-9) || got.CreatedAt == nil || !got.CreatedAt.Equal(clock.Now()) || got.Assignee != "Dana" ||
		got.MatterID != matter || got.MatterNumber != "00012-Rivera" || got.MatterDescription != "Rivera purchase" || !strings.HasSuffix(got.WebURL, "/nc/#/matters/"+matter) {
		t.Errorf("a task: %+v", got)
	}
	if !rows[3].Complete || bare.Due != nil || bare.MatterID != "" || bare.WebURL != "" {
		t.Errorf("done: %+v, without a matter: %+v", rows[3], bare)
	}
	if _, _, err := client.ListTasks(t.Context(), clio.TaskFilter{Page: 1, MatterID: "x"}); err == nil {
		t.Error("a matter id that is none was accepted")
	}
}

// What is due today ends the list of overdue tasks: Clio may have more pages, and none of them
// holds an overdue task.
func TestOverdueTasksEndAtToday(t *testing.T) {
	client, fake, _ := setup(t)
	fake.AddTask(core.Task{Name: "late", DueDate: on(-1)})
	for range clio.ListPageSize {
		fake.AddTask(core.Task{Name: "today", DueDate: on(0)})
	}
	rows, more, err := client.ListTasks(t.Context(), clio.TaskFilter{DueBefore: on(0), Page: 1})
	if err != nil || more || names(rows) != "late" {
		t.Errorf("%q %v %v", names(rows), more, err)
	}
}

func TestOneMatter(t *testing.T) {
	for _, labels := range []bool{true, false} {
		client, fake, _ := setup(t)
		fake.SetPicklistLabels(labels)
		id := fake.AddMatter(core.Matter{DisplayNumber: "7", CustomFields: []core.CustomField{{Name: "DEAD", Value: "No"}, {Name: "TITLE COMPANY"}}}, "DEAD")
		fake.SetClient(id, core.Contact{Name: "Rivera"})
		m, err := client.Matter(t.Context(), id)
		if err != nil || m.Number != "7" || m.Client != "Rivera" || len(m.CustomFields) != 2 || m.CustomFields[0].Value != "No" || m.CustomFields[1].Value != "" {
			t.Errorf("labels %v: %+v %v", labels, m, err)
		}
		if _, err := client.Matter(t.Context(), "999999"); !errors.Is(err, clio.ErrNotFound) {
			t.Errorf("an unknown matter: %v", err)
		}
	}
}

func TestListFailures(t *testing.T) {
	client, fake, _ := setup(t)
	reads := map[string]func() error{
		"matters": func() error {
			_, _, err := client.ListMatters(t.Context(), clio.MatterFilter{Page: 1})
			return err
		},
		"tasks": func() error { _, _, err := client.ListTasks(t.Context(), clio.TaskFilter{Page: 1}); return err },
		"one":   func() error { _, err := client.Matter(t.Context(), "7"); return err },
	}
	for name, read := range reads {
		fake.FailNext(1, 429, 20*time.Second)
		var limit *clio.RateLimitError
		if err := read(); !errors.As(err, &limit) || limit.RetryAfter != 20*time.Second {
			t.Errorf("%s, rate limited: %v", name, err)
		}
		fake.SetRevoked(true)
		if err := read(); !errors.Is(err, clio.ErrNeedsReconnect) {
			t.Errorf("%s, access expired: %v", name, err)
		}
		fake.SetRevoked(false)
		fake.Forbid("matters", "tasks")
		if err := read(); !errors.Is(err, clio.ErrForbidden) {
			t.Errorf("%s, forbidden: %v", name, err)
		}
		fake.Forbid()
	}
}

// The lists go through the pacer: with nothing left in the minute, the request waits.
func TestListsKeepUnderTheRateLimit(t *testing.T) {
	client, fake, clock := setup(t)
	fake.SetRateLimit(2)
	for range 5 {
		if _, _, err := client.ListMatters(t.Context(), clio.MatterFilter{Page: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if clock.Slept() == 0 {
		t.Error("the lists did not wait")
	}
}

// The Tasks screen shows what was completed last first.
func TestCompletedTasksNewestFirst(t *testing.T) {
	client, fake, clock := setup(t)
	matter := fake.AddMatter(core.Matter{})
	for _, name := range []string{"first", "second", "third"} {
		fake.AddTask(core.Task{MatterProviderID: matter, Name: name, Complete: true, ProviderStatus: "complete"})
		clock.Advance(time.Hour)
	}
	rows, _, err := client.ListTasks(t.Context(), clio.TaskFilter{Status: "complete", Order: "completed_at(desc)", Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
	}
	if got := strings.Join(names, " "); got != "third second first" {
		t.Errorf("got %s", got)
	}
}
