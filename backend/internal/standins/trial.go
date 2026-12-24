package standins

import (
	"io"
	"net/http"
	"time"

	"luxora/backend/internal/ai/aifake"
	"luxora/backend/internal/clio/cliofake"
	"luxora/backend/internal/core"
)

// The one matter of a trial. A real mailbox has no invented conversations in it, so whoever runs
// the trial writes them: from the firm's mailbox to the contact's address, and back.
const (
	TrialMatterNumber = "2026-0412"
	TrialMatterName   = "Harlow purchase"
	TrialTask         = "Follow up with seller attorney re: signed contract"
)

// Trial serves the stand-ins of a trial with a real Gmail mailbox: Clio, and the AI for as long
// as the trial firm has not chosen a provider of its own. There is no stand-in mailbox.
//
// In this Clio the firm waits for one thing from one person, the seller's attorney of one
// matter, whose address is contactEmail: a second mailbox of whoever runs the trial. With one
// matter only, any conversation the firm has with that address is the one that is followed up.
// The task falls due on the day the stand-ins start and stays due, so the reminders go on from
// day to day as they would at a firm.
//
// Everything is kept in memory. After a restart the matter and the task are there again with the
// same ids, and a call task that was created is gone.
func Trial(clock core.Clock, loc *time.Location, contactEmail string) http.Handler {
	c := cliofake.New(clock)
	today := core.On(clock.Now(), loc)
	matter := c.AddMatter(core.Matter{ProviderID: "9101", DisplayNumber: TrialMatterNumber, Description: TrialMatterName,
		CustomFields: []core.CustomField{{Name: "LAW FIRM TELEPHONE", Value: "(555) 010-0141"}, {Name: "DEAD", Value: "No"}}})
	c.AddRelatedContact(matter, core.Contact{ProviderID: "9301", Name: "Dana Reyes", Role: "Seller Attorney", Email: contactEmail})
	c.AddTask(core.Task{ProviderID: "9201", MatterProviderID: matter, Name: TrialTask, Description: "Requested by email.",
		DueDate: &today, AssigneeID: "5", AssigneeName: "Jordan Lee"})

	mux := http.NewServeMux()
	mux.Handle("/api/v4/", c)
	mux.Handle("/v1/", aifake.New())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	return mux
}
