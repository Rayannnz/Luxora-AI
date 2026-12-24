package connect_test

import (
	"testing"
	"time"

	"luxora/backend/internal/ai"
	"luxora/backend/internal/connect"
	"luxora/backend/internal/testkit"
)

// One firm must not be able to hold every AI worker, whatever its administrator saves.
func TestTheInstallationCapsWhatOneFirmMayUse(t *testing.T) {
	w := testkit.New(t, time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC))
	if _, err := w.DB.Owner.Exec(t.Context(), "update firms set ai_concurrent_jobs = 4 where id = $1", w.FirmID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ limit, want int }{{0, 4}, {9, 4}, {1, 1}} {
		open := connect.AIFromSettings(w.DB.App, w.Box, ai.Options{AllowPrivateAddresses: true, MaxJobsPerFirm: c.limit})
		_, settings, err := open(t.Context(), w.FirmID)
		if err != nil {
			t.Fatal(err)
		}
		taken := 0
		for range 6 {
			if _, ok, err := ai.AcquireSlot(t.Context(), w.DB.App, w.FirmID, settings); err != nil {
				t.Fatal(err)
			} else if ok {
				taken++
			}
		}
		if taken != c.want {
			t.Errorf("with a cap of %d the firm got %d slots, want %d", c.limit, taken, c.want)
		}
		if _, err := w.DB.Owner.Exec(t.Context(), "delete from ai_leases"); err != nil {
			t.Fatal(err)
		}
	}
}
