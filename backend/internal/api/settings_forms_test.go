package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"luxora/backend/internal/testkit"
)

// changed is the accepted form of an endpoint with one field set to another value.
func changed(t *testing.T, pattern, field string, value any) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(forms[pattern]), &body); err != nil {
		t.Fatal(err)
	}
	body[field] = value
	return body
}

// Every limit that a person can run into, on both of its sides.
func TestTheLimitsOfEachField(t *testing.T) {
	s := newSite(t)
	const ai, hours, format, clio, user = "PUT /v1/settings/ai", "PUT /v1/settings/business-hours", "PUT /v1/settings/email-format", "PUT /v1/settings/clio", "POST /v1/users"
	roles := func(n int) (list []string) {
		for i := range n {
			list = append(list, fmt.Sprintf("Role %d", i))
		}
		return list
	}
	web := func(length int) string {
		const start = "https://models.example.com/"
		return start + strings.Repeat("a", length-len(start))
	}
	for _, c := range []struct {
		pattern, field string
		accepted       []any
		refused        []any
	}{
		{ai, "timeoutSeconds", []any{5, 600}, []any{4, 601, -5}},
		{ai, "contextTokens", []any{1024, 1_000_000}, []any{1023, 1_000_001}},
		{ai, "concurrentJobs", []any{1, 32}, []any{0, 33}},
		{ai, "model", []any{strings.Repeat("m", 500)}, []any{strings.Repeat("m", 501), ""}},
		{ai, "endpoint", []any{web(500)}, []any{web(501), "ftp://models.example.com", "https://", "//models.example.com"}},
		{ai, "apiKey", []any{"sk-example"}, []any{"sk example", "sk-ключ", "sk-\x7f"}},
		{hours, "timezone", []any{"America/New_York", "Pacific/Honolulu", "America/Phoenix"}, []any{"UTC", "Local", "america/new_york"}},
		{hours, "opensAt", []any{"00:00", "17:59"}, []any{"09:60", "9:00", "09:00:00", " 09:00"}},
		{hours, "closesAt", []any{"08:01", "23:59"}, []any{"08:00", "07:59", "24:00", ""}},
		{hours, "days", []any{[]string{"sun"}, []string{"sun", "sat", "fri", "thu", "wed", "tue", "mon"}}, []any{nil, []string{"Mon"}, []string{""}}},
		// Letters are counted, not bytes.
		{format, "signOffLine", []any{strings.Repeat("é", 100)}, []any{strings.Repeat("é", 101)}},
		{format, "footer", []any{"", strings.Repeat("é", 2000)}, []any{strings.Repeat("é", 2001)}},
		{clio, "gmailPollSeconds", []any{60, 3600}, []any{59, 3601, 0}},
		{clio, "attorneyRoles", []any{roles(20), []string{strings.Repeat("é", 100)}}, []any{roles(21), []string{strings.Repeat("é", 101)}}},
		{clio, "dead", []any{"", strings.Repeat("é", 200)}, []any{strings.Repeat("é", 201)}},
		{user, "name", []any{strings.Repeat("é", 100)}, []any{strings.Repeat("é", 101), "Two\nlines"}},
		{"POST /v1/connections", "name", []any{strings.Repeat("é", 100)}, []any{strings.Repeat("é", 101)}},
	} {
		t.Run(c.pattern+" "+c.field, func(t *testing.T) {
			method, path, _ := strings.Cut(c.pattern, " ")
			for _, value := range c.refused {
				before := s.fingerprint(t)
				status, answer := s.call(t, testkit.AdminEmail, method, path, changed(t, c.pattern, c.field, value))
				var body errorBody
				if err := json.Unmarshal([]byte(answer), &body); err != nil {
					t.Fatal(err)
				}
				if status != 422 || !slices.Equal(slices.Collect(maps.Keys(body.Error.Fields)), []string{c.field}) || body.Error.Fields[c.field] == "" {
					t.Errorf("%.40q: %d %s; want 422 on %s only", fmt.Sprint(value), status, answer, c.field)
				}
				if s.fingerprint(t) != before {
					t.Errorf("%.40q was refused and something changed", fmt.Sprint(value))
				}
			}
			for _, value := range c.accepted {
				if status, answer := s.call(t, testkit.AdminEmail, method, path, changed(t, c.pattern, c.field, value)); status != 204 {
					t.Errorf("%.40q: %d %s; want it accepted", fmt.Sprint(value), status, answer)
				}
			}
		})
	}
}

// What was saved is what the screen shows next, and only this firm's settings changed.
func TestSavedSettingsAreShownAgain(t *testing.T) {
	s := newSite(t)
	theirs := s.one(t, "select md5(f::text) from firms f where id = $1", s.otherID)
	put := func(path string, body map[string]any) {
		t.Helper()
		s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/"+path, body)
	}
	put("ai", map[string]any{"provider": "bedrock", "endpoint": " https://bedrock.example.com/v1 ", "model": " model-a ", "apiKey": " sk-example ", "timeoutSeconds": 45, "contextTokens": 8192, "concurrentJobs": 3})
	put("business-hours", map[string]any{"timezone": "America/Denver", "opensAt": "07:30", "closesAt": "16:45", "days": []string{"sun", "tue", "mon"}})
	put("email-format", map[string]any{"signOffLine": " Example Law LLP ", "footer": " Line one.\r\nLine two. ", "followUpTaskRule": " chase ", "reminderDays": 1})
	put("clio", map[string]any{"lawFirmName": " OTHER SIDE ", "attorneyRoles": []string{" Attorney "}, "gmailPollSeconds": 300})

	body := s.want(t, 200, "", testkit.AdminEmail, "GET", "/v1/settings", nil)
	for _, part := range []string{
		`"ai":{"provider":"bedrock","endpoint":"https://bedrock.example.com/v1","model":"model-a","apiKey":"","hasSavedKey":true,"timeoutSeconds":45,"contextTokens":8192,"concurrentJobs":3}`,
		`"businessHours":{"timezone":"America/Denver","opensAt":"07:30","closesAt":"16:45","days":["mon","tue","sun"]}`,
		`"emailFormat":{"signOffLine":"Example Law LLP","footer":"Line one.\nLine two.","followUpTaskRule":"chase","reminderDays":1}`,
		`"clio":{"lawFirmName":"OTHER SIDE","lawFirmEmail":"","lawFirmTelephone":"","titleCompany":"","lenderAttorney":"","specialInstructions":"","dead":"","bankClosing":"","attorneyRoles":["Attorney"],"gmailPollSeconds":300}`,
	} {
		if !strings.Contains(body, part) {
			t.Errorf("the settings do not hold %s:\n%s", part, body)
		}
	}
	if now := s.one(t, "select md5(f::text) from firms f where id = $1", s.otherID); now != theirs {
		t.Error("another firm's settings changed")
	}
	// How often a mailbox is checked is also said on the Connections screen.
	s.want(t, 200, `"checkedEvery":"Checked every 300 seconds"`, testkit.AdminEmail, "GET", "/v1/connections", nil)
}

// Changing the AI provider is written to the audit log (PRD FR-14), with what changed and by whom,
// and without the address or the key.
func TestTheAuditRecordOfAChangedProvider(t *testing.T) {
	s := newSite(t)
	const changedProvider, changedSettings = "settings.ai_provider_changed", "settings.ai_changed"
	for i, step := range []struct {
		changes map[string]any
		event   string
		says    []string
		not     []string
	}{
		{map[string]any{"provider": "openai", "endpoint": "https://a.example.com/v1", "model": "m1", "apiKey": "sk-example-1"}, changedProvider,
			[]string{"from local to openai", "The model changed", "A new key was saved"}, []string{"removed"}},
		{map[string]any{"provider": "openai", "endpoint": "https://a.example.com/v1", "model": "m1", "timeoutSeconds": 60}, changedSettings,
			nil, []string{"endpoint changed", "model changed", "key"}},
		{map[string]any{"provider": "openai", "endpoint": "https://b.example.com/v1", "model": "m1", "apiKey": "sk-example-2"}, changedSettings,
			[]string{"The endpoint changed", "A new key was saved"}, []string{"model changed"}},
		{map[string]any{"provider": "openai", "endpoint": "https://b.example.com/v1", "model": "m2"}, changedSettings,
			[]string{"The model changed"}, []string{"endpoint changed", "key"}},
		{map[string]any{"provider": "local", "model": "m2"}, changedProvider,
			[]string{"from openai to local", "The saved key was removed"}, []string{"new key"}},
	} {
		s.want(t, 204, "", testkit.AdminEmail, "PUT", "/v1/settings/ai", aiBody(step.changes))
		line := read[[]auditLine](t, s, testkit.AdminEmail, "/v1/audit-events")[0]
		if line.Event != step.event || line.Actor != testkit.AdminEmail || line.ActorType != "user" || line.Resource != "Firm settings" {
			t.Errorf("step %d: %+v, want %s", i, line, step.event)
		}
		for _, part := range step.says {
			if !strings.Contains(line.Details, part) {
				t.Errorf("step %d: %q does not say %q", i, line.Details, part)
			}
		}
		for _, part := range append(step.not, "example") {
			if strings.Contains(line.Details, part) {
				t.Errorf("step %d: %q says %q", i, line.Details, part)
			}
		}
	}
	if n := s.one(t, "select count(*)::text from audit_events"); n != "5" {
		t.Errorf("%s audit records, want 5", n)
	}
}

// The other three forms leave a record of who saved them.
func TestTheAuditRecordOfTheOtherSettings(t *testing.T) {
	s := newSite(t)
	for pattern, c := range map[string]struct{ event, says string }{
		"PUT /v1/settings/business-hours": {"settings.business_hours_changed", "08:00 to 18:00, mon, America/Chicago"},
		"PUT /v1/settings/email-format":   {"settings.email_format_changed", "Email format saved."},
		"PUT /v1/settings/clio":           {"settings.clio_changed", "Clio settings saved."},
	} {
		method, path, _ := strings.Cut(pattern, " ")
		s.want(t, 204, "", testkit.AdminEmail, method, path, forms[pattern])
		line := read[[]auditLine](t, s, testkit.AdminEmail, "/v1/audit-events")[0]
		if line.Event != c.event || line.Actor != testkit.AdminEmail || !strings.Contains(line.Details, c.says) {
			t.Errorf("%s: %+v", pattern, line)
		}
	}
}

type versionLine struct {
	Version, CreatedBy, Text string
	CreatedAt                time.Time
	Active                   bool
}

func TestTheVersionsOfTheInstructions(t *testing.T) {
	s := newSite(t)
	versions := func(email string) []versionLine {
		t.Helper()
		return read[struct{ Instructions []versionLine }](t, s, email, "/v1/settings").Instructions
	}
	// Another firm starts at v1, whatever this one has.
	s.want(t, 204, "", otherAdmin, "POST", "/v1/instructions", map[string]string{"text": "Theirs."})
	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/instructions", map[string]string{"text": "  Private words.\nTwo lines. "})

	ours := versions(testkit.AdminEmail)
	if len(ours) != 2 || ours[0] != (versionLine{"v2", testkit.AdminEmail, "Private words.\nTwo lines.", morning, false}) || ours[1].Version != "v1" || !ours[1].Active {
		t.Errorf("after saving: %+v", ours)
	}
	if theirs := versions(otherAdmin); len(theirs) != 1 || theirs[0].Version != "v1" || theirs[0].Text != "Theirs." || theirs[0].Active {
		t.Errorf("the other firm's: %+v", theirs)
	}
	line := read[[]auditLine](t, s, testkit.AdminEmail, "/v1/audit-events")[0]
	if line.Event != "instructions.version_created" || line.Resource != "Instructions v2" || strings.Contains(line.Details, "Private") {
		t.Errorf("audit record: %+v", line)
	}

	s.want(t, 204, "", testkit.AdminEmail, "POST", "/v1/instructions/v2/activate", nil)
	if ours = versions(testkit.AdminEmail); !ours[0].Active || ours[1].Active {
		t.Errorf("after activating v2: %+v", ours)
	}
	if theirs := versions(otherAdmin); theirs[0].Active {
		t.Error("the other firm's version became active")
	}
	if line = read[[]auditLine](t, s, testkit.AdminEmail, "/v1/audit-events")[0]; line.Details != "v2 replaced v1 as the active version." {
		t.Errorf("audit record: %+v", line)
	}
	for _, id := range []string{"v0", "v3", "2", "V2", "R-2", "v", "v-1", "v99999999999999999999"} {
		s.want(t, 404, `"not_found"`, testkit.AdminEmail, "POST", "/v1/instructions/"+id+"/activate", nil)
	}
	if ours = versions(testkit.AdminEmail); !ours[0].Active {
		t.Error("a refused request changed the active version")
	}
}

type connectionLine struct {
	ID, Provider, Name, Status string
	Account, Note              *string
	IsDefault, CanRemove       bool
	LastCheckedAt              *time.Time
}

// "canRemove" is what DELETE then answers.
func TestWhichMailboxCanBeRemoved(t *testing.T) {
	s := newSite(t)
	for name, c := range map[string]struct {
		status, account string
		sends           bool
		code            string // empty when it can go
	}{
		"never connected":                  {"not_connected", "", false, ""},
		"connected":                        {"connected", "a@firm.example", false, "connected"},
		"needs reconnecting":               {"needs_reconnecting", "b@firm.example", false, "connected"},
		"was connected":                    {"not_connected", "c@firm.example", false, ""},
		"sends reminders":                  {"not_connected", "", true, "is_default"},
		"sends reminders and is connected": {"connected", "d@firm.example", true, "connected"},
	} {
		t.Run(name, func(t *testing.T) {
			s.exec(t, "update integrations set is_default = not $1 where id = $2", c.sends, s.MailboxID)
			id := s.one(t, `insert into integrations (firm_id, provider, name, status, account_reference, is_default)
				values ($1, 'gmail', $2, $3, nullif($4, ''), $5) returning id::text`, s.FirmID, name, c.status, c.account, c.sends)
			defer s.exec(t, "delete from integrations where id = $1", id)
			list := read[struct{ Connections []connectionLine }](t, s, testkit.AdminEmail, "/v1/connections").Connections
			i := slices.IndexFunc(list, func(l connectionLine) bool { return l.ID == id })
			if i < 0 || list[i].CanRemove != (c.code == "") {
				t.Errorf("listed: %+v", list)
			}
			status, code := 204, ""
			if c.code != "" {
				status, code = 409, `"code":"`+c.code+`"`
			}
			s.want(t, status, code, testkit.AdminEmail, "DELETE", "/v1/connections/"+id, nil)
			if left := s.one(t, "select count(*)::text from integrations where id = $1", id); (left == "0") != (c.code == "") {
				t.Errorf("%s left", left)
			}
		})
	}
}

func TestTheConnectionsScreen(t *testing.T) {
	s := newSite(t)
	s.exec(t, `insert into integrations (firm_id, provider, name, status, account_reference, status_note, last_successful_sync_at)
		values ($1, 'gmail', 'Zeta', 'connected', 'zeta@firm.example', '', null),
			($1, 'gmail', 'Alpha', 'needs_reconnecting', 'alpha@firm.example', 'Reconnect this mailbox.', '2026-12-23T09:30:00-05')`, s.FirmID)
	s.exec(t, `insert into gmail_labels (firm_id, integration_id, label_name, found) select firm_id, id, 'Email Replies', true from integrations where name = 'Zeta'`)
	type screen struct {
		Connections []connectionLine
		Labels      []labelAnswer
	}
	got := read[screen](t, s, testkit.AdminEmail, "/v1/connections")
	var lines []string
	for _, c := range got.Connections {
		note, checked := "-", "-"
		if c.Note != nil {
			note = *c.Note
		}
		if c.LastCheckedAt != nil {
			checked = c.LastCheckedAt.Format(time.RFC3339)
		}
		lines = append(lines, strings.Join([]string{c.Provider, c.Name, c.Status, note, checked}, "|"))
	}
	// The mailbox that sends reminders first, Clio last.
	want := []string{
		"Gmail|Closings mailbox|connected|Reminders are sent from this mailbox.|-",
		"Gmail|Alpha|needs_reconnecting|Reconnect this mailbox.|2026-12-23T14:30:00Z",
		"Gmail|Zeta|connected|-|-",
		"Clio|Clio|connected|-|-",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	// Both labels of the sending mailbox, checked or not, and of another one only when it was checked.
	labels := []labelAnswer{{"Task Draft (Clio)", false, testkit.MailboxAddress}, {"Email Replies", false, testkit.MailboxAddress},
		{"Task Draft (Clio)", false, "zeta@firm.example"}, {"Email Replies", true, "zeta@firm.example"}}
	if got.Labels[0] != labels[0] || got.Labels[1] != labels[1] || !slices.Contains(got.Labels, labels[3]) ||
		slices.ContainsFunc(got.Labels, func(l labelAnswer) bool { return l.Mailbox == "alpha@firm.example" }) {
		t.Errorf("labels: %+v", got.Labels)
	}
}

// Two administrators work on the same screen at the same moment.
func TestTwoMailboxesAddedAtOnce(t *testing.T) {
	s := newSite(t)
	add := func(names ...string) (statuses []int) {
		statuses = make([]int, len(names))
		var group gosync.WaitGroup
		for i, name := range names {
			group.Go(func() {
				statuses[i], _ = s.call(t, otherAdmin, "POST", "/v1/connections", map[string]string{"name": name})
			})
		}
		group.Wait()
		slices.Sort(statuses)
		return statuses
	}
	if got := add("One", "Two", "Three", "Four"); !slices.Equal(got, []int{204, 204, 204, 204}) {
		t.Errorf("four names: %v", got)
	}
	if n := s.one(t, "select count(*)::text from integrations where firm_id = $1 and is_default", s.otherID); n != "1" {
		t.Errorf("%s mailboxes send reminders, want the first one only", n)
	}
	if got := add("Same", "SAME"); !slices.Equal(got, []int{204, 422}) {
		t.Errorf("the same name twice: %v", got)
	}
}

func TestALabelIsMadeOnce(t *testing.T) {
	create := func(t *testing.T, s *site, label string) int {
		status, _ := s.call(t, testkit.AdminEmail, "POST", "/v1/gmail-labels", map[string]string{"mailbox": testkit.MailboxAddress, "label": label})
		return status
	}
	t.Run("a double click", func(t *testing.T) {
		s := newSite(t)
		var statuses [4]int
		var group gosync.WaitGroup
		for i := range statuses {
			group.Go(func() { statuses[i] = create(t, s, "Task Draft (Clio)") })
		}
		group.Wait()
		if !slices.Contains(statuses[:], 204) || slices.ContainsFunc(statuses[:], func(c int) bool { return c != 204 && c != 409 }) {
			t.Errorf("statuses: %v", statuses)
		}
		if labels := s.Mailbox.Labels(); !slices.Equal(labels, []string{"Task Draft (Clio)"}) {
			t.Errorf("labels: %v", labels)
		}
		if n := s.one(t, "select count(*)::text from audit_events where event_type = 'gmail.create_label'"); n != "1" {
			t.Errorf("%s records of making it, want 1", n)
		}
	})
	t.Run("the firm has it in another case", func(t *testing.T) {
		s := newSite(t)
		s.Mailbox.AddLabel("email replies")
		if status := create(t, s, "Email Replies"); status != 204 {
			t.Errorf("status %d", status)
		}
		if labels := s.Mailbox.Labels(); !slices.Equal(labels, []string{"email replies"}) {
			t.Errorf("labels: %v", labels)
		}
		s.want(t, 200, `{"label":"Email Replies","found":true`, testkit.AdminEmail, "GET", "/v1/connections", nil)
	})
}
