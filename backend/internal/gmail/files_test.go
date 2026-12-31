package gmail_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"luxora/backend/internal/core"
	"luxora/backend/internal/gmail"
	"luxora/backend/internal/gmail/gmailfake"
)

// PRD FR-17: files on the draft of a new conversation. Their names come from a person's computer
// and must not be able to write a header of the email.
func TestADraftWithFiles(t *testing.T) {
	client, mailbox := connect(t)
	ctx, to := t.Context(), []core.Address{dana}
	content := bytes.Repeat([]byte("a line\nwithout a carriage return\x00\xff"), 1000)
	long := strings.Repeat("ü", 300) + ".pdf"
	for name, c := range map[string]struct{ file, kind, wantFile, wantKind string }{
		"spaces and quotes": {`the "final" survey \ map.pdf`, "application/pdf", `the "final" survey _ map.pdf`, "application/pdf"},
		"other letters":     {"Prüfung 測量.pdf", "application/pdf; name=x", "Prüfung 測量.pdf", "application/pdf"},
		"a header":          {"a.txt\r\nBcc: x@evil.example\r\n\r\nbody", "text/plain\r\nBcc: x@evil.example", "a.txtBcc: x@evil.examplebody", "application/octet-stream"},
		"a path":            {"../../etc/passwd", "", ".._.._etc_passwd", "application/octet-stream"},
		"no name":           {" \r\n", "nonsense", "file", "application/octet-stream"},
		"turned around":     {"invoice\u202efdp.exe", "text/html", "invoicefdp.exe", "text/html"},
		"a long name":       {long, "application/pdf", strings.Repeat("ü", 98) + ".pdf", "application/pdf"},
		"a long ending":     {"scan." + strings.Repeat("x", 300), "application/pdf", "scan." + strings.Repeat("x", 195), "application/pdf"},
		"an email":          {"old.eml", "message/rfc822", "old.eml", "application/octet-stream"},
		"a form":            {"x", "multipart/mixed; boundary=x", "x", "application/octet-stream"},
	} {
		t.Run(name, func(t *testing.T) {
			draft, err := client.CreateDraft(ctx, to, nil, "Closing", "Dear all,\nénd.",
				gmail.File{Name: c.file, ContentType: c.kind, Content: content}, gmail.File{Name: "empty.txt", ContentType: "text/plain"})
			if err != nil {
				t.Fatal(err)
			}
			all := mailbox.Drafts()
			got := all[len(all)-1]
			equal(t, "id", got.ID, draft.ID)
			equal(t, "body", got.Body, "Dear all,\nénd.")
			equal(t, "recipients", append(got.To, got.Cc...), to)
			equal(t, "number of files", len(got.Files), 2)
			equal(t, "first file", got.Files[0], gmailfake.File{Name: c.wantFile, Type: c.wantKind, Content: content})
			equal(t, "empty file", got.Files[1], gmailfake.File{Name: "empty.txt", Type: "text/plain", Content: []byte{}})
			// Read back as any other draft: the files are named and the text is the text.
			read, err := client.Draft(ctx, draft.ID)
			if err != nil || len(read.Attachments) != 2 || read.Attachments[0].Filename != c.wantFile || read.Attachments[0].Size != int64(len(content)) {
				t.Errorf("read back: %+v, %v", read.Attachments, err)
			}
		})
	}
	equal(t, "sent", len(mailbox.Sent()), 0)

	// The most a person can attach fits into what Google takes for one draft, 35 MiB.
	most := gmail.File{Name: "scan.tif", ContentType: "image/tiff", Content: make([]byte, 20<<20)}
	if _, err := client.CreateDraft(ctx, to, nil, "Closing", strings.Repeat("ü", 4000), most); err != nil {
		t.Errorf("20 MB: %v", err)
	}
	// More does not, and that is not "try again".
	most.Content = make([]byte, 30<<20)
	if _, err := client.CreateDraft(ctx, to, nil, "Closing", "x", most); !errors.Is(err, gmail.ErrRefused) || strings.Contains(err.Error(), "scan.tif") {
		t.Errorf("30 MB: %v", err)
	}
	mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.create", Status: 400, Message: "private words"})
	if _, err := client.CreateDraft(ctx, to, nil, "Closing", "x", gmail.File{Name: "setup.exe"}); !errors.Is(err, gmail.ErrRefused) || strings.Contains(err.Error(), "private") {
		t.Errorf("a type Gmail blocks: %v", err)
	}
	mailbox.FailNext(1, gmailfake.Failure{Method: "drafts.create", Status: 503})
	if _, err := client.CreateDraft(ctx, to, nil, "Closing", "x", gmail.File{Name: "a"}); err == nil || errors.Is(err, gmail.ErrRefused) {
		t.Errorf("Gmail is down: %v", err)
	}
}
