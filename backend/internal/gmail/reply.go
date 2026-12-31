package gmail

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"path"
	"slices"
	"strings"
	"unicode"

	gmailapi "google.golang.org/api/gmail/v1"

	"luxora/backend/internal/core"
)

// buildReply writes the message of a reply draft. Gmail keeps it in the conversation only when
// the thread id, the reply headers and the subject all match the message it answers. From,
// Date and Message-ID are left to Gmail.
//
// The errors say which field is wrong and never quote it, because it is private or untrusted.
func buildReply(replyTo core.Message, to, cc []core.Address, body string) (*gmailapi.Message, error) {
	parentID := replyTo.MessageIDHeader
	switch {
	case replyTo.ThreadID == "":
		return nil, errors.New("the message to reply to has no thread")
	case replyTo.IsDraft:
		return nil, errors.New("the message to reply to is itself a draft")
	case parentID == "" || messageIDs.FindString(parentID) != parentID:
		return nil, errors.New("the message to reply to has no valid Message-ID header")
	case strings.ContainsAny(replyTo.Subject, "\r\n\x00"):
		return nil, errors.New("the subject contains a line break")
	case len(to) == 0:
		return nil, errors.New("a reply needs at least one recipient")
	}

	subject := strings.TrimSpace(replyTo.Subject)
	if len(subject) < 3 || !strings.EqualFold(subject[:3], "re:") {
		subject = "Re: " + subject
	}
	references := make([]string, 0, len(replyTo.References)+1)
	for _, r := range replyTo.References {
		// A malformed old reference is dropped; the parent's own id is what matters.
		if r != "" && messageIDs.FindString(r) == r && r != parentID {
			references = append(references, r)
		}
	}
	references = append(references, parentID)

	message, err := writeMessage(to, cc, subject, [][2]string{{"In-Reply-To", parentID}, {"References", strings.Join(references, "\r\n ")}}, body, nil)
	if err != nil {
		return nil, err
	}
	return &gmailapi.Message{ThreadId: replyTo.ThreadID, Raw: base64.URLEncoding.EncodeToString(message)}, nil
}

// buildNew writes the message of a draft that begins a new conversation: it has no thread and
// no reply headers, so Gmail starts a conversation of its own for it.
func buildNew(to, cc []core.Address, subject, body string, files []File) ([]byte, error) {
	subject = strings.TrimSpace(subject)
	switch {
	case subject == "":
		return nil, errors.New("a new conversation needs a subject")
	case strings.ContainsAny(subject, "\r\n\x00"):
		return nil, errors.New("the subject contains a line break")
	case len(to) == 0:
		return nil, errors.New("a new conversation needs at least one recipient")
	}
	return writeMessage(to, cc, subject, nil, body, files)
}

// writeMessage writes a plain-text email, with its files when it has any, as Gmail takes it.
// From, Date and Message-ID are left to Gmail. headers come after the subject, each as a name
// and a value.
func writeMessage(to, cc []core.Address, subject string, headers [][2]string, body string, files []File) ([]byte, error) {
	toLine, err := writeAddresses(to)
	if err != nil {
		return nil, err
	}
	ccLine, err := writeAddresses(cc)
	if err != nil {
		return nil, err
	}

	var raw bytes.Buffer
	write := func(name, value string) { raw.WriteString(name + ": " + value + "\r\n") }
	write("To", toLine)
	if ccLine != "" {
		write("Cc", ccLine)
	}
	write("Subject", encodeWords(subject))
	for _, h := range headers {
		write(h[0], h[1])
	}
	write("MIME-Version", "1.0")
	const textType, textEncoding = `text/plain; charset="UTF-8"`, "quoted-printable"
	if len(files) == 0 {
		write("Content-Type", textType)
		write("Content-Transfer-Encoding", textEncoding)
		raw.WriteString("\r\n")
		if err := writeText(&raw, body); err != nil {
			return nil, err
		}
		return raw.Bytes(), nil
	}

	parts := multipart.NewWriter(&raw)
	write("Content-Type", `multipart/mixed; boundary="`+parts.Boundary()+`"`)
	raw.WriteString("\r\n")
	part, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {textType}, "Content-Transfer-Encoding": {textEncoding}})
	if err != nil {
		return nil, err
	}
	if err := writeText(part, body); err != nil {
		return nil, err
	}
	for _, file := range files {
		// FormatMediaType quotes the name, and encodes one that is not plain ASCII (RFC 2231).
		name := map[string]string{"filename": FileName(file.Name)}
		part, err := parts.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {FileType(file.ContentType)},
			"Content-Disposition":       {mime.FormatMediaType("attachment", name)},
			"Content-Transfer-Encoding": {"base64"},
		})
		if err != nil {
			return nil, err
		}
		// 57 bytes make a line of 76 characters, the most an email may have in base64.
		for line := range slices.Chunk(file.Content, 57) {
			if _, err := io.WriteString(part, base64.StdEncoding.EncodeToString(line)+"\r\n"); err != nil {
				return nil, err
			}
		}
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	return raw.Bytes(), nil
}

// writeText writes the body in quoted-printable, which keeps lines short and turns every line
// ending into CRLF.
func writeText(to io.Writer, body string) error {
	encoder := quotedprintable.NewWriter(to)
	if _, err := encoder.Write([]byte(strings.ToValidUTF8(body, "\uFFFD"))); err != nil {
		return err
	}
	return encoder.Close()
}

// maxFileName keeps the header line of a name, which can take three characters a byte, under the
// 998 that an email allows.
const maxFileName = 200

// FileName makes the name of a file safe to write into an email and to show: one line without
// control characters or characters that turn the reading direction around, no path, and at most
// 200 bytes with its ending kept.
func FileName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\':
			return '_'
		case unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, "\uFFFD")))
	if name == "" {
		return "file"
	}
	if len(name) > maxFileName {
		ending := path.Ext(name)
		if len(ending) > 20 {
			ending = ""
		}
		name = strings.ToValidUTF8(name[:maxFileName-len(ending)], "") + ending
	}
	return name
}

// FileType is the type a browser gave a file, when it is one that may stand in an email. A file
// that calls itself an email or a multipart would be read as a part of this one.
func FileType(given string) string {
	kind, _, err := mime.ParseMediaType(given)
	if err != nil || !strings.Contains(kind, "/") || strings.HasPrefix(kind, "multipart/") || strings.HasPrefix(kind, "message/") {
		return "application/octet-stream"
	}
	return kind
}

func writeAddresses(list []core.Address) (string, error) {
	var out []string
	for _, a := range list {
		if strings.ContainsAny(a.Name+a.Email, "\r\n\x00") {
			return "", errors.New("a recipient contains a line break")
		}
		parsed, err := mail.ParseAddress(a.Email)
		if err != nil || parsed.Address != a.Email || strings.ContainsFunc(a.Email, func(r rune) bool { return r > 126 }) {
			return "", errors.New("a recipient's email address is not valid")
		}
		out = append(out, foldWords((&mail.Address{Name: a.Name, Address: a.Email}).String()))
	}
	return strings.Join(out, ",\r\n "), nil
}

func encodeWords(s string) string { return foldWords(mime.QEncoding.Encode("utf-8", s)) }

// foldWords puts each encoded word of a long header on its own line.
func foldWords(s string) string { return strings.ReplaceAll(s, "?= =?", "?=\r\n =?") }
