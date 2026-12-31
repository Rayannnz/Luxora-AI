package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/audit"
	"luxora/backend/internal/core"
)

// The bank closing files: a list that the firm's staff keep by hand. Everyone of the firm reads
// and changes it. What is in a file is client data: it goes into no log and no audit record.

var bankStatuses = []string{"Scheduled", "Active", "Adjourned", "Hold", "Closed", "Dead"}

// bankFileForm is what a person fills in. A date is YYYY-MM-DD, or empty.
type bankFileForm struct {
	Status          string `json:"status"`
	ClioNumber      string `json:"clioNumber"`
	ReceivedOn      string `json:"receivedOn"`
	PropertyAddress string `json:"propertyAddress"`
	Client          string `json:"client"`
	Lender          string `json:"lender"`
	ReferredBy      string `json:"referredBy"`
	FileCategory    string `json:"fileCategory"`
	Issues          string `json:"issues"`
	TitleCTC        string `json:"titleCtc"`
	LenderCTC       string `json:"lenderCtc"`
	ClosedOn        string `json:"closedOn"`
	Remarks         string `json:"remarks"`
}

type bankField struct {
	name, label string // the JSON name, and the name on the screen
	value       *string
	limit       int // characters; 0 for a status or a date
}

// fields lists the fields in the order of the columns in bankColumns.
func (f *bankFileForm) fields() []bankField {
	return []bankField{
		{"status", "File status", &f.Status, 0},
		{"clioNumber", "CLIO number", &f.ClioNumber, 40},
		{"receivedOn", "Received on", &f.ReceivedOn, 0},
		{"propertyAddress", "Property address", &f.PropertyAddress, 300},
		{"client", "Client", &f.Client, 250},
		{"lender", "Lender", &f.Lender, 250},
		{"referredBy", "Referred by", &f.ReferredBy, 250},
		{"fileCategory", "File category", &f.FileCategory, 150},
		{"issues", "Issues", &f.Issues, 4000},
		{"titleCtc", "Title CTC", &f.TitleCTC, 250},
		{"lenderCtc", "Lender CTC", &f.LenderCTC, 250},
		{"closedOn", "Closed on", &f.ClosedOn, 0},
		{"remarks", "Remarks", &f.Remarks, 4000},
	}
}

const (
	bankColumns = `status, clio_number, received_on, property_address, client, lender, referred_by, file_category,
		issues, title_ctc, lender_ctc, closed_on, remarks`
	// bankValues are the fields as $1 to $13, in the same order.
	bankValues = `$1, $2, nullif($3, '')::date, $4, $5, $6, $7, $8, $9, $10, $11, nullif($12, '')::date, $13`
)

func (f *bankFileForm) args() (args []any) {
	for _, field := range f.fields() {
		args = append(args, *field.value)
	}
	return args
}

// check tidies the form and names each wrong field.
func (f *bankFileForm) check() map[string]string {
	wrong := map[string]string{}
	for _, field := range f.fields() {
		*field.value = strings.TrimSpace(strings.ReplaceAll(*field.value, "\r\n", "\n"))
		if field.limit > 0 && utf8.RuneCountInString(*field.value) > field.limit {
			wrong[field.name] = fmt.Sprintf("Keep it to %d characters.", field.limit)
		}
	}
	if !slices.Contains(bankStatuses, f.Status) {
		wrong["status"] = "Choose one of the six statuses."
	}
	if f.PropertyAddress == "" {
		wrong["propertyAddress"] = "Enter the property address."
	}
	for name, value := range map[string]string{"receivedOn": f.ReceivedOn, "closedOn": f.ClosedOn} {
		if value == "" {
			continue
		}
		// ParseDate also takes a longer text. A year such as 0026 is a slip in the date field.
		if day, err := core.ParseDate(value); err != nil || len(value) != len(time.DateOnly) || day.Year < 1900 {
			wrong[name] = "Enter a date, such as 2026-12-07."
		}
	}
	return wrong
}

// ponytail: all files in one answer, and the browser filters, sorts and pages them. Fine for a
// few thousand files; beyond that, do it here and send a page.
func (s *Server) bankFiles(r *http.Request) (any, error) {
	type answer struct {
		ID              string     `json:"id"`
		Status          string     `json:"status"`
		ClioNumber      string     `json:"clioNumber"`
		ReceivedOn      *core.Date `json:"receivedOn"`
		PropertyAddress string     `json:"propertyAddress"`
		Client          string     `json:"client"`
		Lender          string     `json:"lender"`
		ReferredBy      string     `json:"referredBy"`
		FileCategory    string     `json:"fileCategory"`
		Issues          string     `json:"issues"`
		TitleCTC        string     `json:"titleCtc"`
		LenderCTC       string     `json:"lenderCtc"`
		ClosedOn        *core.Date `json:"closedOn"`
		Remarks         string     `json:"remarks"`
		Version         int        `json:"version"`
		// MonthYear is the month of ClosedOn as YYYY-MM. It is never stored.
		MonthYear *string `json:"monthYear"`
	}
	out := []answer{}
	err := s.inFirm(r, func(ctx context.Context, tx pgx.Tx, _ core.User) error {
		rows, err := tx.Query(ctx, "select id::text, "+bankColumns+`, version, null::text
			from bank_files order by received_on desc nulls last, created_at desc, id`)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[answer])
		for i := range found {
			if closed := found[i].ClosedOn; closed != nil {
				month := closed.String()[:len("2006-01")]
				found[i].MonthYear = &month
			}
		}
		out = append(out, found...)
		return err
	})
	return out, err
}

func (s *Server) addBankFile(r *http.Request) error {
	var body bankFileForm
	if err := readBody(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Status) == "" {
		body.Status = "Active"
	}
	wrong := body.check()
	// Only a new file needs these: old files lack them, and must stay editable.
	for name, missing := range map[string]struct{ value, message string }{
		"receivedOn": {body.ReceivedOn, "Enter the date the file was received."},
		"client":     {body.Client, "Enter the client."},
		"lender":     {body.Lender, "Enter the lender."},
	} {
		if missing.value == "" {
			wrong[name] = missing.message
		}
	}
	if len(wrong) > 0 {
		return invalid(wrong)
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		var id string
		err := tx.QueryRow(ctx, "insert into bank_files ("+bankColumns+`, firm_id, created_by, updated_by, created_at, updated_at)
			values (`+bankValues+", current_firm(), $14, $14, $15, $15) returning id::text",
			append(body.args(), user.ID, s.Clock.Now())...).Scan(&id)
		if err != nil {
			return err
		}
		return recordBankFile(ctx, tx, user, "bank_file.created", id, "Bank closing file "+id+" was created.")
	})
}

func (s *Server) saveBankFile(r *http.Request) error {
	id, err := uuidIn(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		bankFileForm
		Version int `json:"version"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	wrong := body.check()
	if body.Version < 1 {
		wrong["version"] = "Reload the page and try again."
	}
	if len(wrong) > 0 {
		return invalid(wrong)
	}
	return s.inFirm(r, func(ctx context.Context, tx pgx.Tx, user core.User) error {
		var saved bankFileForm
		var version int
		var into []any
		for _, field := range saved.fields() {
			into = append(into, field.value)
		}
		// Locked, so that of two people who save at once the second one is told.
		err := tx.QueryRow(ctx, `select status, clio_number, coalesce(to_char(received_on, 'YYYY-MM-DD'), ''), property_address, client, lender,
				referred_by, file_category, issues, title_ctc, lender_ctc, coalesce(to_char(closed_on, 'YYYY-MM-DD'), ''), remarks, version
			from bank_files where id = $1 for update`, id).Scan(append(into, &version)...)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if version != body.Version {
			return &apiError{status: http.StatusConflict, code: "changed",
				message: "Someone else saved this file first, so your change was not saved. The screen now has the newer file."}
		}
		var changed []string
		before := saved.fields()
		for i, field := range body.fields() {
			if *field.value != *before[i].value {
				changed = append(changed, field.label)
			}
		}
		if _, err := tx.Exec(ctx, "update bank_files set ("+bankColumns+", version, updated_by, updated_at) = ("+bankValues+
			", version + 1, $14, $15) where id = $16", append(body.args(), user.ID, s.Clock.Now(), id)...); err != nil {
			return err
		}
		if len(changed) == 0 {
			return nil
		}
		return recordBankFile(ctx, tx, user, "bank_file.changed", id, "Bank closing file "+id+" was changed: "+strings.Join(changed, ", ")+".")
	})
}

// recordBankFile writes the audit line. summary may hold the file's id and the names of fields,
// never what is in them.
func recordBankFile(ctx context.Context, tx pgx.Tx, user core.User, event, id, summary string) error {
	return audit.Record(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Name, Type: event,
		ResourceType: "bank_file", ResourceID: id, Summary: summary})
}
