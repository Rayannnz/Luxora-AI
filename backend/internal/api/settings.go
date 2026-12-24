package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/audit"
	"luxora/backend/internal/auth"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/evaluation"
)

// The settings forms. The rules and messages are those of the web app's schema.ts.

func (s *Server) settings(r *http.Request) (any, error) {
	type aiAnswer struct {
		Provider       core.AIProvider `json:"provider"`
		Endpoint       string          `json:"endpoint"`
		Model          string          `json:"model"`
		APIKey         string          `json:"apiKey"` // always empty: the key is never returned
		HasSavedKey    bool            `json:"hasSavedKey"`
		TimeoutSeconds int             `json:"timeoutSeconds"`
		ContextTokens  int             `json:"contextTokens"`
		ConcurrentJobs int             `json:"concurrentJobs"`
	}
	type hoursAnswer struct {
		Timezone string   `json:"timezone"`
		OpensAt  string   `json:"opensAt"`
		ClosesAt string   `json:"closesAt"`
		Days     []string `json:"days"`
	}
	type formatAnswer struct {
		SignOffLine      string `json:"signOffLine"`
		Footer           string `json:"footer"`
		FollowUpTaskRule string `json:"followUpTaskRule"`
	}
	type versionAnswer struct {
		Version   string    `json:"version"`
		CreatedAt time.Time `json:"createdAt"`
		CreatedBy string    `json:"createdBy"`
		Active    bool      `json:"active"`
		Text      string    `json:"text"`
	}
	type sendingAnswer struct {
		Reminders bool `json:"reminders"`
		Answers   bool `json:"answers"`
	}
	var answer struct {
		AI            aiAnswer         `json:"ai"`
		AIEvaluations []evaluation.Run `json:"aiEvaluations"`
		Clio          clioSettings     `json:"clio"`
		BusinessHours hoursAnswer      `json:"businessHours"`
		EmailFormat   formatAnswer     `json:"emailFormat"`
		Sending       sendingAnswer    `json:"sending"`
		Instructions  []versionAnswer  `json:"instructions"`
	}
	answer.Instructions = []versionAnswer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		answer.AI = aiAnswer{Provider: firm.AI.Provider, Endpoint: firm.AI.Endpoint, Model: firm.AI.Model, HasSavedKey: firm.AI.HasKey,
			TimeoutSeconds: firm.AI.TimeoutSeconds, ContextTokens: firm.AI.ContextTokens, ConcurrentJobs: firm.AI.ConcurrentJobs}
		answer.BusinessHours = hoursAnswer{firm.Timezone, firm.OpensAt, firm.ClosesAt, append([]string{}, firm.WorkingDays...)}
		answer.EmailFormat = formatAnswer{firm.SignOffLine, firm.Footer, firm.FollowUpTaskRule}
		answer.Sending = sendingAnswer{firm.SendReminders, firm.SendAnswers}
		answer.Clio = clioSettingsOf(firm)
		if answer.AIEvaluations, err = evaluation.Latest(ctx, tx, firm.AI); err != nil {
			return err
		}

		rows, err := tx.Query(ctx, "select version, created_at, created_by_name, active, body from instruction_versions order by version desc")
		if err != nil {
			return err
		}
		var v versionAnswer
		var number int
		_, err = pgx.ForEachRow(rows, []any{&number, &v.CreatedAt, &v.CreatedBy, &v.Active, &v.Text}, func() error {
			v.Version, v.CreatedAt = fmt.Sprintf("v%d", number), v.CreatedAt.UTC()
			answer.Instructions = append(answer.Instructions, v)
			return nil
		})
		return err
	})
	return answer, err
}

// wholeNumber checks a number field. JSON's numbers may have a fraction, and an empty field
// arrives as null or not at all.
func wholeNumber(fields map[string]string, name, label string, value *float64, low, high int) int {
	switch {
	case value == nil:
		fields[name] = "Enter " + label + " as a number."
	case *value != math.Trunc(*value):
		fields[name] = "Use a whole number."
	case *value < float64(low):
		fields[name] = fmt.Sprintf("Must be at least %d.", low)
	case *value > float64(high):
		fields[name] = fmt.Sprintf("Must be at most %d.", high)
	default:
		return int(*value)
	}
	return 0
}

func isWebAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https")
}

func (s *Server) saveAI(r *http.Request) error {
	var body struct {
		Provider       core.AIProvider `json:"provider"`
		Endpoint       string          `json:"endpoint"`
		Model          string          `json:"model"`
		APIKey         string          `json:"apiKey"`
		TimeoutSeconds *float64        `json:"timeoutSeconds"`
		ContextTokens  *float64        `json:"contextTokens"`
		ConcurrentJobs *float64        `json:"concurrentJobs"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	typed := core.NewSecret(strings.TrimSpace(body.APIKey))
	next := core.AISettings{Provider: body.Provider, Endpoint: strings.TrimSpace(body.Endpoint), Model: strings.TrimSpace(body.Model)}
	fields := map[string]string{}
	next.TimeoutSeconds = wholeNumber(fields, "timeoutSeconds", "the timeout", body.TimeoutSeconds, 5, 600)
	next.ContextTokens = wholeNumber(fields, "contextTokens", "the context size", body.ContextTokens, 1024, 1_000_000)
	next.ConcurrentJobs = wholeNumber(fields, "concurrentJobs", "the number of jobs", body.ConcurrentJobs, 1, 32)
	if !slices.Contains([]core.AIProvider{core.AILocal, core.AIBedrock, core.AIOpenAI}, next.Provider) {
		fields["provider"] = "Choose one of the providers."
	}
	switch {
	case next.Model == "":
		fields["model"] = "Enter the model name."
	case len(next.Model) > 500:
		fields["model"] = "Keep it under 500 characters."
	}
	switch {
	case next.Endpoint == "" && next.Provider == core.AILocal:
		fields["endpoint"] = "A local model needs the address it is served at."
	case next.Endpoint != "" && !isWebAddress(next.Endpoint):
		fields["endpoint"] = "Enter an address that starts with http:// or https://."
	case len(next.Endpoint) > 500:
		fields["endpoint"] = "Keep it under 500 characters."
	}
	// The key goes into a request header, which cannot hold a space or a line break.
	if strings.ContainsFunc(typed.Reveal(), func(c rune) bool { return c <= ' ' || c > '~' }) {
		fields["apiKey"] = "This key has a character that a key cannot have. Paste it again."
	}

	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		saved := firm.AI
		// The saved key is kept only for the address it was saved for, so it can never be sent
		// to a new one.
		keepKey := typed.IsEmpty() && saved.HasKey && ai.SameTarget(next, saved)
		if next.Provider != core.AILocal && typed.IsEmpty() && !keepKey && fields["provider"] == "" {
			fields["apiKey"] = "A cloud provider needs a key."
		}
		if len(fields) > 0 {
			return invalid(fields)
		}
		key := typed
		if keepKey {
			key = core.NewSecret("saved") // only whether there is a key matters to the check
		}
		if _, err := ai.New(next, key, s.AIOptions); err != nil {
			// Everything else was checked above, so what is left to refuse is the address.
			// These errors are fixed sentences and never quote a setting.
			reason, known := strings.CutPrefix(err.Error(), ai.ErrNotConfigured.Error()+": ")
			if !known {
				return err
			}
			return invalid(map[string]string{"endpoint": sentence(reason) + "."})
		}

		var sealed []byte
		if !typed.IsEmpty() {
			if sealed, err = connect.SealAIKey(s.Box, firm.ID, typed); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
			update firms set ai_provider = $1, ai_endpoint = $2, ai_model = $3,
				ai_timeout_seconds = $4, ai_context_tokens = $5, ai_concurrent_jobs = $6,
				ai_key_encrypted = case when $7 then ai_key_encrypted else $8::bytea end
			where id = current_firm()`,
			string(next.Provider), next.Endpoint, next.Model, next.TimeoutSeconds, next.ContextTokens, next.ConcurrentJobs,
			keepKey, sealed)
		if err != nil {
			return err
		}

		event := audit.Event{Type: "settings.ai_changed", Summary: "AI settings saved."}
		if next.Provider != saved.Provider {
			event.Type = "settings.ai_provider_changed"
			event.Summary = fmt.Sprintf("Provider changed from %s to %s.", saved.Provider, next.Provider)
		} else if !ai.SameTarget(next, saved) {
			event.Summary += " The endpoint changed."
		}
		if next.Model != saved.Model {
			event.Summary += " The model changed."
		}
		switch {
		case !typed.IsEmpty():
			event.Summary += " A new key was saved."
		case saved.HasKey && !keepKey:
			event.Summary += " The saved key was removed."
		}
		return recordSettings(ctx, tx, user, event)
	})
}

func recordSettings(ctx context.Context, tx pgx.Tx, user core.User, e audit.Event) error {
	e.ActorID, e.ActorName, e.ResourceType = user.ID, user.Name, "settings"
	return audit.Record(ctx, tx, e)
}

var (
	// ponytail: United States timezones only, as in the web form. Add more in both places.
	timezones = []string{"America/New_York", "America/Chicago", "America/Denver", "America/Phoenix",
		"America/Los_Angeles", "America/Anchorage", "Pacific/Honolulu"}
	weekdays  = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	timeOfDay = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

func (s *Server) saveBusinessHours(r *http.Request) error {
	var body struct {
		Timezone string   `json:"timezone"`
		OpensAt  string   `json:"opensAt"`
		ClosesAt string   `json:"closesAt"`
		Days     []string `json:"days"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	fields := map[string]string{}
	if !slices.Contains(timezones, body.Timezone) {
		fields["timezone"] = "Choose one of the timezones."
	}
	if !timeOfDay.MatchString(body.OpensAt) {
		fields["opensAt"] = "Enter a time."
	}
	if !timeOfDay.MatchString(body.ClosesAt) {
		fields["closesAt"] = "Enter a time."
	} else if fields["opensAt"] == "" && body.ClosesAt <= body.OpensAt {
		fields["closesAt"] = "The closing time must be after the opening time."
	}
	// Kept in the order of the week, each day once.
	days := []string{}
	for _, d := range weekdays {
		if slices.Contains(body.Days, d) {
			days = append(days, d)
		}
	}
	if slices.ContainsFunc(body.Days, func(d string) bool { return !slices.Contains(weekdays, d) }) {
		fields["days"] = "Choose days of the week."
	} else if len(days) == 0 {
		fields["days"] = "Choose at least one day."
	}
	if len(fields) > 0 {
		return invalid(fields)
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if _, err := tx.Exec(ctx, `update firms set timezone = $1, opens_at = $2::text::time, closes_at = $3::text::time, working_days = $4
			where id = current_firm()`, body.Timezone, body.OpensAt, body.ClosesAt, days); err != nil {
			return err
		}
		// Work that sleeps until the old opening time is asked again now. A job for which it
		// is still too early checks the new hours itself and goes back to sleep.
		// ponytail: this wakes every sleeping job of the firm, also one that waits for a rate
		// limit, at the cost of one early request each. Record why a job sleeps if that matters.
		if _, err := tx.Exec(ctx, `update `+riverJobs+` set scheduled_at = now()
			where state = 'scheduled' and scheduled_at > now() and args ->> 'firm_id' = current_firm()::text`); err != nil {
			return err
		}
		return recordSettings(ctx, tx, user, audit.Event{Type: "settings.business_hours_changed",
			Summary: fmt.Sprintf("Business hours set to %s to %s, %s, %s.", body.OpensAt, body.ClosesAt, strings.Join(days, " "), body.Timezone)})
	})
}

func (s *Server) saveEmailFormat(r *http.Request) error {
	var body struct {
		SignOffLine      string `json:"signOffLine"`
		Footer           string `json:"footer"`
		FollowUpTaskRule string `json:"followUpTaskRule"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	clean := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	signOff, footer, rule := clean(body.SignOffLine), clean(body.Footer), clean(body.FollowUpTaskRule)
	fields := map[string]string{}
	if signOff == "" {
		fields["signOffLine"] = "Enter the sign-off line."
	} else if utf8.RuneCountInString(signOff) > 100 {
		fields["signOffLine"] = "Keep it under 100 characters."
	}
	if utf8.RuneCountInString(footer) > 2000 {
		fields["footer"] = "Keep it under 2,000 characters."
	}
	if rule == "" {
		fields["followUpTaskRule"] = "Enter the text that a follow-up task name contains."
	}
	if len(fields) > 0 {
		return invalid(fields)
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if _, err := tx.Exec(ctx, "update firms set sign_off_line = $1, footer = $2, follow_up_task_rule = $3 where id = current_firm()",
			signOff, footer, rule); err != nil {
			return err
		}
		return recordSettings(ctx, tx, user, audit.Event{Type: "settings.email_format_changed", Summary: "Email format saved."})
	})
}

// saveSending switches automatic sending on or off (PRD FR-09). It is the firm's own decision
// that the system may send what it wrote, so both values must be given: a body that leaves
// one out switches nothing on by accident.
func (s *Server) saveSending(r *http.Request) error {
	var body struct {
		Reminders *bool `json:"reminders"`
		Answers   *bool `json:"answers"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	fields := map[string]string{}
	if body.Reminders == nil {
		fields["reminders"] = "Choose on or off."
	}
	if body.Answers == nil {
		fields["answers"] = "Choose on or off."
	}
	if len(fields) > 0 {
		return invalid(fields)
	}
	onOff := func(on bool) string {
		if on {
			return "on"
		}
		return "off"
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if _, err := tx.Exec(ctx, "update firms set send_reminders = $1, send_answers = $2 where id = current_firm()",
			*body.Reminders, *body.Answers); err != nil {
			return err
		}
		return recordSettings(ctx, tx, user, audit.Event{Type: "settings.sending_changed",
			Summary:  fmt.Sprintf("Automatic sending set: reminders %s, answers %s.", onOff(*body.Reminders), onOff(*body.Answers)),
			Metadata: map[string]any{"reminders": *body.Reminders, "answers": *body.Answers}})
	})
}

// clioSettings is what the product looks for in the firm's own Clio, and how often it reads
// Gmail. An empty field name means the firm does not use that field.
type clioSettings struct {
	LawFirmName         string   `json:"lawFirmName"`
	LawFirmEmail        string   `json:"lawFirmEmail"`
	LawFirmTelephone    string   `json:"lawFirmTelephone"`
	TitleCompany        string   `json:"titleCompany"`
	LenderAttorney      string   `json:"lenderAttorney"`
	SpecialInstructions string   `json:"specialInstructions"`
	Dead                string   `json:"dead"`
	BankClosing         string   `json:"bankClosing"`
	AttorneyRoles       []string `json:"attorneyRoles"`
	GmailPollSeconds    *float64 `json:"gmailPollSeconds"`
}

type clioField struct {
	key, form string // the key in custom_field_names, and the form field
	name      *string
}

func (c *clioSettings) fields() []clioField {
	return []clioField{
		{"law_firm_name", "lawFirmName", &c.LawFirmName}, {"law_firm_email", "lawFirmEmail", &c.LawFirmEmail},
		{"law_firm_telephone", "lawFirmTelephone", &c.LawFirmTelephone}, {"title_company", "titleCompany", &c.TitleCompany},
		{"lender_attorney", "lenderAttorney", &c.LenderAttorney}, {"special_instructions", "specialInstructions", &c.SpecialInstructions},
		{"dead", "dead", &c.Dead}, {"bank_closing", "bankClosing", &c.BankClosing},
	}
}

func clioSettingsOf(firm core.Firm) clioSettings {
	seconds := float64(firm.GmailPollSeconds)
	c := clioSettings{AttorneyRoles: append([]string{}, firm.AttorneyRoles...), GmailPollSeconds: &seconds}
	for _, f := range c.fields() {
		*f.name = firm.CustomFieldNames[f.key]
	}
	return c
}

func (s *Server) saveClio(r *http.Request) error {
	var body clioSettings
	if err := readBody(r, &body); err != nil {
		return err
	}
	fields, names := map[string]string{}, map[string]string{}
	var used []string
	for _, f := range body.fields() {
		name := strings.TrimSpace(*f.name)
		names[f.key] = name
		switch {
		case name == "":
		case utf8.RuneCountInString(name) > 200:
			fields[f.form] = "Keep it under 200 characters."
		case slices.ContainsFunc(used, func(u string) bool { return strings.EqualFold(u, name) }):
			// One Clio field cannot mean two things: "Yes" in DEAD would also mean a bank closing.
			fields[f.form] = "Another setting above already uses this field."
		default:
			used = append(used, name)
		}
	}
	roles := []string{}
	for _, role := range body.AttorneyRoles {
		role = strings.TrimSpace(role)
		switch {
		case !strings.ContainsFunc(role, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }):
			// The rules compare letters and digits only, so such a role would match nothing.
			fields["attorneyRoles"] = "Enter each role as it is written in Clio."
		case utf8.RuneCountInString(role) > 100:
			fields["attorneyRoles"] = "Keep each role under 100 characters."
		case slices.ContainsFunc(roles, func(o string) bool { return strings.EqualFold(o, role) }):
			fields["attorneyRoles"] = "A role is in the list twice."
		}
		roles = append(roles, role)
	}
	if len(roles) == 0 {
		fields["attorneyRoles"] = "Add at least one role."
	} else if len(roles) > 20 {
		fields["attorneyRoles"] = "Keep it to 20 roles."
	}
	// The scheduler looks for due mailboxes once a minute.
	seconds := wholeNumber(fields, "gmailPollSeconds", "the number of seconds", body.GmailPollSeconds, 60, 3600)
	if len(fields) > 0 {
		return invalid(fields)
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		saved, err := db.LoadFirm(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update firms set custom_field_names = custom_field_names || $1::jsonb, attorney_roles = $2, gmail_poll_seconds = $3
			where id = current_firm()`, names, roles, seconds); err != nil {
			return err
		}
		summary := "Clio settings saved."
		for key, name := range names {
			if saved.CustomFieldNames[key] != name {
				summary += " The names of the custom fields changed."
				break
			}
		}
		if !slices.Equal(saved.AttorneyRoles, roles) {
			summary += " The attorney roles changed."
		}
		if saved.GmailPollSeconds != seconds {
			summary += " How often Gmail is checked changed."
		}
		return recordSettings(ctx, tx, user, audit.Event{Type: "settings.clio_changed", Summary: summary})
	})
}

func (s *Server) startEvaluation(r *http.Request) error {
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		return evaluation.Start(ctx, tx, user, s.Clock.Now())
	})
	switch {
	case errors.Is(err, evaluation.ErrRunning):
		return &apiError{status: http.StatusConflict, code: "already_running", message: "The evaluation is already running."}
	case errors.Is(err, evaluation.ErrNoProvider):
		return &apiError{status: http.StatusConflict, code: "not_configured", message: "Save the AI provider's settings first."}
	}
	return err
}

func (s *Server) addInstructions(r *http.Request) error {
	var body struct {
		Text string `json:"text"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		return invalid(map[string]string{"text": "Enter the instructions."})
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		var version int
		err := tx.QueryRow(ctx, `
			insert into instruction_versions (firm_id, version, body, created_by, created_by_name, created_at)
			select current_firm(), coalesce(max(version), 0) + 1, $1, $2, $3, $4 from instruction_versions
			returning version`, text, user.ID, user.Name, s.Clock.Now()).Scan(&version)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "instructions.version_created",
			ResourceType: "instructions", ResourceID: fmt.Sprintf("v%d", version), Summary: fmt.Sprintf("v%d was saved. It is not active yet.", version)})
	})
}

func (s *Server) activateInstructions(r *http.Request) error {
	version, err := numberIn(r, "version", "v")
	if err != nil {
		return err
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		var exists bool
		var active *int64
		if err := tx.QueryRow(ctx, `select coalesce(bool_or(version = $1), false), max(version) filter (where active)
			from instruction_versions`, version).Scan(&exists, &active); err != nil {
			return err
		}
		if !exists {
			return errNotFound
		}
		summary := fmt.Sprintf("v%d is the active version.", version)
		if active != nil {
			if *active == version {
				return nil // a double click: it is active already
			}
			summary = fmt.Sprintf("v%d replaced v%d as the active version.", version, *active)
		}
		// Two statements, because the database allows one active version at every moment.
		if _, err := tx.Exec(ctx, "update instruction_versions set active = false where active"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "update instruction_versions set active = true where version = $1", version); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "instructions.version_activated",
			ResourceType: "instructions", ResourceID: fmt.Sprintf("v%d", version), Summary: summary})
	})
}

func (s *Server) changeRole(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		Role core.Role `json:"role"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if body.Role != core.RoleAdministrator && body.Role != core.RoleStaff {
		return invalid(map[string]string{"role": "Choose administrator or staff."})
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		// Two administrators demoting each other at once must not both succeed.
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		var name string
		var role core.Role
		var others int
		err := tx.QueryRow(ctx, `select name, role, (select count(*) from users where role = 'administrator' and id <> $1)
			from users where id = $1 and role <> 'none'`, id).Scan(&name, &role, &others)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil || role == body.Role {
			return err
		}
		if role == core.RoleAdministrator && others == 0 {
			return &apiError{status: http.StatusConflict, code: "last_administrator",
				message: "This is the firm's only administrator. Make someone else an administrator first."}
		}
		if _, err := tx.Exec(ctx, "update users set role = $2 where id = $1", id, string(body.Role)); err != nil {
			return err
		}
		if err := auth.EndSessions(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "user.role_changed",
			ResourceType: "user", ResourceID: id, Summary: fmt.Sprintf("Role of %s changed from %s to %s.", name, role, body.Role)})
	})
}
