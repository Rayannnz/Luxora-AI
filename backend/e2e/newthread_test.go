package e2e

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/conversations"
	"luxora/backend/internal/core"
	"luxora/backend/internal/db"
	"luxora/backend/internal/gmail/gmailfake"
	"luxora/backend/internal/queue"
)

// withFile is a request of the web app that carries one file.
func withFile(t *testing.T, request any, name, content string) form {
	t.Helper()
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("request", string(encoded)); err != nil {
		t.Fatal(err)
	}
	part, err := w.CreateFormFile("files", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return form{w.FormDataContentType(), body.String()}
}

// sweep is the turn of the job that follows the conversations every two minutes.
func (o *office) sweep() {
	o.t.Helper()
	if err := db.WithFirm(o.jobs, o.world.DB.App, o.id, func(tx pgx.Tx) error {
		_, err := queue.Insert(o.jobs, tx, conversations.SweepArgs{}, nil)
		return err
	}); err != nil {
		o.t.Fatal(err)
	}
	o.settle()
}

// PRD FR-17: the firm wrote to one attorney about one matter in two conversations. A person asks for
// one new conversation with a file, in the evening. Its draft is made the next morning, with the
// file, and the system never sends it, also where it sends everything else. The person does.
func TestANewConversationWithAFile(t *testing.T) {
	s, o := newSystem(t)
	bravo := s.secondOffice()
	o.sending(true, true)
	f := o.followUp(wednesday, "2026-0101", dana, "signed contract", 2)
	second := o.mailbox.AddThread(gmailfake.Message{From: o.address, To: []core.Address{address(dana)}, Subject: "2026-0101 closing date",
		Text: "Is January 8 possible?", Labels: []string{"SENT"}, SentAt: moment(t, "2026-12-14 10:00")})
	o.note(second, o.address, address(dana))
	s.begin(wednesday + " 15:00")
	o.holds("the everyday reminder", 1, 0)
	o.sweep()

	type matter struct {
		MatterID, Status string
		Conversations    []struct{ ID string }
		NewThread        struct{ State, Problem string }
	}
	var list []matter
	s.read(o.staff, "/v1/conversations", &list)
	if len(list) != 1 {
		t.Fatalf("matters with two conversations: %+v", list)
	}
	path := "/v1/conversations/" + list[0].MatterID
	read := func() (m matter) { t.Helper(); s.read(o.staff, path, &m); return m }
	page := read()
	if len(page.Conversations) != 2 {
		t.Fatalf("the matter's page: %+v", page)
	}
	request := map[string]any{"conversations": []string{page.Conversations[0].ID, page.Conversations[1].ID}, "to": []string{dana.Email}, "cc": []string{},
		"subject": "2026-0101: everything in one place", "text": "Dear Counsel,\n\nThe survey is attached.", "mailboxId": o.mailboxID}
	const content = "%PDF-1.4 SURVEY-CONTENT"
	upload := withFile(t, request, "survey.pdf", content)

	// Another firm finds no such matter. A person outside the conversations cannot be written to.
	s.want(404, "not_found", bravo.staff, "POST", path+"/new-thread", upload)
	request["to"] = []string{"kim@elsewhere.example"}
	s.want(422, "invalid", o.staff, "POST", path+"/new-thread", withFile(t, request, "survey.pdf", content))

	s.at(wednesday + " 20:00")
	s.want(204, "", o.staff, "POST", path+"/new-thread", upload)
	s.want(409, "already_requested", o.staff, "POST", path+"/new-thread", upload)
	for _, night := range []string{wednesday + " 20:01", "2026-12-24 08:59"} {
		s.at(night)
		s.insertTick()
		s.rest()
		o.holds(night, 1, 0)
	}
	if n := s.number("select count(*) from new_thread_files"); n != 1 {
		t.Errorf("%d files wait for the draft", n)
	}
	if n := s.number("select count(*) from new_thread_files where new_thread_files::text like '%SURVEY%' or new_thread_files::text like $1", "%"+"5355525645592d"+"%"); n != 0 {
		t.Error("the file waits in the clear")
	}

	s.at("2026-12-24 09:00")
	s.pass(0)
	ours := func() (found []gmailfake.Draft) {
		for _, d := range o.mailbox.Drafts() {
			if d.Subject == "2026-0101: everything in one place" {
				found = append(found, d)
			}
		}
		return found
	}
	drafts := ours()
	if len(drafts) != 1 {
		s.logJobErrors()
		t.Fatalf("%d drafts of the new conversation at nine, want one: %+v", len(drafts), read())
	}
	d := drafts[0]
	if d.ThreadID == f.thread || d.ThreadID == second || d.InReplyTo != "" || len(d.To) != 1 || d.To[0].Email != dana.Email || len(d.Cc) != 0 {
		t.Errorf("the draft: %+v; want a conversation of its own, to Dana alone", d)
	}
	if len(d.Files) != 1 || d.Files[0].Name != "survey.pdf" || string(d.Files[0].Content) != content {
		t.Errorf("the files of the draft: %+v", d.Files)
	}
	if body := strings.ReplaceAll(d.Body, "\r\n", "\n"); !strings.HasPrefix(body, "Dear Counsel,\n\nThe survey is attached.") || !strings.Contains(body, "Regards,\n"+o.signOff) {
		t.Errorf("the text of the draft:\n%s", body)
	}
	if n := s.number("select count(*) from new_thread_files"); n != 0 {
		t.Errorf("%d files are kept although the draft has them", n)
	}

	// Hours of looks and sweeps later it is still a draft, and still one.
	for range 3 {
		s.pass(time.Hour)
		o.sweep()
	}
	if len(ours()) != 1 || slices.ContainsFunc(o.mailbox.Sent(), func(m gmailfake.Draft) bool { return m.Subject == d.Subject }) {
		t.Fatal("the system sent the new conversation, or wrote it twice")
	}
	if m := read(); m.Status != "consolidation_requested" || m.NewThread.Problem != "" {
		t.Errorf("while the draft waits: %+v", m)
	}
	// A person sends it, and the matter's page says so.
	o.note(d.ThreadID, o.address, address(dana))
	o.mailbox.PersonSends(d.ID)
	s.pass(time.Minute)
	o.sweep()
	if m := read(); m.Status != "consolidation_completed" {
		t.Errorf("after the person sent it: %+v", m)
	}
	if jobs := o.failedJobs(); len(jobs) != 0 {
		t.Errorf("failed jobs: %+v", jobs)
	}
}
