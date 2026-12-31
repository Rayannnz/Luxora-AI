package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"strings"
	"testing"

	"luxora/backend/internal/testkit"
)

// form is a request with files, as the web app's server sends it. site.call takes one as a body.
type form struct{ contentType, body string }

type attached struct {
	name    string
	content []byte
}

func newForm(t *testing.T, request any, files ...attached) form {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if request != nil {
		encoded, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.WriteField("request", string(encoded)); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		part, err := w.CreateFormFile("files", f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(f.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return form{w.FormDataContentType(), body.String()}
}

// PRD FR-17: a person attaches files to the one new conversation. They wait encrypted for its
// draft; the audit log names them and holds nothing of what is in them.
func TestFilesForANewConversation(t *testing.T) {
	s := newSite(t)
	s.fill(t)
	path := "/v1/conversations/" + s.matterID + "/new-thread"
	request := map[string]any{"conversations": []string{s.one(t, "select id::text from matter_threads where provider_thread_id = $1", s.threadID)},
		"to": []string{dana.Email}, "cc": []string{}, "subject": "One conversation", "text": "Dear Counsel,", "mailboxId": s.MailboxID}
	small := attached{"survey.pdf", []byte("PRIVATE-CONTENT")}
	before := s.fingerprint(t)
	refused := func(status int, part, email string, body any) {
		t.Helper()
		if answer := s.want(t, status, part, email, "POST", path, body); strings.Contains(answer, "PRIVATE") {
			t.Errorf("the answer quotes a file: %s", answer)
		}
		if s.fingerprint(t) != before || s.one(t, "select count(*)::text from new_thread_files") != "0" || s.Jobs(t, "conversation_new_thread", "available") != 0 {
			t.Errorf("a refused request saved something (%s)", part)
		}
	}

	var eleven []attached
	for i := range maxFiles + 1 {
		eleven = append(eleven, attached{fmt.Sprintf("PRIVATE-%d.txt", i), []byte("x")})
	}
	refused(422, `"files":"Attach at most 10 files. Remove some and try again."`, testkit.StaffEmail, newForm(t, request, eleven...))
	half := make([]byte, maxFileBytes/2)
	const tooLarge = `"files":"The files may be 20 MB in all. Remove some and try again."`
	refused(422, tooLarge, testkit.StaffEmail, newForm(t, request, attached{"a.bin", half}, attached{"b.bin", append(half[:len(half):len(half)], 0)}))
	// So large that the reading stops before the end.
	refused(422, tooLarge, testkit.StaffEmail, newForm(t, request, attached{"a.bin", make([]byte, maxBodyWithFiles)}))
	refused(422, tooLarge, testkit.StaffEmail, newForm(t, request, small, attached{"a.bin", make([]byte, maxBodyWithFiles)}))
	// The files are small, and what stands around them is more than a request may hold.
	padded := newForm(t, request, small)
	refused(422, tooLarge, testkit.StaffEmail, form{padded.contentType, strings.Replace(padded.body, "}\r\n--", "}"+strings.Repeat(" ", maxBodyWithFiles)+"\r\n--", 1)})
	// What is wrong with the rest is said in the same answer.
	refused(422, `"files":"Attach at most 10 files. Remove some and try again.","mailboxId"`, testkit.StaffEmail, newForm(t, map[string]any{}, eleven...))
	// Not the form that was agreed on.
	whole := newForm(t, request, small)
	refused(400, `"bad_request"`, testkit.StaffEmail, newForm(t, nil, small))
	refused(400, `"bad_request"`, testkit.StaffEmail, newForm(t, nil))
	refused(400, `"bad_request"`, testkit.StaffEmail, newForm(t, map[string]any{"PRIVATE": 1}, small))
	refused(400, `"bad_request"`, testkit.StaffEmail, form{whole.contentType, whole.body[:len(whole.body)-30]})
	refused(400, `"bad_request"`, testkit.StaffEmail, form{"multipart/form-data", whole.body})
	refused(400, `"bad_request"`, testkit.StaffEmail, form{whole.contentType, strings.Replace(whole.body, `name="files"`, `name="other"`, 1)})
	refused(400, `"bad_request"`, testkit.StaffEmail, form{whole.contentType, strings.Replace(whole.body, `name="files"`, `name="request"`, 1)})
	refused(400, `"bad_request"`, testkit.StaffEmail, form{whole.contentType, strings.Replace(whole.body, "Content-Disposition: form-data; name=\"files\"", "PRIVATE no header", 1)})
	// Another firm, and a person who is limited to another mailbox, learn nothing and leave nothing.
	refused(404, `"not_found"`, otherAdmin, whole)
	bank := s.one(t, "insert into integrations (firm_id, provider, name) values ($1, 'gmail', 'Bank') returning id::text", s.FirmID)
	s.exec(t, "update users set all_mailboxes = false where id = $1", s.StaffID)
	s.exec(t, "insert into user_mailboxes (firm_id, user_id, integration_id) values ($1, $2, $3)", s.FirmID, s.StaffID, bank)
	before = s.fingerprint(t)
	refused(404, `"not_found"`, testkit.StaffEmail, whole)
	s.exec(t, "update users set all_mailboxes = true where id = $1", s.StaffID)
	// No other endpoint takes a form.
	s.want(t, 400, `"bad_request"`, testkit.StaffEmail, "POST", "/v1/conversations/"+s.matterID+"/decision", newForm(t, map[string]any{"action": "reviewed"}))

	// Exactly 20 MB in ten files is taken, an empty file among them.
	files := []attached{small, {"empty.txt", nil}, {"Prüfung \u202e\"x\".pdf", []byte(strings.Repeat("k", 2048))}}
	for i := range maxFiles - 4 {
		files = append(files, attached{fmt.Sprint(i, ".txt"), []byte("x")})
	}
	left := maxFileBytes
	for _, f := range files {
		left -= len(f.content)
	}
	files = append(files, attached{"rest.bin", make([]byte, left)})
	s.want(t, 204, "", testkit.StaffEmail, "POST", path, newForm(t, request, files...))
	if got := s.one(t, "select concat_ws(' ', count(*), sum(size_bytes), bool_or(position(convert_to('PRIVATE', 'UTF8') in content_encrypted) > 0)) from new_thread_files"); got != "10 20971520 f" {
		t.Errorf("what is kept: %s", got)
	}
	line := s.one(t, "select summary from audit_events where event_type = 'conversation.new_requested'")
	if !strings.HasSuffix(line, fmt.Sprintf(`in the mailbox Closings mailbox, with 10 files: survey.pdf (15 bytes), empty.txt (0 bytes), Prüfung "x".pdf (2 KB), 0.txt (1 byte), 1.txt (1 byte), 2.txt (1 byte), 3.txt (1 byte), 4.txt (1 byte), 5.txt (1 byte), rest.bin (%s).`, fileSize(left))) {
		t.Errorf("the audit line: %s", line)
	}
	if n := s.one(t, "select count(*)::text from audit_events a where a::text like '%PRIVATE%'"); n != "0" || strings.Contains(s.log.String(), "PRIVATE") || strings.Contains(s.log.String(), "survey.pdf") {
		t.Error("the audit log or the log holds something of a file")
	}

	// A person decides otherwise before the draft exists: the files go with the request.
	s.want(t, 204, "", testkit.StaffEmail, "POST", "/v1/conversations/"+s.matterID+"/decision", map[string]any{"action": "reviewed"})
	if n := s.one(t, "select count(*)::text from new_thread_files"); n != "0" {
		t.Errorf("%s files are left", n)
	}
}
