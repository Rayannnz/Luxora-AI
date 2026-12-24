package contract_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"luxora/backend/contract"
	"luxora/backend/internal/core"
)

// core.DailyReport is stored and served as it is, so it must match the contract in both
// directions: the contract file decodes into it with nothing left over, and what it encodes
// has the contract's shape.
func TestDailyReportTypeMatchesTheContract(t *testing.T) {
	body, err := contract.File("daily-report.json")
	if err != nil {
		t.Fatal(err)
	}
	var report core.DailyReport
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil {
		t.Fatalf("the contract file does not fit core.DailyReport: %v", err)
	}
	if report.Date.String() != "2026-12-23" || len(report.Reminders) == 0 || report.Reminders[0].Label != core.LabelTaskDraft {
		t.Errorf("decoded report looks wrong: date %s, %d reminders", report.Date, len(report.Reminders))
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.SameShape(encoded, "daily-report.json"); err != nil {
		t.Error(err)
	}
}
