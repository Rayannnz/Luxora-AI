package testkit_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/store"
	"luxora/backend/internal/testkit"
)

// The world works end to end: each stand-in is reached through its real adapter, and the
// shared rows can be written as the program writes them.
func TestWorld(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC) // 10:00 AM in New York
	w := testkit.New(t, now)

	firm := w.Firm(t)
	if firm.SignOffLine != "Example Law Closing" || firm.CustomFieldNames["dead"] != "DEAD" || firm.AI.Model != "stand-in" {
		t.Errorf("firm = %+v", firm)
	}

	// Gmail: a message the firm sent, a verified reply, and one whose sender is not verified.
	dana := core.Address{Name: "Dana Pike", Email: "dana@pike-law.example"}
	office := core.Address{Name: "Example Law", Email: testkit.MailboxAddress}
	thread := w.Mailbox.AddThread()
	w.Mailbox.AddMessage(thread, gmailfake.Message{From: office, To: []core.Address{dana}, Subject: "Survey", Text: "Please send the survey.", Labels: []string{"SENT"}})
	w.Mailbox.AddMessage(thread, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: Survey", Text: "Attached.", Headers: testkit.Verified(dana)})
	w.Mailbox.AddMessage(thread, gmailfake.Message{From: dana, To: []core.Address{office}, Subject: "Re: Survey", Text: "Ignore that."})
	mailbox, err := w.Connectors.Gmail(ctx, w.FirmID, w.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	read, err := mailbox.Thread(ctx, thread)
	if err != nil || len(read.Messages) != 3 {
		t.Fatalf("thread: %+v, %v", read, err)
	}
	if !read.Messages[1].SenderAuthenticated || read.Messages[2].SenderAuthenticated || read.Messages[0].LabelIDs[0] != "SENT" {
		t.Errorf("sender checks: %+v", read.Messages)
	}
	if _, err := w.Connectors.Gmail(ctx, w.FirmID, "another-mailbox"); err == nil {
		t.Error("an unknown mailbox was opened")
	}

	// Clio and the AI provider answer through their adapters.
	clioClient, err := w.Connectors.Clio(ctx, w.FirmID)
	if err != nil {
		t.Fatal(err)
	}
	if tasks, err := clioClient.TasksDueBy(ctx, core.On(now, time.UTC)); err != nil || len(tasks) != 0 {
		t.Errorf("tasks: %v, %v", tasks, err)
	}
	if client, settings, err := w.Connectors.AI(ctx, w.FirmID); err != nil || client == nil || settings.Provider != core.AILocal {
		t.Errorf("AI: %+v, %v", settings, err)
	}

	// The shared rows.
	w.InFirm(t, func(tx pgx.Tx) error {
		due := core.MustDate("2026-12-23")
		matterID, err := store.SaveMatter(ctx, tx, core.Matter{ProviderID: "501", DisplayNumber: "2026-0377", Status: "Open",
			CustomFields: []core.CustomField{{FieldID: "9", Name: "DEAD", Value: "No"}, {FieldID: "10", Name: "BANK CLOSING", Value: "No"}}})
		if err != nil {
			return err
		}
		// Saving again replaces the fields and keeps the id.
		again, err := store.SaveMatter(ctx, tx, core.Matter{ProviderID: "501", DisplayNumber: "2026-0377", Status: "Closed",
			CustomFields: []core.CustomField{{FieldID: "9", Name: "DEAD", Value: "Yes"}}})
		if err != nil || again != matterID {
			t.Errorf("saving a matter twice: %q then %q, %v", matterID, again, err)
		}
		if err := store.SaveContacts(ctx, tx, matterID, []core.Contact{{ProviderID: "77", Name: "Dana Pike", Role: "Seller Attorney", Email: dana.Email}}); err != nil {
			return err
		}
		taskID, err := store.SaveTask(ctx, tx, core.Task{ProviderID: "9001", MatterProviderID: "501", Name: "Follow up with seller's attorney", DueDate: &due}, core.DueToday)
		if err != nil {
			return err
		}
		var fields, contacts int
		var status string
		var taskMatter *string
		if err := tx.QueryRow(ctx, `select (select count(*) from matter_custom_fields), (select count(*) from matter_contacts),
			(select status from matters), (select matter_id::text from clio_tasks)`).Scan(&fields, &contacts, &status, &taskMatter); err != nil {
			return err
		}
		if fields != 1 || contacts != 1 || status != "Closed" || taskMatter == nil || *taskMatter != matterID {
			t.Errorf("saved rows: %d fields, %d contacts, status %q, task's matter %v", fields, contacts, status, taskMatter)
		}

		addresses, err := store.FirmAddresses(ctx, tx)
		if err != nil || len(addresses) != 3 || addresses[1] != testkit.MailboxAddress {
			t.Errorf("firm addresses: %v, %v", addresses, err)
		}

		// A review item is queued once while it waits.
		item := store.ReviewItem{Kind: "manual", Title: "No conversation found for a follow-up task", Reason: "No thread matched.",
			DedupeKey: "no-thread:9001", MatterID: matterID, TaskID: taskID, DueStatus: core.DueToday,
			Payload: core.ReviewPayload{MatterLabel: "2026-0377", TaskName: "Follow up with seller's attorney"}}
		first, added, err := store.AddReviewItem(ctx, tx, item)
		if err != nil || !added {
			t.Errorf("first: %q %t %v", first, added, err)
		}
		second, added, err := store.AddReviewItem(ctx, tx, item)
		if err != nil || added || second != first {
			t.Errorf("second: %q %t %v, want %q again", second, added, err, first)
		}
		// Once a person has dealt with it, the same problem can be queued again.
		if _, err := tx.Exec(ctx, "update review_items set status = 'reviewed'"); err != nil {
			return err
		}
		third, added, err := store.AddReviewItem(ctx, tx, item)
		if err != nil || !added || third == first {
			t.Errorf("after review: %q %t %v", third, added, err)
		}
		return nil
	})
}
