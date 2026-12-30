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
	"luxora/backend/internal/rules"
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
		ReminderDays     int    `json:"reminderDays"`
	}
	type versionAnswer struct {
		Version   string    `json:"version"`
		CreatedAt time.Time `json:"createdAt"`
		CreatedBy string    `json:"createdBy"`
		Active    bool      `json:"active"`
		Text      string    `json:"text"`
	}
	var answer struct {
		AI            aiAnswer         `json:"ai"`
		AIEvaluations []evaluation.Run `json:"aiEvaluations"`
		Clio          clioSettings     `json:"clio"`
		BusinessHours hoursAnswer      `json:"businessHours"`
		EmailFormat   formatAnswer     `json:"emailFormat"`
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
		answer.EmailFormat = formatAnswer{firm.SignOffLine, firm.Footer, firm.FollowUpTaskRule, firm.ReminderDays}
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

// readAI reads the AI provider form and checks each field by itself. fields names what is
// wrong. Saving, listing the models and checking a model all read the same form.
func readAI(r *http.Request) (next core.AISettings, typed core.Secret, fields map[string]string, err error) {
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
		return next, typed, nil, err
	}
	typed = core.NewSecret(strings.TrimSpace(body.APIKey))
	next = core.AISettings{Provider: body.Provider, Endpoint: strings.TrimSpace(body.Endpoint), Model: strings.TrimSpace(body.Model)}
	fields = map[string]string{}
	next.TimeoutSeconds = wholeNumber(fields, "timeoutSeconds", "the timeout", body.TimeoutSeconds, 5, 600)
	next.ContextTokens = wholeNumber(fields, "contextTokens", "the context size", body.ContextTokens, 1024, 1_000_000)
	next.ConcurrentJobs = wholeNumber(fields, "concurrentJobs", "the number of jobs", body.ConcurrentJobs, 1, 32)
	if !slices.Contains([]core.AIProvider{core.AILocal, core.AIBedrock, core.AIOpenAI, core.AIOpenRouter}, next.Provider) {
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
	return next, typed, fields, nil
}

// aiProblem turns what the ai package reports into an answer for the person at the form. Each
// sentence is our own: a provider's message can repeat the key.
func aiProblem(err error) error {
	field := func(name, message string) error { return invalid(map[string]string{name: message}) }
	unavailable := func(message string) error {
		return &apiError{status: http.StatusServiceUnavailable, code: "provider_unavailable", message: message}
	}
	var status ai.StatusError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ai.ErrNotConfigured):
		// These errors are fixed sentences and never quote a setting. The callers checked
		// everything else, so what is left to refuse is the address.
		if reason, known := strings.CutPrefix(err.Error(), ai.ErrNotConfigured.Error()+": "); known {
			return field("endpoint", sentence(reason)+".")
		}
	case errors.As(err, &status):
		switch status.Code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return field("apiKey", "The provider refused this key. Check it and paste it again.")
		case http.StatusPaymentRequired:
			return field("apiKey", "The provider says the account of this key has no credit.")
		case http.StatusTooManyRequests:
			return unavailable("The provider is busy. Try again in a moment.")
		}
		return field("model", "The provider does not offer this model, or the model cannot answer in the form Lexora needs. Choose another model.")
	case errors.Is(err, ai.ErrRefused), errors.Is(err, ai.ErrTruncated), errors.Is(err, ai.ErrBadAnswer):
		return field("model", "The model answered, but not in the form Lexora needs. Choose another model.")
	case errors.Is(err, ai.ErrTimeout):
		return unavailable("The provider did not answer in time. Try again, or choose a faster model.")
	case errors.Is(err, ai.ErrUnavailable):
		return unavailable("The provider cannot be reached. Check the address and try again in a moment.")
	}
	return err
}

// aiKey is the key that a request to the address in the form may carry: the typed one, or the
// saved one while provider and address are as saved. So a saved key never goes to a new address.
func (s *Server) aiKey(r *http.Request, next core.AISettings, typed core.Secret) (core.Secret, error) {
	if !typed.IsEmpty() {
		return typed, nil
	}
	var key core.Secret
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		firm, err := db.LoadFirm(ctx, tx)
		if err != nil || !firm.AI.HasKey || !ai.SameTarget(next, firm.AI) {
			return err
		}
		var sealed []byte
		if err := tx.QueryRow(ctx, "select ai_key_encrypted from firms where id = current_firm()").Scan(&sealed); err != nil {
			return err
		}
		key, err = connect.UnsealAIKey(s.Box, firm.ID, sealed)
		return err
	})
	return key, err
}

// aiModels lists the models of the provider in the form, for the administrator to choose from.
// Only provider, endpoint and apiKey are read. Nothing is saved and no firm data is sent.
func (s *Server) aiModels(r *http.Request) (any, error) {
	next, typed, fields, err := readAI(r)
	if err != nil {
		return nil, err
	}
	for name := range fields {
		if name != "provider" && name != "endpoint" && name != "apiKey" {
			delete(fields, name)
		}
	}
	if len(fields) > 0 {
		return nil, invalid(fields)
	}
	key, err := s.aiKey(r, next, typed)
	if err != nil {
		return nil, err
	}
	models, err := ai.ListModels(r.Context(), next, key, s.AIOptions)
	var status ai.StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case http.StatusUnauthorized, http.StatusForbidden:
			if key.IsEmpty() {
				return nil, invalid(map[string]string{"apiKey": "This provider lists its models only with a key. Paste the key first."})
			}
		case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed:
			return nil, &apiError{status: http.StatusConflict, code: "no_model_list", message: "This provider gave no list of models. Type the model's name."}
		}
	}
	if err != nil {
		return nil, aiProblem(err)
	}
	return map[string]any{"models": models}, nil
}

// checkAI asks the model in the form one small question, before anything is saved: do the
// address, the key and the model work together? No firm data is sent.
func (s *Server) checkAI(r *http.Request) error {
	next, typed, fields, err := readAI(r)
	if err != nil {
		return err
	}
	key, err := s.aiKey(r, next, typed)
	if err != nil {
		return err
	}
	if next.Provider != core.AILocal && key.IsEmpty() && fields["provider"] == "" && fields["apiKey"] == "" {
		fields["apiKey"] = "A cloud provider needs a key."
	}
	if len(fields) > 0 {
		return invalid(fields)
	}
	// ponytail: the web app gives up on an action after 30 seconds, so the check waits 20 at
	// most, whatever the firm's timeout. A slow local model fails it and can still pass the
	// evaluation, which runs as a background job.
	next.TimeoutSeconds = min(next.TimeoutSeconds, 20)
	client, err := ai.New(next, key, s.AIOptions)
	if err != nil {
		return aiProblem(err)
	}
	return aiProblem(ai.Check(r.Context(), client))
}

func (s *Server) saveAI(r *http.Request) error {
	next, typed, fields, err := readAI(r)
	if err != nil {
		return err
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
			return aiProblem(err)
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
		ReminderDays     int    `json:"reminderDays"`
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
	if body.ReminderDays < 1 || body.ReminderDays > rules.MostReminderDays {
		fields["reminderDays"] = fmt.Sprintf("Enter a whole number from 1 to %d.", rules.MostReminderDays)
	}
	if len(fields) > 0 {
		return invalid(fields)
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if _, err := tx.Exec(ctx, "update firms set sign_off_line = $1, footer = $2, follow_up_task_rule = $3, reminder_days = $4 where id = current_firm()",
			signOff, footer, rule, body.ReminderDays); err != nil {
			return err
		}
		// The follow-ups are looked at again at the next check, with the new number.
		return recordSettings(ctx, tx, user, audit.Event{Type: "settings.email_format_changed",
			Summary: fmt.Sprintf("Email format saved. A call task is proposed after %s.", plural(body.ReminderDays, "reminder day"))})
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

// setMailboxes says which mailboxes a staff member sees the work of: every mailbox, or the ones
// that are named. The daily report, the review queue and each review item follow it at the
// person's next request; nobody is signed out.
func (s *Server) setMailboxes(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		All       *bool     `json:"all"`
		Mailboxes *[]string `json:"mailboxes"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	fields := map[string]string{}
	if body.All == nil {
		fields["all"] = "Choose every mailbox, or the mailboxes this person sees."
	}
	if body.Mailboxes == nil {
		fields["mailboxes"] = "Choose the mailboxes this person sees, or none."
	}
	if len(fields) > 0 {
		return invalid(fields)
	}
	chosen := []string{}
	for _, mailbox := range *body.Mailboxes {
		if !uuidPattern.MatchString(mailbox) {
			return invalid(map[string]string{"mailboxes": "Choose mailboxes of this firm."})
		}
		if mailbox = strings.ToLower(mailbox); !slices.Contains(chosen, mailbox) {
			chosen = append(chosen, mailbox)
		}
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		if err := lockFirm(ctx, tx); err != nil {
			return err
		}
		var name, role string
		err := tx.QueryRow(ctx, "select name, role from users where id = $1 and role <> 'none' for update", id).Scan(&name, &role)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if role == string(core.RoleAdministrator) && !*body.All {
			return invalid(map[string]string{"all": "An administrator always sees every mailbox. Change the role first."})
		}
		// The names, in the order the Connections screen has them. Another firm's id, or Clio's,
		// is not among them.
		rows, err := tx.Query(ctx, `select name from integrations where provider = 'gmail' and id::text = any($1) order by is_default desc, name, id`, chosen)
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(names) != len(chosen) {
			return invalid(map[string]string{"mailboxes": "Choose mailboxes of this firm."})
		}
		if *body.All {
			chosen, names = nil, nil
		}
		if _, err := tx.Exec(ctx, "update users set all_mailboxes = $2 where id = $1", id, *body.All); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "delete from user_mailboxes where user_id = $1", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `insert into user_mailboxes (firm_id, user_id, integration_id)
			select current_firm(), $1, i.id from integrations i where i.id::text = any($2)`, id, chosen); err != nil {
			return err
		}
		summary := name + " sees every mailbox."
		switch {
		case !*body.All && len(names) == 0:
			summary = name + " sees no mailbox."
		case !*body.All:
			summary = name + " sees only: " + strings.Join(names, ", ") + "."
		}
		return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: "user.mailboxes_changed",
			ResourceType: "user", ResourceID: id, Summary: summary})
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
