package api

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"luxora/backend/contract"
	"luxora/backend/internal/testkit"
)

type bankFile struct {
	ID, Status, ClioNumber, PropertyAddress, Client, Lender, ReferredBy, FileCategory, Issues, TitleCTC, LenderCTC, Remarks string
	ReceivedOn, ClosedOn, MonthYear                                                                                         *string
	Version                                                                                                                 int
}

func (s *site) bankFiles(t *testing.T, email string) (files []bankFile) {
	t.Helper()
	body := s.want(t, 200, "", email, "GET", "/v1/bank-files", nil)
	if err := contract.SameShape([]byte(body), "bank-files.json"); err != nil {
		t.Error(err)
	}
	if err := json.Unmarshal([]byte(body), &files); err != nil {
		t.Fatal(err)
	}
	return files
}

// wrongFields sends a form and returns the fields that the answer names.
func (s *site) wrongFields(t *testing.T, method, path string, form map[string]any) string {
	t.Helper()
	status, answer := s.call(t, testkit.StaffEmail, method, path, form)
	if status == 204 {
		return ""
	}
	var body errorBody
	if err := json.Unmarshal([]byte(answer), &body); err != nil || status != 422 {
		t.Fatalf("%d %s, want 422", status, answer)
	}
	return strings.Join(slices.Sorted(maps.Keys(body.Error.Fields)), " ")
}

func newBankFile(changes map[string]any) map[string]any {
	form := map[string]any{"receivedOn": "2026-12-07", "propertyAddress": "14 Example Street", "client": "Dana Delgado", "lender": "First Example Bank"}
	maps.Copy(form, changes)
	return form
}

func text(length int) string { return strings.Repeat("é", length) } // characters count, not bytes

func TestStaffKeepTheBankFiles(t *testing.T) {
	s := newSite(t)
	const path = "/v1/bank-files"
	if files := s.bankFiles(t, testkit.StaffEmail); len(files) != 0 {
		t.Fatalf("a new firm has %+v", files)
	}
	all := newBankFile(map[string]any{"clioNumber": " C - 10421 ", "referredBy": "Pat Quill", "fileCategory": "Refinance", "issues": "Payoff\r\nmissing",
		"titleCtc": "2026-12-18", "lenderCtc": "Waiting", "closedOn": "2027-01-05", "remarks": "=1+1"})
	s.want(t, 204, "", testkit.StaffEmail, "POST", path, all)
	files := s.bankFiles(t, testkit.AdminEmail)
	if len(files) != 1 {
		t.Fatalf("%+v", files)
	}
	f := files[0]
	if f.Status != "Active" || f.ClioNumber != "C - 10421" || *f.ReceivedOn != "2026-12-07" || f.PropertyAddress != "14 Example Street" ||
		f.Client != "Dana Delgado" || f.Lender != "First Example Bank" || f.ReferredBy != "Pat Quill" || f.FileCategory != "Refinance" ||
		f.Issues != "Payoff\nmissing" || f.TitleCTC != "2026-12-18" || f.LenderCTC != "Waiting" || *f.ClosedOn != "2027-01-05" ||
		f.Remarks != "=1+1" || f.Version != 1 || *f.MonthYear != "2027-01" {
		t.Errorf("created: %+v", f)
	}

	// Editing needs the address only, and what is left empty is emptied.
	edit := map[string]any{"status": "Closed", "propertyAddress": "9 Sample Avenue", "version": 1}
	s.want(t, 204, "", testkit.AdminEmail, "PUT", path+"/"+f.ID, edit)
	f = s.bankFiles(t, testkit.StaffEmail)[0]
	if f.Status != "Closed" || f.PropertyAddress != "9 Sample Avenue" || f.Client != "" || f.ReceivedOn != nil || f.ClosedOn != nil || f.MonthYear != nil || f.Version != 2 {
		t.Errorf("edited: %+v", f)
	}
	if who := s.one(t, "select (created_by = $1 and updated_by = $2)::text from bank_files", s.StaffID, s.AdminID); who != "true" {
		t.Error("the row does not say who created and who changed it")
	}

	// Someone who still looks at version 1 is told, and changes nothing.
	edit["status"] = "Dead"
	s.want(t, 409, `"changed"`, testkit.StaffEmail, "PUT", path+"/"+f.ID, edit)
	if now := s.bankFiles(t, testkit.StaffEmail)[0]; now.Status != "Closed" || now.Version != 2 {
		t.Errorf("after a refused save: %+v", now)
	}

	// The audit log names the file and the fields, never what is in them; and so does our log.
	lines := s.one(t, "select string_agg(audit_events::text, E'\n' order by created_at, event_type) from audit_events where resource_type = 'bank_file'")
	if strings.Count(lines, "\n") != 1 || !strings.Contains(lines, "bank_file.created") || !strings.Contains(lines, f.ID+" was changed: File status, CLIO number, Received on,") {
		t.Errorf("the audit log: %s", lines)
	}
	for _, value := range []string{"Example Street", "Sample Avenue", "Delgado", "First Example", "10421", "Quill", "Refinance", "Payoff", "Waiting", "1+1", "2027-01-05"} {
		if strings.Contains(lines, value) || strings.Contains(s.log.String(), value) {
			t.Errorf("a log holds %q", value)
		}
	}
}

func TestABankFilesFormIsChecked(t *testing.T) {
	s := newSite(t)
	const path = "/v1/bank-files"
	s.want(t, 204, "", testkit.StaffEmail, "POST", path, newBankFile(nil))
	file := path + "/" + s.bankFiles(t, testkit.StaffEmail)[0].ID

	if got := s.wrongFields(t, "POST", path, map[string]any{}); got != "client lender propertyAddress receivedOn" {
		t.Errorf("an empty new file: %q", got)
	}
	if got := s.wrongFields(t, "PUT", file, map[string]any{}); got != "propertyAddress status version" {
		t.Errorf("an empty edit: %q", got)
	}
	for _, field := range []string{"client", "lender", "propertyAddress", "receivedOn"} {
		if got := s.wrongFields(t, "POST", path, newBankFile(map[string]any{field: "  "})); got != field {
			t.Errorf("without %s: %q", field, got)
		}
	}
	for field, limit := range map[string]int{"clioNumber": 40, "propertyAddress": 300, "client": 250, "lender": 250, "referredBy": 250, "fileCategory": 150,
		"issues": 4000, "titleCtc": 250, "lenderCtc": 250, "remarks": 4000} {
		if got := s.wrongFields(t, "POST", path, newBankFile(map[string]any{field: text(limit)})); got != "" {
			t.Errorf("%s of %d characters: %q", field, limit, got)
		}
		if got := s.wrongFields(t, "POST", path, newBankFile(map[string]any{field: text(limit + 1)})); got != field {
			t.Errorf("%s of %d characters: %q", field, limit+1, got)
		}
	}
	for _, status := range []string{"Scheduled", "Active", "Adjourned", "Hold", "Closed", "Dead"} {
		if got := s.wrongFields(t, "POST", path, newBankFile(map[string]any{"status": status})); got != "" {
			t.Errorf("%s: %q", status, got)
		}
	}
	for _, status := range []string{"active", "Open", "Cancelled"} {
		if got := s.wrongFields(t, "POST", path, newBankFile(map[string]any{"status": status})); got != "status" {
			t.Errorf("%s: %q", status, got)
		}
	}
	for _, field := range []string{"receivedOn", "closedOn"} {
		for _, date := range []string{"2026-02-30", "12/07/2026", "2026-12-07T10:00:00Z", "0026-12-07", "soon"} {
			if got := s.wrongFields(t, "POST", path, newBankFile(map[string]any{field: date})); got != field {
				t.Errorf("%s %q: %q", field, date, got)
			}
		}
	}
}

func TestAnotherFirmsBankFilesAreNotSeenOrChanged(t *testing.T) {
	s := newSite(t)
	const path = "/v1/bank-files"
	s.want(t, 204, "", testkit.StaffEmail, "POST", path, newBankFile(nil))
	id := s.bankFiles(t, testkit.StaffEmail)[0].ID
	if theirs := s.bankFiles(t, otherAdmin); len(theirs) != 0 {
		t.Errorf("the other firm sees %+v", theirs)
	}
	s.want(t, 404, `"not_found"`, otherAdmin, "PUT", path+"/"+id, map[string]any{"status": "Dead", "propertyAddress": "Stolen", "version": 1})
	if f := s.bankFiles(t, testkit.StaffEmail)[0]; f.Status != "Active" || f.Version != 1 {
		t.Errorf("the other firm changed it: %+v", f)
	}
}

// Of two people who save the same file at once, one is told that it changed. Neither change is
// lost without a word.
func TestTwoPeopleSaveOneBankFile(t *testing.T) {
	s := newSite(t)
	const path = "/v1/bank-files"
	s.want(t, 204, "", testkit.StaffEmail, "POST", path, newBankFile(nil))
	file := path + "/" + s.bankFiles(t, testkit.StaffEmail)[0].ID
	statuses := make([]int, 4)
	var requests []func()
	for i := range statuses {
		requests = append(requests, func() {
			statuses[i], _ = s.call(t, testkit.StaffEmail, "PUT", file, newBankFile(map[string]any{"status": "Hold", "version": 1, "remarks": strings.Repeat("x", i+1)}))
		})
	}
	// Nobody can change the row while it is held, and everybody can read it.
	s.meanwhile(t, "select from bank_files for share", "select", requests...)
	saved := slices.Index(statuses, 204)
	for i, status := range statuses {
		if i != saved && status != 409 {
			t.Errorf("the statuses are %v, want one 204 and the rest 409", statuses)
			break
		}
	}
	if f := s.bankFiles(t, testkit.StaffEmail)[0]; saved < 0 || f.Version != 2 || len(f.Remarks) != saved+1 {
		t.Errorf("saved by request %d: version %d, remarks %q", saved, f.Version, f.Remarks)
	}
}

// The file that was received last comes first, and a file without a date comes last.
func TestTheOrderOfTheBankFiles(t *testing.T) {
	s := newSite(t)
	for _, date := range []any{"2026-12-05", nil, "2026-12-20", "2026-12-07"} {
		s.exec(t, "insert into bank_files (firm_id, property_address, received_on) values ($1, coalesce($2::text, 'no date'), $2::text::date)", s.FirmID, date)
	}
	var got []string
	for _, f := range s.bankFiles(t, testkit.StaffEmail) {
		got = append(got, f.PropertyAddress)
	}
	if strings.Join(got, ", ") != "2026-12-20, 2026-12-07, 2026-12-05, no date" {
		t.Errorf("the order: %v", got)
	}
}
