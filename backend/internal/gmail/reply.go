package gmail

import (
	"bytes"
	"encoding/base64"
	"errors"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"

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

	raw, err := rawMessage(to, cc, subject, [][2]string{{"In-Reply-To", parentID}, {"References", strings.Join(references, "\r\n ")}}, body)
	if err != nil {
		return nil, err
	}
	return &gmailapi.Message{ThreadId: replyTo.ThreadID, Raw: raw}, nil
}

// buildNew writes the message of a draft that begins a new conversation: it has no thread and
// no reply headers, so Gmail starts a conversation of its own for it.
func buildNew(to, cc []core.Address, subject, body string) (*gmailapi.Message, error) {
	subject = strings.TrimSpace(subject)
	switch {
	case subject == "":
		return nil, errors.New("a new conversation needs a subject")
	case strings.ContainsAny(subject, "\r\n\x00"):
		return nil, errors.New("the subject contains a line break")
	case len(to) == 0:
		return nil, errors.New("a new conversation needs at least one recipient")
	}
	raw, err := rawMessage(to, cc, subject, nil, body)
	if err != nil {
		return nil, err
	}
	return &gmailapi.Message{Raw: raw}, nil
}

// rawMessage writes a plain-text email as Gmail takes it. From, Date and Message-ID are left
// to Gmail. headers come after the subject, each as a name and a value.
func rawMessage(to, cc []core.Address, subject string, headers [][2]string, body string) (string, error) {
	toLine, err := writeAddresses(to)
	if err != nil {
		return "", err
	}
	ccLine, err := writeAddresses(cc)
	if err != nil {
		return "", err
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
	write("Content-Type", `text/plain; charset="UTF-8"`)
	write("Content-Transfer-Encoding", "quoted-printable")
	raw.WriteString("\r\n")
	// Quoted-printable keeps lines short and turns every line ending into CRLF.
	encoder := quotedprintable.NewWriter(&raw)
	if _, err := encoder.Write([]byte(strings.ToValidUTF8(body, "\uFFFD"))); err != nil {
		return "", err
	}
	if err := encoder.Close(); err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(raw.Bytes()), nil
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
