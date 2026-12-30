package gmail

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"math"
	"mime"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
	gmailapi "google.golang.org/api/gmail/v1"

	"luxora/backend/internal/core"
)

var (
	messageIDs   = regexp.MustCompile(`<[^<>\s]+>`)
	angleAddress = regexp.MustCompile(`^([^<>]*)<([^<>\s]+@[^<>\s]+)>$`)
	words        = &mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
)

// delegate reads the address from the header Gmail writes when a delegate sends from another
// person's mailbox: "delegate@example.com Trusted Delivery".
//
// ponytail: the header is not in Google's documentation. It is read as people report it, and
// the Sender header is the second source (rules.Attribution). TASKS.md, section 3, has the
// trial with a real delegated email that confirms or corrects this.
func delegate(value string) string {
	for _, word := range strings.Fields(value) {
		if !strings.Contains(word, "@") {
			continue
		}
		if found := readAddresses(word); len(found) > 0 {
			return found[0].Email
		}
	}
	return ""
}

// readMessage turns Gmail's parsed message into ours, with the body as plain text.
func readMessage(m *gmailapi.Message) (core.Message, error) {
	out := core.Message{
		ID:       m.Id,
		ThreadID: m.ThreadId,
		SentAt:   time.UnixMilli(m.InternalDate).UTC(),
		LabelIDs: m.LabelIds,
		IsDraft:  slices.Contains(m.LabelIds, "DRAFT"),
	}
	if m.Payload == nil {
		return out, nil
	}
	if from := readAddresses(header(m.Payload, "From")); len(from) > 0 {
		out.From = from[0]
	}
	out.SenderAuthenticated = senderAuthenticated(m.Payload, out.From)
	out.Automatic = automatic(m.Payload, out.From)
	out.To = readAddresses(header(m.Payload, "To"))
	out.Cc = readAddresses(header(m.Payload, "Cc"))
	out.Bcc = readAddresses(header(m.Payload, "Bcc"))
	out.Subject = decodeWords(header(m.Payload, "Subject"))
	out.MessageIDHeader = strings.TrimSpace(header(m.Payload, "Message-ID"))
	if sender := readAddresses(header(m.Payload, "Sender")); len(sender) > 0 && strings.Contains(sender[0].Email, "@") {
		out.Sender = sender[0].Email
	}
	out.Delegate = delegate(header(m.Payload, "X-Google-Sender-Delegation"))
	out.References = messageIDs.FindAllString(header(m.Payload, "References"), -1)

	body, err := readPart(m.Payload, &out.Attachments)
	if err != nil {
		return core.Message{}, err
	}
	out.Body = strings.TrimSpace(strings.ReplaceAll(body.text, "\r\n", "\n"))
	// Content that was not read makes the whole message uncertain, wherever it sits, unless
	// it is a named attachment or a picture that belongs to the HTML. A message that is one
	// such part and nothing else is the same case.
	onePart := !strings.HasPrefix(strings.ToLower(m.Payload.MimeType), "multipart/")
	out.BodyUncertain = body.uncertain || body.unreadInside || onePart && body.unreadKind && !body.named
	return out, nil
}

// automaticSenders are the names before the @ that programs send from.
var automaticSenders = []string{"mailer-daemon", "postmaster", "noreply", "no-reply", "no_reply",
	"donotreply", "do-not-reply", "do_not_reply", "bounce", "bounces"}

// automatic reports whether a program sent the message without a person: an out-of-office
// answer, a mailing list, a bounce, a no-reply address. It reads the headers such programs set
// (RFC 3834 and the common ones beside it).
//
// It errs towards yes. All that follows from a yes is that the system does not send an answer
// by itself; a person still sees the draft. A sender can leave these headers out, so this is
// not the only guard against two programs answering each other: internal/replies also sends at
// most one answer by itself in a conversation in a day.
func automatic(p *gmailapi.MessagePart, from core.Address) bool {
	if v := strings.ToLower(strings.TrimSpace(header(p, "Auto-Submitted"))); v != "" && v != "no" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(header(p, "Precedence"))) {
	case "bulk", "junk", "list", "auto_reply":
		return true
	}
	for _, name := range []string{"List-Id", "List-Unsubscribe", "X-Auto-Response-Suppress", "X-Autoreply", "X-Autorespond", "X-Autoresponder"} {
		if strings.TrimSpace(header(p, name)) != "" {
			return true
		}
	}
	if strings.TrimSpace(header(p, "Return-Path")) == "<>" { // a bounce
		return true
	}
	local, _, _ := strings.Cut(strings.ToLower(from.Email), "@")
	local, _, _ = strings.Cut(local, "+")
	return slices.Contains(automaticSenders, local)
}

func header(p *gmailapi.MessagePart, name string) string {
	for _, h := range p.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

func decodeWords(s string) string {
	if decoded, err := words.DecodeHeader(s); err == nil {
		return decoded
	}
	return s
}

// readAddresses parses an address header. A header that cannot be parsed comes back whole as
// one address, never silently dropped: a reply to it is then refused, instead of going to
// fewer people than the original did.
func readAddresses(value string) []core.Address {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	parser := mail.AddressParser{WordDecoder: words}
	list, err := parser.ParseList(value)
	if err != nil {
		// A name with an unquoted comma, which Gmail can produce by decoding the header. A
		// "name" that itself holds an address or a group is refused: that is how a header is
		// written to look as if it came from someone else.
		if m := angleAddress.FindStringSubmatch(value); m != nil && !strings.ContainsAny(m[1], "@:;") {
			return []core.Address{{Name: strings.Trim(decodeWords(m[1]), `" `), Email: m[2]}}
		}
		return []core.Address{{Email: value}}
	}
	var out []core.Address
	for _, a := range list {
		out = append(out, core.Address{Name: a.Name, Email: a.Address})
	}
	return out
}

// body is the text of a part of a message.
type body struct {
	text string
	// isText is false for an attachment, which adds nothing to the body.
	isText bool
	// isHTML is true when the text came from an HTML version, the one a mail program shows.
	isHTML bool
	// uncertain is true when the text may not be what a person saw.
	uncertain bool
	// unreadKind is true for a part that gave no text to read: a file, or a kind of content
	// this code does not know. Among the versions of one message, such a part may be the one
	// a mail program shows. named and image say what kind of part it was.
	unreadKind bool
	named      bool
	image      bool
	// unreadInside is true for a container that holds such a part which is neither a named
	// file nor a picture beside HTML.
	unreadInside bool
}

// readPart returns the text of a part and everything inside it, and collects attachments.
func readPart(p *gmailapi.MessagePart, attachments *[]core.Attachment) (body, error) {
	mimeType := strings.ToLower(p.MimeType)
	if strings.HasPrefix(mimeType, "multipart/") {
		return readMultipart(p, mimeType == "multipart/alternative", attachments)
	}
	isHTML := mimeType == "text/html"
	isText := mimeType == "text/plain" || isHTML
	// Gmail keeps a very large text body apart, like an attachment, and we never download one.
	storedApart := p.Body != nil && p.Body.Data == "" && p.Body.AttachmentId != ""
	if p.Filename != "" || !isText || storedApart {
		a := core.Attachment{Filename: decodeWords(p.Filename), MimeType: p.MimeType}
		if p.Body != nil {
			a.Size = p.Body.Size
		}
		*attachments = append(*attachments, a)
		// A body we did not read is still a body: the person saw it and the AI did not.
		unread := isText && p.Filename == ""
		// An invitation is shown beside the message, not in place of it.
		invitation := mimeType == "text/calendar" || mimeType == "application/ics"
		return body{isText: unread, isHTML: unread && isHTML, uncertain: unread, unreadKind: !unread && !invitation,
			named: p.Filename != "", image: strings.HasPrefix(mimeType, "image/")}, nil
	}
	text, err := decodeBody(p)
	if err != nil {
		return body{}, err
	}
	if isHTML {
		text, hidden := htmlToText(text)
		return body{text: text, isText: true, isHTML: true, uncertain: hidden}, nil
	}
	return body{text: text, isText: true}, nil
}

func readMultipart(p *gmailapi.MessagePart, alternative bool, attachments *[]core.Attachment) (body, error) {
	var children []body
	hasHTML := false
	for _, child := range p.Parts {
		b, err := readPart(child, attachments)
		if err != nil {
			return body{}, err
		}
		children = append(children, b)
		hasHTML = hasHTML || b.isHTML
	}
	var texts []body
	unreadVersion, unreadInside := false, false
	for _, b := range children {
		if b.isText {
			texts = append(texts, b)
		}
		unreadVersion = unreadVersion || b.unreadKind || b.unreadInside
		// Inside a container, a named file is an attachment, and a picture beside HTML belongs
		// to that HTML. Anything else that was not read may be content a mail program shows.
		unreadInside = unreadInside || b.unreadInside || b.unreadKind && !b.named && !(b.image && hasHTML)
	}
	out := body{isText: len(texts) > 0}
	if !alternative {
		var joined []string
		for _, b := range texts {
			out.isHTML, out.uncertain = out.isHTML || b.isHTML, out.uncertain || b.uncertain
			if !blank(b.text) {
				joined = append(joined, b.text)
			}
		}
		out.text = strings.Join(joined, "\n")
		out.unreadInside = unreadInside
		out.unreadKind = unreadVersion && blank(out.text)
		return out, nil
	}

	// The versions of one message. The sender decides what each says, and a mail program
	// shows the last one it can: for Gmail, the HTML one. The AI must read that version, even
	// when it is empty, or a message could say one thing to people and another to the model.
	var plain, rich []body
	for _, b := range texts {
		if b.isHTML {
			rich = append(rich, b)
		} else {
			// A blank version is kept: when it is the last one, it is the one a person saw.
			plain = append(plain, b)
		}
	}
	versions := rich
	if len(versions) == 0 {
		versions = plain
	}
	if len(versions) == 0 {
		// Only a version of a kind this code does not read, such as an interactive one.
		return body{isText: unreadVersion, uncertain: unreadVersion}, nil
	}
	chosen := versions[len(versions)-1]
	// Two versions of the same kind, or one that holds something this code does not read:
	// which one a person saw is not known.
	return body{text: chosen.text, isText: true, isHTML: chosen.isHTML,
		uncertain: chosen.uncertain || len(versions) > 1 || unreadVersion}, nil
}

// blank reports whether text shows nothing: only spaces and characters that have no shape.
func blank(text string) bool {
	for _, r := range text {
		if unicode.IsSpace(r) || !unicode.IsGraphic(r) || strings.ContainsRune("\u3164\u115f\u1160\uffa0\u2800", r) {
			continue
		}
		return false
	}
	return true
}

func decodeBody(p *gmailapi.MessagePart) (string, error) {
	if p.Body == nil {
		return "", nil
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(p.Body.Data, "="))
	if err != nil {
		return "", errors.New("the body could not be decoded")
	}
	if utf8.Valid(data) {
		return string(data), nil
	}
	_, params, _ := mime.ParseMediaType(header(p, "Content-Type"))
	if r, err := charset.NewReaderLabel(params["charset"], bytes.NewReader(data)); err == nil {
		if converted, err := io.ReadAll(r); err == nil {
			data = converted
		}
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), nil
}

// maxHTMLBytes is the largest HTML body that is parsed. A larger one is not read at all.
const maxHTMLBytes = 2 << 20

// notText are the elements whose content a reader does not see as text of the message.
var notText = map[string]bool{"script": true, "style": true, "title": true, "textarea": true, "template": true,
	"iframe": true, "dialog": true, "progress": true, "meter": true, "rp": true, "noembed": true, "noframes": true, "xmp": true, "plaintext": true, "select": true, "datalist": true,
	"object": true, "svg": true, "math": true, "canvas": true, "audio": true, "video": true}

var blocks = map[string]bool{"p": true, "div": true, "tr": true, "li": true, "ul": true, "ol": true, "table": true,
	"blockquote": true, "pre": true, "hr": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true}

// htmlToText keeps the text of an HTML body that a reader would see, with the line breaks
// they would see. Quoted text keeps a "> " mark, as it has in a plain-text message.
//
// Text a mail program would not show is left out, and hidden reports that there was some, so
// that the message goes to a person. Hidden text is the way an email carries instructions
// for a model past the people involved.
//
// The body is parsed into the same tree a browser builds, so "inside a hidden element" means
// here what it means on screen.
//
// ponytail: this is not a browser. Colours, sizes, offsets and clipping are followed from an
// element to what is inside it, but no layout is worked out, so text under another element, or
// far below the rest after many blank lines, is not detected. A <style> rule is checked for what
// it could do to any text, not matched to elements. Rendering the message would close both.
func htmlToText(source string) (text string, hidden bool) {
	if len(source) > maxHTMLBytes {
		return "", true
	}
	// Mail programs run no scripts, so <noscript> is ordinary content to them and to us.
	document, err := html.ParseWithOptions(strings.NewReader(source), html.ParseOptionEnableScripting(false))
	if err != nil {
		return "", true
	}
	var out []byte
	atLineStart := func() bool { return len(out) == 0 || out[len(out)-1] == '\n' }
	space := func() {
		if !atLineStart() && out[len(out)-1] != ' ' {
			out = append(out, ' ')
		}
	}
	edge := func(tag string) { // the start or the end of an element
		switch {
		case tag == "td" || tag == "th":
			space()
		case blocks[tag]:
			if !atLineStart() {
				out = append(out, '\n')
			}
			if tag == "p" {
				out = append(out, '\n') // a paragraph has a blank line around it
			}
		}
	}

	// Walked with a list of our own, not by recursion: the depth of a message is the
	// sender's choice.
	type step struct {
		node   *html.Node
		look   look
		quoted int  // open <blockquote> elements around the node
		leave  bool // the element's children are done
	}
	sheet, hidden := readSheets(document)
	start := unstyled
	start.boxes = sheet.look.boxes
	steps := []step{{node: document, look: start}}
	for len(steps) > 0 {
		s := steps[len(steps)-1]
		steps = steps[:len(steps)-1]
		n := s.node
		switch {
		case s.leave:
			edge(n.Data)
			continue
		case n.Type == html.TextNode:
			if strings.TrimSpace(n.Data) != "" {
				shown, sure := s.look.shows(sheet)
				hidden = hidden || !sure
				if !shown {
					continue
				}
			}
			for _, r := range n.Data {
				if unicode.IsSpace(r) {
					space()
					continue
				}
				if atLineStart() {
					out = append(out, strings.Repeat("> ", min(s.quoted, 5))...)
				}
				out = utf8.AppendRune(out, r)
			}
			continue
		case n.Type == html.ElementNode && notText[n.Data]:
			// What a <style> holds was read before the walk.
			if n.Data != "style" && n.Data != "script" && n.Data != "title" && hasText(n) {
				hidden = true
			}
			continue
		case n.Type == html.ElementNode && n.Data == "br":
			out = append(out, '\n')
			continue
		case n.Type == html.ElementNode:
			inside, unseen := s.look.element(n)
			if unseen {
				hidden = hidden || hasText(n)
				continue
			}
			s.look = inside
			edge(n.Data)
			if n.Data == "blockquote" {
				s.quoted++
			}
			steps = append(steps, step{node: n, leave: true})
		case n.Type != html.DocumentNode:
			continue // comments and the like
		}
		for child := n.LastChild; child != nil; child = child.PrevSibling {
			steps = append(steps, step{node: child, look: s.look, quoted: s.quoted})
		}
	}

	lines := strings.Split(string(out), "\n")
	kept := lines[:0]
	for _, line := range lines {
		line = strings.TrimRight(line, " ")
		if line == "" && (len(kept) == 0 || kept[len(kept)-1] == "") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n"), hidden
}

// ownText is the text directly inside an element.
func ownText(n *html.Node) string {
	var text strings.Builder
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			text.WriteString(child.Data)
		}
	}
	return text.String()
}

// hasText reports whether anything inside the element is text a reader could have been shown.
func hasText(n *html.Node) bool {
	pending := []*html.Node{n}
	for len(pending) > 0 {
		n := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			switch {
			case child.Type == html.TextNode && strings.TrimSpace(child.Data) != "":
				return true
			case child.Type == html.ElementNode && child.Data != "script" && child.Data != "style":
				pending = append(pending, child)
			}
		}
	}
	return false
}

// hidingText is a second net under hidingSheet: the plain spellings of a hiding rule,
// looked for anywhere in a sheet with its spaces removed.
var hidingText = regexp.MustCompile(`display:none|visibility:(hidden|collapse)|mso-hide:all|color:transparent|` +
	`clip-path:|content-visibility:|(opacity|font-size|height|width|line-height):0(\.0*)?(px|pt|em|rem|%)?([;}!]|$)|` +
	`(text-indent|left|top|margin-left|margin-top):-[0-9]{3,}`)

// sheetStyle is what the <style> blocks of a message could do to any of its text.
type sheetStyle struct {
	inks, papers []colour
	look         look // of an element to which every rule applied; the colours are not used
	hides        bool
}

// readSheets reads every <style> block, wherever it stands: a browser applies one inside an
// <svg> or at the end to the whole message. hides is true when one may hide text.
func readSheets(document *html.Node) (s sheetStyle, hides bool) {
	s.look = unstyled
	pending := []*html.Node{document}
	for len(pending) > 0 {
		n := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if n.Type == html.ElementNode && n.Data == "style" && hidingSheet(ownText(n), &s) {
			s.hides = true
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			pending = append(pending, child)
		}
	}
	// Two rules may meet on one element.
	for _, ink := range s.inks {
		for _, paper := range s.papers {
			s.hides = s.hides || contrast(ink, paper) < readableContrast
		}
	}
	return s, s.hides
}

// hidingRule adds one block of declarations and reports whether it hides something by itself.
func (s *sheetStyle) hidingRule(style string) bool {
	l, hidden := unstyled.styled(style, false)
	if hidden || !l.paperKnown {
		return true
	}
	if l.inked {
		s.inks = append(s.inks, l.ink)
	}
	if l.painted {
		s.papers = append(s.papers, l.paper)
		// The rule may be for a link, which has a colour of its own.
		if !l.inked && contrast(linkBlue, l.paper) < readableContrast {
			return true
		}
	}
	s.look.clipped = s.look.clipped || l.clipped
	s.look.nowrap = s.look.nowrap || l.nowrap
	s.look.fixed = s.look.fixed || l.fixed
	s.look.loose = s.look.loose || l.loose || l.spill
	s.look.boxes = s.look.boxes || cellAsBox.MatchString(strings.ToLower(style))
	s.look.offset = max(s.look.offset, l.offset)
	shown, _ := l.shows(sheetStyle{look: unstyled})
	return !shown
}

// hidingSheet reports whether a <style> block holds a rule that hides something. Which
// elements a rule applies to is not worked out: the message goes to a person.
//
// The sheet is read the way a browser reads it, far enough to find every declaration:
// strings, comments, and blocks inside blocks such as @media. Each declaration then goes
// through the same test as an inline style. Where this code cannot be sure what a browser
// would make of the text, it says yes.
func hidingSheet(css string, s *sheetStyle) bool {
	// Two letters that turn into plain ones in lower case, which a browser does not do.
	if strings.ContainsAny(css, "\u212a\u0130") {
		return true
	}
	// Outlook wraps its sheet in an HTML comment, which a browser skips here.
	css = strings.NewReplacer("<!--", " ", "-->", " ").Replace(strings.ToLower(css))
	type block struct {
		declarations strings.Builder // what stands directly inside the block
		rule         bool            // a style rule, not an at-rule such as @media
	}
	var open []*block
	var recent strings.Builder // the text since the last "{", "}" or ";": what a "{" belongs to
	write := func(s string) {
		recent.WriteString(s)
		if len(open) > 0 {
			open[len(open)-1].declarations.WriteString(s)
		}
	}
	for i := 0; i < len(css); i++ {
		switch c := css[i]; {
		case c == '/' && strings.HasPrefix(css[i:], "/*"):
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				i = len(css) // a comment that never ends hides the rest from a browser too
				break
			}
			i += end + 3
			write(" ") // a comment separates words, as a space does
		case c == 'u' && strings.HasPrefix(css[i:], "url(") && !quotedAddress(css[i+4:]):
			// An address written without quotes runs to the next ")", and a browser reads
			// nothing inside it as a comment, a string or a block.
			end := strings.IndexByte(css[i:], ')')
			if end < 0 || strings.ContainsAny(css[i+4:i+end], "{};\"'\\") || strings.Contains(css[i:i+end], "/*") || strings.Contains(css[i:i+end], "*/") {
				return true
			}
			write(css[i : i+end+1])
			i += end
		case c == '"' || c == '\'':
			end := strings.IndexAny(css[i+1:], string(c)+"\n")
			if end < 0 || css[i+1+end] != c {
				return true // a string that never ends
			}
			inside := css[i+1 : i+1+end]
			// A brace or a comment mark inside a string is how a rule is hidden from a
			// reader that does not know about strings.
			if strings.ContainsAny(inside, `{}\`) || strings.Contains(inside, "/*") || strings.Contains(inside, "*/") {
				return true
			}
			write(css[i : i+2+end])
			i += end + 1
		case c == '{':
			b := &block{rule: !strings.HasPrefix(strings.TrimSpace(recent.String()), "@")}
			if len(open) > 0 && open[len(open)-1].rule {
				return true // a block inside a rule: newer than this code
			}
			write(";") // what stood before the block is not part of the next declaration
			open = append(open, b)
			recent.Reset()
		case c == '}':
			if len(open) > 0 {
				if s.hidingRule(open[len(open)-1].declarations.String()) {
					return true
				}
				open = open[:len(open)-1]
				write(";")
			}
			recent.Reset()
		case c == '\\':
			// An escape can spell "none", or a brace that is not one, unseen. The one escape
			// ordinary mail holds is Outlook's v\:* before a block.
			if len(open) > 0 || !strings.HasPrefix(css[i:], "\\:") {
				return true
			}
			write("\\:")
			i++
		default:
			write(string(c))
			if c == ';' {
				recent.Reset()
			}
		}
	}
	for _, b := range open { // a browser closes what the sheet left open
		if s.hidingRule(b.declarations.String()) {
			return true
		}
	}
	return hidingText.MatchString(strings.Join(strings.Fields(css), ""))
}

// quotedAddress reports whether what follows "url(" is a quoted string. Only the spaces CSS
// itself knows may stand before the quote: to a browser, any other character starts an
// address without quotes.
func quotedAddress(rest string) bool {
	rest = strings.TrimLeft(rest, " \t\n\r\f")
	return strings.HasPrefix(rest, "\"") || strings.HasPrefix(rest, "'")
}

// look is how the text at one place in a message appears, as far as this code follows it.
type look struct {
	ink, paper, link colour // the text, what is behind it, and a link inside it
	paperKnown       bool   // false behind a picture, a gradient, or a value that was not understood
	inked, painted   bool   // the message itself gave the colour
	// loose is true when the text may stand outside the box that has the background: the box has
	// a height of its own, or the text was moved. spill is the part of that which the element
	// does to its own background. inline is true when the background is that of a run of text,
	// which is not painted behind a block inside it.
	loose, spill, inline bool
	opacity              float64
	size                 float64 // of the font, in pixels
	offset               float64 // all the ways it is pushed aside or down, added up, in pixels
	// Text in a box of a fixed size that cuts off what does not fit may be cut off itself.
	clipped, fixed, nowrap bool
	sized                  bool // the box has a width in pixels
	boxes                  bool // a <style> rule may make a table cell an ordinary box, which does not grow with its text
}

const (
	// readableContrast is the least difference between text and background, on the scale of
	// WCAG, where 1 is none and black on white is 21. The light grey of a signature, #aaa on
	// white, is 2.3. #ccc is 1.6, and white on a pale yellow 1.1.
	readableContrast = 1.7
	readableOpacity  = 0.3
	readableFont     = 5   // pixels
	farAside         = 500 // pixels: off a narrow window. An Outlook indent can be 4.5 inches, 432.
	farInClip        = 200 // the same in a box that cuts off what does not fit
)

var (
	black, white = colour{0, 0, 0, 1}, colour{1, 1, 1, 1}
	linkBlue     = colour{0x11 / 255.0, 0x55 / 255.0, 0xcc / 255.0, 1}
	unstyled     = look{ink: black, paper: white, link: linkBlue, paperKnown: true, opacity: 1, size: 16}
)

// shows reports whether text of this look can be seen, and whether that is sure. Text that is
// shown and not sure is kept, and the message goes to a person.
func (l look) shows(sheet sheetStyle) (shown, sure bool) {
	if !l.seen() {
		return false, false
	}
	// With what a <style> rule may add.
	m := l
	m.clipped, m.fixed, m.nowrap = l.clipped || sheet.look.clipped, l.fixed || sheet.look.fixed, l.nowrap || sheet.look.nowrap
	m.loose = l.loose || sheet.look.loose
	if m.clipped { // Outlook's sheets hold indents of their own, for lists that are not there
		m.offset += sheet.look.offset
	}
	sure = l.paperKnown && m.seen()
	for _, ink := range sheet.inks {
		sure = sure && !(l.painted && contrast(ink, l.paper) < readableContrast)
	}
	for _, paper := range sheet.papers {
		sure = sure && !(l.inked && contrast(l.ink, paper) < readableContrast)
	}
	return true, sure
}

func (l look) seen() bool {
	if l.clipped && (l.fixed || l.nowrap || l.offset >= farInClip) || l.offset >= farAside ||
		l.opacity < readableOpacity || l.size < readableFont {
		return false
	}
	ink := l.ink
	ink.a *= l.opacity
	if l.paperKnown && contrast(ink, l.paper) < readableContrast {
		return false
	}
	// Where the background may be missing, the text must be readable without it.
	return l.paperKnown && !l.loose || contrast(ink, white) >= readableContrast
}

// element gives the look of what is inside an element, from the look around it. hidden is true
// when the element shows nothing.
func (l look) element(n *html.Node) (inside look, hidden bool) {
	outer := l
	l.spill = false
	row, picture := false, false
	switch n.Data {
	case "caption", "legend": // stands outside the box around it
		l.loose = true
	case "table", "thead", "tbody", "tfoot", "tr", "td", "th":
		row = !l.boxes
	case "mark", "button": // a browser gives these colours of their own
		l.ink, l.paper, l.paperKnown = black, colour{1, 1, 0, 1}, true
		if n.Data == "button" {
			l.paper = colour{0.94, 0.94, 0.94, 1}
		}
	case "small", "sub", "sup":
		l.size *= 0.83
	case "details":
		if !slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "open" }) {
			return l, true
		}
	}
	var style strings.Builder
	link := false
	table := row || l.boxes && (n.Data == "table" || n.Data == "tr" || n.Data == "td" || n.Data == "th")
	// Backwards, because a browser takes the first of two attributes with one name.
	for _, a := range slices.Backward(n.Attr) {
		value := strings.ToLower(strings.Trim(a.Val, " \t\n\r\f"))
		switch a.Key {
		case "hidden", "popover":
			return l, true
		case "style":
			style.WriteString(";" + a.Val)
		case "href":
			link = n.Data == "a"
		case "width", "height":
			if value != "" && l.declare(a.Key, value, row) {
				return l, true
			}
		case "cellpadding", "cellspacing", "hspace", "vspace":
			if value != "" && l.declare("padding", value, row) {
				return l, true
			}
		case "background":
			picture = picture || value != ""
		case "bgcolor":
			// Anywhere else a browser ignores it. That of the body may not survive in a web page
			// such as Gmail, so text must be readable without it.
			if (table || n.Data == "body") && value != "" && value != "transparent" {
				l.paper, l.paperKnown = attributeColour(value)
				l.painted, l.loose, l.inline = true, n.Data == "body", false
			}
		case "color", "text", "link", "vlink":
			if value == "" || a.Key == "color" && n.Data != "font" || a.Key != "color" && n.Data != "body" {
				continue
			}
			c, known := attributeColour(value)
			switch {
			case !known, a.Key == "vlink" && contrast(c, white) < readableContrast:
				return l, true
			case a.Key == "link":
				l.link = c
			case a.Key != "vlink":
				l.ink, l.inked = c, true
			}
		}
	}
	if link {
		l.ink = l.link
	}
	block := table || blocks[n.Data] || n.Data == "body" || n.Data == "html" || n.Data == "center"
	if l.inline && (block || cellAsBox.MatchString(strings.ToLower(style.String()))) {
		l.loose = true
	}
	inside, hidden = l.styledIn(outer, style.String(), row, !block)
	inside.paperKnown = inside.paperKnown && !picture
	return inside, hidden
}

// cellAsBox finds a declaration that can turn a row or a run of text into an ordinary box.
var cellAsBox = regexp.MustCompile(`display|float|position`)

// styled gives the look of what is inside an element with this inline style, or this block of
// a <style> rule.
func (l look) styled(style string, row bool) (inside look, hidden bool) {
	return l.styledIn(l, style, row, false)
}

// styledIn is styled for an element whose tag and attributes changed the look already. outer is
// the look around it. row is true for a part of a table, and inline for an element that is no block.
//
// For each property that can hide an element, only values known to show it are accepted. A
// value this code cannot read counts as hiding: the message then goes to a person, which
// costs a little time, while hidden text that reached the model would let a stranger speak
// to it unseen. The same goes for a style a browser may cut into declarations elsewhere than
// this code does: a dark background that only this code sees would excuse white text.
func (l look) styledIn(outer look, style string, row, inline bool) (inside look, hidden bool) {
	style = quotedString.ReplaceAllString(style, "quoted")
	if !plainStyle(style) {
		return l, true
	}
	style = strings.ToLower(style)
	if cellAsBox.MatchString(style) {
		row = false
	}
	var inks, papers []colour
	picture := false
	// The size of the font first: other sizes are measured in it.
	declarations := strings.Split(style, ";")
	slices.SortStableFunc(declarations, func(a, b string) int {
		isFont := func(s string) int {
			if strings.HasPrefix(strings.TrimSpace(s), "font") {
				return 0
			}
			return 1
		}
		return isFont(a) - isFont(b)
	})
	for _, declaration := range declarations {
		name, value, found := strings.Cut(declaration, ":")
		if !found {
			continue
		}
		name = strings.TrimSpace(name)
		full := name
		for _, prefix := range []string{"-webkit-", "-moz-", "-ms-", "-o-"} {
			name = strings.TrimPrefix(name, prefix)
		}
		value = strings.TrimSpace(important.ReplaceAllString(strings.TrimSpace(value), ""))
		if value == "" {
			continue
		}
		switch name {
		case "display":
			inline = value == "inline" || inline && cssWide[value]
		case "color":
			c, ok := styleColour(value)
			switch value {
			case "auto": // Outlook's, which a browser does not know
				continue
			case "inherit", "unset", "currentcolor":
				c, ok = outer.ink, true
			case "initial":
				c, ok = black, true
			}
			if !ok || c.a < readableOpacity || full != name {
				return l, true
			}
			inks = append(inks, c)
			continue
		case "background", "background-color":
			c, ok := backgroundColour(value)
			if value == "inherit" {
				c, ok = outer.paper, outer.paperKnown
			}
			picture = picture || !ok || full != name
			papers = append(papers, c)
			continue
		case "background-image":
			picture = picture || value != "none" && !cssWide[value]
			continue
		case "background-clip": // the background may be painted behind less than the text
			picture = picture || value != "border-box" && value != "padding-box" && !cssWide[value]
			continue
		case "box-shadow": // one inside the box covers its background
			picture = picture || strings.Contains(value, "inset")
			continue
		}
		if !cssWide[value] && (hides(name, value) || l.declare(name, value, row)) {
			return l, true
		}
	}
	// Two values for one thing: which one a browser takes is not worked out.
	if differ(inks) {
		return l, true
	}
	if len(inks) > 0 {
		l.ink, l.inked = inks[0], true
	}
	if len(papers) > 0 {
		l.paper, l.paperKnown = papers[0].over(outer.paper), outer.paperKnown || papers[0].a == 1
		l.painted = true
		if papers[0].a == 1 {
			l.loose, l.inline = false, inline
		}
	}
	l.loose = l.loose || l.spill || l.sized && l.nowrap
	if picture || differ(papers) {
		l.paperKnown = false
	}
	return l, false
}

func differ(colours []colour) bool {
	return slices.ContainsFunc(colours, func(c colour) bool { return c != colours[0] })
}

var quotedString = regexp.MustCompile(`"[^"';(){}\[\]\\\n]*"|'[^"';(){}\[\]\\\n]*'`)

// plainStyle reports whether a browser cuts a style into declarations at every ";", as this
// code does. An escape or a comment is a way to write "none" so that a simple reader misses it.
func plainStyle(style string) bool {
	if strings.ContainsAny(style, `\"'{}`) || strings.Contains(style, "/*") {
		return false
	}
	var open []rune
	for _, r := range style {
		switch {
		case r > 126, r < ' ' && !strings.ContainsRune("\t\n\r\f", r):
			return false // Go and CSS do not agree on what is a space, or on lower case
		case r == ';' && len(open) > 0:
			return false
		case r == '(':
			open = append(open, ')')
		case r == '[':
			open = append(open, ']')
		case r == ')' || r == ']':
			if len(open) == 0 || open[len(open)-1] != r {
				return false
			}
			open = open[:len(open)-1]
		}
	}
	return len(open) == 0
}

// declare follows a declaration that hides text only together with others. It reports whether
// the element is hidden already.
func (l *look) declare(name, value string, row bool) (hidden bool) {
	name = strings.NewReplacer("block-size", "height", "inline-size", "width").Replace(name)
	size, unit, isNumber := measure(value)
	inPixels := size * l.pixels(unit)
	switch {
	case name == "overflow" || name == "overflow-x" || name == "overflow-y":
		l.clipped = l.clipped || value != "visible"
	case name == "white-space" || name == "text-wrap" || name == "text-wrap-mode":
		l.nowrap = strings.Contains(value, "nowrap") || value == "pre" || strings.Contains(value, "(")
	case name == "position" || name == "float": // the box around it does not grow with it
		l.loose = l.loose || value != "static" && value != "relative" && value != "none"
	case name == "font-size" || name == "font":
		for _, word := range splitWords(value) {
			word, _, _ = strings.Cut(word, "/")
			size, unit, isNumber := measure(word)
			switch {
			case !isNumber || unit == "" && name == "font": // a bare number there is a weight
			case unit == "em" || unit == "%" || unit == "ex" || unit == "ch":
				l.size *= size * map[string]float64{"em": 1, "%": 0.01, "ex": 0.5, "ch": 0.5}[unit]
			default:
				l.size = size * pixels[unit]
			}
		}
		if name == "font-size" && !isNumber {
			switch value {
			case "smaller":
				l.size *= 0.83
			case "larger":
			default:
				l.size = 16
			}
		}
		return l.size < readableFont
	case name == "opacity":
		if unit == "%" {
			size /= 100
		}
		l.opacity *= min(size, 1)
		return l.opacity < readableOpacity
	case name == "line-height":
		if unit == "" {
			inPixels = size * l.size
		}
		if isNumber && inPixels >= 100 && unit != "%" {
			l.offset += inPixels
		}
	case name == "height" || name == "max-height" || name == "width" || name == "max-width" || name == "min-width":
		if !isNumber {
			break
		}
		tall := strings.HasSuffix(name, "height")
		switch {
		case !strings.HasPrefix(name, "min-") && (inPixels < 2 || inPixels < 10 && unit != "%"): // less than a line
			return true
		case name != "max-width" && !tall && inPixels > 1500:
			return true // its far side is off the screen
		case tall && unit != "%":
			// A row of a table grows with its text, whatever height it is given.
			l.fixed, l.spill = l.fixed || !row, l.spill || !row
		case !tall && name != "min-width":
			l.sized = l.sized || !row && unit != "%"
			l.fixed = l.fixed || inPixels < 60 && (unit != "%" || size < 5)
		}
	case isOffset(name):
		largest := 0.0
		for _, word := range splitWords(value) {
			if _, isColour := styleColour(word); isColour {
				continue // of a border
			}
			number, unit, isNumber := measure(word)
			_, known := pixels[unit]
			factor := l.pixels(unit)
			switch {
			case strings.Contains(word, "(") || isNumber && !known || number*factor <= -200:
				return true
			case isNumber:
				largest = max(largest, number*factor)
				l.loose = l.loose || number < 0 || number > 0 && movesBox(name)
				l.spill = l.spill || number < 0 && name == "text-indent"
			}
		}
		l.offset += largest
		return l.offset >= farAside
	}
	return false
}

// pixels is how many pixels one of a unit is here.
func (l look) pixels(unit string) float64 {
	if unit == "em" || unit == "ex" || unit == "ch" {
		return pixels[unit] * max(l.size, 16) / 16
	}
	return pixels[unit]
}

// movesBox reports whether a property moves an element away from the background around it.
func movesBox(name string) bool {
	return name == "left" || name == "right" || name == "top" || name == "bottom" || strings.HasPrefix(name, "inset") || name == "vertical-align"
}

// isOffset reports whether a property can push text away from where it would stand.
func isOffset(name string) bool {
	return movesBox(name) || name == "text-indent" || !strings.HasSuffix(name, "radius") &&
		(strings.HasPrefix(name, "margin") || strings.HasPrefix(name, "padding") || strings.HasPrefix(name, "border"))
}

var (
	important = regexp.MustCompile(`!\s*important$`)
	// cssWide are values that say nothing by themselves.
	cssWide = map[string]bool{"inherit": true, "initial": true, "unset": true, "revert": true, "revert-layer": true}
	// shown are the values of display that show an element. Any other value hides it, or is
	// one this code does not know, which is treated the same.
	shown = map[string]bool{"inline": true, "block": true, "inline-block": true, "list-item": true, "table": true,
		"inline-table": true, "table-row": true, "table-cell": true, "table-row-group": true, "table-header-group": true,
		"table-footer-group": true,
		"flex":               true, "inline-flex": true, "grid": true, "inline-grid": true, "flow-root": true}
	sizeWords = map[string]bool{"xx-small": true, "x-small": true, "small": true, "medium": true, "large": true,
		"x-large": true, "xx-large": true, "xxx-large": true, "smaller": true, "larger": true}
	// pixels is roughly how many pixels one of each unit is.
	pixels = map[string]float64{"": 1, "px": 1, "pt": 1.33, "pc": 16, "in": 96, "cm": 38, "mm": 3.8, "q": 0.95,
		"em": 16, "rem": 16, "ex": 8, "ch": 8, "%": 5, // of a width: a whole one is more than any offset may be
		"vw": 10, "vh": 10, "vmin": 10, "vmax": 10}
)

// hides reports whether one declaration hides its element by itself.
func hides(name, value string) bool {
	size, unit, isNumber := measure(value)
	switch name {
	case "display":
		return !shown[value]
	case "visibility":
		return value != "visible"
	case "opacity", "zoom", "scale":
		if unit == "%" {
			size /= 100
		}
		return !isNumber || size < readableOpacity
	case "font-size":
		return !readableSize(value)
	case "font":
		// The shorthand: "italic bold 12px/30px Georgia". A bare number of 1 or more is a weight.
		for _, word := range strings.Fields(value) {
			fontSize, lineHeight, hasLineHeight := strings.Cut(word, "/")
			number, unit, isNumber := measure(fontSize)
			isSize := isNumber && (unit != "" || number < 1 || hasLineHeight)
			if isSize && !readableSize(fontSize) || hasLineHeight && hides("line-height", lineHeight) {
				return true
			}
		}
		return strings.ContainsAny(value, "()")
	case "line-height": // lines closer than this lie over each other
		least := map[string]float64{"": 0.6, "em": 0.6, "rem": 0.6, "%": 60}[unit]
		if least == 0 {
			size, least = size*pixels[unit], 6
		}
		return isNumber && size < least || strings.ContainsAny(value, "()")
	case "height", "max-height", "width", "max-width":
		return strings.ContainsAny(value, "()")
	case "letter-spacing", "word-spacing": // letters over each other, or far apart
		space := size * pixels[unit]
		return isNumber && (space < -3 || space > 50) || strings.ContainsAny(value, "()")
	case "clip", "clip-path", "mask", "mask-image", "transform", "translate", "rotate", "filter", "backdrop-filter",
		"content-visibility", "mix-blend-mode", "text-security", "contain", "offset", "offset-path":
		return value != "none" && value != "auto" && value != "visible" && value != "normal"
	case "text-fill-color": // it wins over every color inside, and ordinary mail does not use it
		return true
	case "text-stroke", "text-stroke-width": // a wide outline covers the letters
		return slices.ContainsFunc(splitWords(value), func(word string) bool {
			number, unit, isNumber := measure(word)
			return isNumber && (pixels[unit] == 0 || number*pixels[unit] > 1)
		})
	case "unicode-bidi": // the letters in another order than they are shown
		return strings.Contains(value, "override")
	case "z-index":
		return isNumber && size < 0
	case "mso-hide": // Outlook's own way to hide
		return value != "none"
	}
	return false
}

// readableSize reports whether a font size is one a person can read.
func readableSize(value string) bool {
	if sizeWords[value] {
		return true
	}
	size, unit, isNumber := measure(value)
	factor, known := pixels[unit]
	if unit == "%" {
		factor = 0.16
	}
	return isNumber && known && size*factor >= readableFont
}

// splitWords cuts a value at the spaces that are not inside brackets.
func splitWords(value string) []string {
	depth := 0
	return strings.FieldsFunc(value, func(r rune) bool {
		if r == '(' {
			depth++
		} else if r == ')' {
			depth--
		}
		return depth == 0 && unicode.IsSpace(r)
	})
}

// colour is red, green, blue and alpha, each from 0 to 1.
type colour struct{ r, g, b, a float64 }

// over is the colour seen where c lies over another.
func (c colour) over(below colour) colour {
	mix := func(top, bottom float64) float64 { return top*c.a + bottom*(1-c.a) }
	return colour{mix(c.r, below.r), mix(c.g, below.g), mix(c.b, below.b), 1}
}

// contrast compares text with what is behind it, as WCAG 2 defines it: from 1 to 21.
func contrast(ink, paper colour) float64 {
	luminance := func(c colour) float64 {
		linear := func(v float64) float64 {
			if v <= 0.04045 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*linear(c.r) + 0.7152*linear(c.g) + 0.0722*linear(c.b) + 0.05
	}
	a, b := luminance(ink.over(paper)), luminance(paper)
	return max(a, b) / min(a, b)
}

var (
	hexColour = regexp.MustCompile(`^#([0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})$`)
	// functionColour is strict: a browser ignores a colour with a mistake in it, and then the
	// text has another one than this code would think. The two forms are "1, 2, 3, 4" and
	// "1 2 3 / 4".
	functionColour = func() *regexp.Regexp {
		const n, alpha = `\s*([+-]?\d*\.?\d+(?:%|deg)?)\s*`, `\s*([+-]?\d*\.?\d+%?)\s*`
		return regexp.MustCompile(`^(rgb|hsl)a?\((?:` + n + `,` + n + `,` + n + `(?:,` + alpha + `)?|` +
			n + `\s` + n + `\s` + n + `(?:/` + alpha + `)?)\)$`)
	}()
	attributeHex = regexp.MustCompile(`^(#[0-9a-f]{3}|#?[0-9a-f]{6})$`)
)

// styleColour reads a colour in a style. ok is false for anything a browser may not read, or
// may read differently.
func styleColour(value string) (c colour, ok bool) {
	if hex, named := colourNames[value]; named {
		value = "#" + hex
	}
	if value == "transparent" {
		return colour{}, true
	}
	if hexColour.MatchString(value) {
		digits := value[1:]
		if len(digits) < 6 {
			var long strings.Builder
			for _, d := range digits {
				long.WriteString(string(d) + string(d))
			}
			digits = long.String()
		}
		n, err := strconv.ParseUint((digits + "ff")[:8], 16, 32)
		part := func(shift uint) float64 { return float64(n>>shift&0xff) / 255 }
		return colour{part(24), part(16), part(8), part(0)}, err == nil
	}
	found := functionColour.FindStringSubmatch(value)
	if found == nil {
		return colour{}, false
	}
	parts := found[2:6]
	if parts[0] == "" {
		parts = found[6:10]
	}
	var v [4]float64
	var units [4]string
	for i, part := range parts {
		v[i], units[i], _ = measure(part)
	}
	clamp := func(f float64) float64 { return min(max(f, 0), 1) }
	if parts[3] == "" {
		v[3] = 1
	} else if units[3] == "%" {
		v[3] /= 100
	}
	v[3] = clamp(v[3])
	if found[1] == "rgb" {
		if units[0] != units[1] || units[1] != units[2] || units[0] == "deg" {
			return colour{}, false
		}
		full := 255.0
		if units[0] == "%" {
			full = 100
		}
		return colour{clamp(v[0] / full), clamp(v[1] / full), clamp(v[2] / full), v[3]}, true
	}
	if units[0] == "%" || units[1] != "%" || units[2] != "%" {
		return colour{}, false
	}
	hue, saturation, light := math.Mod(math.Mod(v[0], 360)+360, 360), clamp(v[1]/100), clamp(v[2]/100)
	channel := func(n float64) float64 { // the formula of CSS Color 4
		k := math.Mod(n+hue/30, 12)
		return light - saturation*min(light, 1-light)*max(-1, min(k-3, 9-k, 1))
	}
	return colour{channel(0), channel(8), channel(4), v[3]}, true
}

// attributeColour reads a colour in an attribute such as bgcolor. A browser makes a colour of
// anything there, by rules of its own: "fff" is nearly black. Only the plain forms are read.
func attributeColour(value string) (c colour, ok bool) {
	if hex, named := colourNames[value]; named {
		value = hex
	}
	if !attributeHex.MatchString(value) {
		return colour{}, false
	}
	return styleColour("#" + strings.TrimPrefix(value, "#"))
}

// noPicture are the rests of a background value that add nothing to its colour. They are whole,
// because a browser ignores a value with one word too many.
var noPicture = map[string]bool{"": true, "none": true, "none repeat scroll 0 0": true, "none repeat scroll 0% 0%": true,
	"repeat scroll 0 0": true, "repeat scroll 0% 0%": true, "no-repeat": true, "0 0": true, "0% 0%": true}

// backgroundColour reads the colour of a background. ok is false when there is, or may be,
// anything else.
func backgroundColour(value string) (c colour, ok bool) {
	if value == "initial" || value == "unset" {
		return colour{}, true
	}
	var rest []string
	colours := 0
	for _, word := range splitWords(value) {
		if found, isColour := styleColour(word); isColour {
			c = found
			colours++
		} else {
			rest = append(rest, word)
		}
	}
	return c, colours <= 1 && noPicture[strings.Join(rest, " ")]
}

// colourNames are the names CSS knows, and those of its system colours that mail uses.
var colourNames = func() map[string]string {
	names := map[string]string{}
	for _, pair := range strings.Fields(`aliceblue:f0f8ff antiquewhite:faebd7 aqua:00ffff aquamarine:7fffd4 azure:f0ffff
		beige:f5f5dc bisque:ffe4c4 black:000000 blanchedalmond:ffebcd blue:0000ff blueviolet:8a2be2 brown:a52a2a
		burlywood:deb887 cadetblue:5f9ea0 chartreuse:7fff00 chocolate:d2691e coral:ff7f50 cornflowerblue:6495ed
		cornsilk:fff8dc crimson:dc143c cyan:00ffff darkblue:00008b darkcyan:008b8b darkgoldenrod:b8860b darkgray:a9a9a9
		darkgreen:006400 darkgrey:a9a9a9 darkkhaki:bdb76b darkmagenta:8b008b darkolivegreen:556b2f darkorange:ff8c00
		darkorchid:9932cc darkred:8b0000 darksalmon:e9967a darkseagreen:8fbc8f darkslateblue:483d8b darkslategray:2f4f4f
		darkslategrey:2f4f4f darkturquoise:00ced1 darkviolet:9400d3 deeppink:ff1493 deepskyblue:00bfff dimgray:696969
		dimgrey:696969 dodgerblue:1e90ff firebrick:b22222 floralwhite:fffaf0 forestgreen:228b22 fuchsia:ff00ff
		gainsboro:dcdcdc ghostwhite:f8f8ff gold:ffd700 goldenrod:daa520 gray:808080 green:008000 greenyellow:adff2f
		grey:808080 honeydew:f0fff0 hotpink:ff69b4 indianred:cd5c5c indigo:4b0082 ivory:fffff0 khaki:f0e68c
		lavender:e6e6fa lavenderblush:fff0f5 lawngreen:7cfc00 lemonchiffon:fffacd lightblue:add8e6 lightcoral:f08080
		lightcyan:e0ffff lightgoldenrodyellow:fafad2 lightgray:d3d3d3 lightgreen:90ee90 lightgrey:d3d3d3 lightpink:ffb6c1
		lightsalmon:ffa07a lightseagreen:20b2aa lightskyblue:87cefa lightslategray:778899 lightslategrey:778899
		lightsteelblue:b0c4de lightyellow:ffffe0 lime:00ff00 limegreen:32cd32 linen:faf0e6 magenta:ff00ff maroon:800000
		mediumaquamarine:66cdaa mediumblue:0000cd mediumorchid:ba55d3 mediumpurple:9370db mediumseagreen:3cb371
		mediumslateblue:7b68ee mediumspringgreen:00fa9a mediumturquoise:48d1cc mediumvioletred:c71585 midnightblue:191970
		mintcream:f5fffa mistyrose:ffe4e1 moccasin:ffe4b5 navajowhite:ffdead navy:000080 oldlace:fdf5e6 olive:808000
		olivedrab:6b8e23 orange:ffa500 orangered:ff4500 orchid:da70d6 palegoldenrod:eee8aa palegreen:98fb98
		paleturquoise:afeeee palevioletred:db7093 papayawhip:ffefd5 peachpuff:ffdab9 peru:cd853f pink:ffc0cb plum:dda0dd
		powderblue:b0e0e6 purple:800080 rebeccapurple:663399 red:ff0000 rosybrown:bc8f8f royalblue:4169e1
		saddlebrown:8b4513 salmon:fa8072 sandybrown:f4a460 seagreen:2e8b57 seashell:fff5ee sienna:a0522d silver:c0c0c0
		skyblue:87ceeb slateblue:6a5acd slategray:708090 slategrey:708090 snow:fffafa springgreen:00ff7f steelblue:4682b4
		tan:d2b48c teal:008080 thistle:d8bfd8 tomato:ff6347 turquoise:40e0d0 violet:ee82ee wheat:f5deb3 white:ffffff
		whitesmoke:f5f5f5 yellow:ffff00 yellowgreen:9acd32 window:ffffff windowtext:000000`) {
		name, hex, _ := strings.Cut(pair, ":")
		names[name] = hex
	}
	return names
}()

// measure splits "12.5px" into 12.5 and "px".
func measure(s string) (number float64, unit string, isNumber bool) {
	end := 0
	for end < len(s) && (s[end] >= '0' && s[end] <= '9' || s[end] == '.' || s[end] == '-' || s[end] == '+') {
		end++
	}
	number, err := strconv.ParseFloat(s[:end], 64)
	return number, strings.TrimSpace(s[end:]), err == nil
}

// senderAuthenticated reports whether Gmail itself found the From domain genuine when the
// message arrived. Gmail writes its verdict in an Authentication-Results header above
// everything the sender wrote, so only the first such header counts.
//
// ponytail: written from the documented header format and not yet checked on a real
// mailbox, including for mail between two mailboxes of the same firm. A domain that
// publishes no SPF, DKIM or DMARC is never authenticated, and its mail goes to a person.
func senderAuthenticated(p *gmailapi.MessagePart, from core.Address) bool {
	domain := strings.ToLower(from.Domain())
	if domain == "" {
		return false
	}
	for _, h := range p.Headers {
		if strings.EqualFold(h.Name, "Authentication-Results") {
			return gmailVouchesFor(h.Value, domain)
		}
	}
	return false
}

// gmailVouchesFor reads one Authentication-Results value. It says yes for a DMARC pass for
// the domain. Where the domain publishes no DMARC policy, it applies the same test itself: a
// DKIM signature or an SPF pass by that domain or a parent of it.
//
// The value repeats text the sender chose, such as the address the message was sent from, so
// it is read strictly. Anything but the plain form Gmail writes for an ordinary address makes
// the answer no.
func gmailVouchesFor(value, domain string) bool {
	// Gmail writes the first characters of a DKIM signature as header.b, and puts them in
	// quotes when one of them is a "/", a "+" or an "=". That happens to about one genuine
	// message in five. Such a quoted piece holds only the letters of a signature, so it is
	// taken out here, and it alone: no ";" and no bracket can hide in it.
	value = quotedSignature.ReplaceAllString(value, "header.b=quoted")
	// Any other quoted string, or an escape, can hold a ";" or a bracket. That would let a
	// sender's own address pass as a result.
	if strings.ContainsAny(value, `"\`) {
		return false
	}
	value, balanced := withoutComments(value)
	if !balanced {
		return false
	}
	parts := strings.Split(strings.ToLower(value), ";")
	if author := strings.Fields(parts[0]); len(author) == 0 || len(author) > 2 || author[0] != "mx.google.com" {
		return false
	}
	var dmarc []string
	spfResults, aligned := 0, false
	for _, part := range parts[1:] {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		method, result, _ := strings.Cut(fields[0], "=")
		// Every result starts with the name of a check, such as "spf". Anything else there is
		// a piece of some other text that was cut at a ";".
		if !checkName.MatchString(method) {
			return false
		}
		proven := ""
		switch {
		case method == "dmarc":
			if result == "pass" && property(fields, "header.from") != domain {
				result = "pass for another domain"
			}
			dmarc = append(dmarc, result)
		case method == "spf":
			spfResults++
			if result == "pass" {
				proven = property(fields, "smtp.mailfrom")
			}
		case method == "dkim" && result == "pass":
			if proven = property(fields, "header.i"); proven == "" {
				proven = property(fields, "header.d")
			}
		}
		proven = proven[strings.LastIndex(proven, "@")+1:]
		aligned = aligned || proven != "" && (domain == proven || strings.HasSuffix(domain, "."+proven))
	}
	switch {
	case len(dmarc) > 1 || spfResults > 1:
		return false // Gmail gives one of each: this value is not what it seems
	case len(dmarc) == 1 && dmarc[0] != "none":
		return dmarc[0] == "pass" // Gmail's own DMARC verdict is final
	}
	return aligned
}

var checkName = regexp.MustCompile("^[a-z0-9-]+$")

// quotedSignature is header.b with its value in quotes: nothing but base64 letters, and short.
var quotedSignature = regexp.MustCompile(`\bheader\.b="[A-Za-z0-9+/=]{1,16}"`)

func property(fields []string, name string) string {
	for _, field := range fields[1:] {
		if value, found := strings.CutPrefix(field, name+"="); found {
			return strings.Trim(value, "<>")
		}
	}
	return ""
}

// withoutComments removes the remarks in brackets that a mail server adds to its results.
// balanced is false when the brackets do not pair up or sit inside each other, which Gmail
// does not write.
func withoutComments(s string) (text string, balanced bool) {
	var out strings.Builder
	open := false
	for _, r := range s {
		switch {
		case r == '(' && !open:
			open = true
		case r == ')' && open:
			open = false
		case r == '(' || r == ')':
			return "", false
		case !open:
			out.WriteRune(r)
		}
	}
	return out.String(), !open
}
