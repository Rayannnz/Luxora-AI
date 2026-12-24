package ai

import (
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// invalidAnswer says which rule an answer broke. It is always our own fixed text, never the
// model's, so it is safe to log and to send back with the retry.
type invalidAnswer string

func (e invalidAnswer) Error() string { return "ai: invalid answer: " + string(e) }

// Limits on what is stored and shown to staff.
const (
	maxTextBytes   = 700
	maxReasonBytes = 1500
	maxListItems   = 20
)

// decodeStrict accepts exactly one JSON object with no unknown fields.
func decodeStrict(content string, into any) error {
	d := json.NewDecoder(strings.NewReader(content))
	d.DisallowUnknownFields()
	// The decoder's own error can quote the answer, so it is not passed on.
	if err := d.Decode(into); err != nil {
		return invalidAnswer("it is not one JSON object that matches the schema")
	}
	if _, err := d.Token(); err != io.EOF {
		return invalidAnswer("there is something after the JSON object")
	}
	return nil
}

// commonFields are in both schemas. Pointers, so that a missing or null field is noticed.
type commonFields struct {
	Text                 *string  `json:"text"`
	Reason               *string  `json:"reason"`
	Confidence           *float64 `json:"confidence"`
	RequiresHumanReview  *bool    `json:"requires_human_review"`
	MissingOrConflicting []string `json:"missing_or_conflicting"`
	Evidence             []string `json:"evidence"`
}

// Answer is what both tasks return.
type Answer struct {
	// Text is the one or two sentences for the email body, or empty when there is nothing to
	// write. It holds no greeting, closing or footer.
	Text       string
	Reason     string
	Confidence float64
	// RequiresHumanReview means a person must look before anything is done with the answer.
	RequiresHumanReview  bool
	MissingOrConflicting []string
	// Evidence holds ids of messages in the thread that was given. It is never empty.
	Evidence []string
}

// checkCommon checks the shared fields. ids are the messages the model was shown.
func checkCommon(f commonFields, ids []string, style textRules) (Answer, error) {
	if f.Text == nil || f.Reason == nil || f.Confidence == nil || f.RequiresHumanReview == nil ||
		f.MissingOrConflicting == nil || f.Evidence == nil {
		return Answer{}, invalidAnswer("a required field is missing")
	}
	if *f.Confidence < 0 || *f.Confidence > 1 {
		return Answer{}, invalidAnswer("confidence is not between 0 and 1")
	}
	if strings.TrimSpace(*f.Reason) == "" || len(*f.Reason) > maxReasonBytes {
		return Answer{}, invalidAnswer("reason is empty or too long")
	}
	if len(f.MissingOrConflicting) > maxListItems {
		return Answer{}, invalidAnswer("missing_or_conflicting is too long")
	}
	for _, s := range f.MissingOrConflicting {
		if strings.TrimSpace(s) == "" || len(s) > maxReasonBytes {
			return Answer{}, invalidAnswer("missing_or_conflicting has an empty or too long entry")
		}
	}
	if len(f.Evidence) == 0 {
		return Answer{}, invalidAnswer("evidence is empty")
	}
	for i, id := range f.Evidence {
		// A real model copied the id together with what stands around it in the message block:
		// id="...". It still has to be one of the messages that were supplied.
		id = strings.Trim(strings.TrimPrefix(strings.TrimSpace(id), "id="), `"'`)
		if !slices.Contains(ids, id) {
			return Answer{}, invalidAnswer("evidence names a message that was not supplied")
		}
		f.Evidence[i] = id
	}
	text := strings.TrimSpace(*f.Text)
	if text != "" {
		if err := style.check(text); err != nil {
			return Answer{}, err
		}
	}
	return Answer{
		Text: text, Reason: strings.TrimSpace(*f.Reason), Confidence: *f.Confidence,
		RequiresHumanReview:  *f.RequiresHumanReview,
		MissingOrConflicting: f.MissingOrConflicting, Evidence: f.Evidence,
	}, nil
}

// textRules checks the sentences that go into an email (PRD FR-12).
type textRules struct {
	signOff, footer string
	noAmounts       bool
}

var (
	greeting    = regexp.MustCompile(`(?im)^\s*(hello|hi|hey|greetings|good (morning|afternoon|evening)|to whom)\b|\bdear\b`)
	closing     = regexp.MustCompile(`(?im)\bregards\b|\bsincerely\s*(,|$)|\byours (truly|faithfully)\b|\bbest wishes\b|^\s*(respectfully|cordially)\b.{0,12},|^\s*(thanks|thank you|many thanks|best)\s*[,.!]?\s*$`)
	footerWords = regexp.MustCompile(`(?i)confidentiality notice|privileged and confidential|intended recipient|this e-?mail (and|is|may|contains)\b`)
	// A web address needs no "http": mail programs turn a bare name such as example.com/pay
	// into a link. The last part must be two letters or more, so "5 p.m." and "e.g." pass.
	addresses   = regexp.MustCompile(`(?i)https?:|://|\bwww\.|\S@\S+\.\S|(?:[\p{L}\p{N}-]+\.)+\p{L}{2,}`)
	placeholder = regexp.MustCompile(`\[[^\]]*\]|\{\{|<[^>]*>`)
	amount      = regexp.MustCompile(`(?i)[$€£]\s*\d|\b\d[\d,.]*\s*(dollars|usd)\b`)
	inRegardTo  = regexp.MustCompile(`(?i)\bregards to\b`)
)

func (r textRules) check(text string) error {
	switch {
	case len(text) > maxTextBytes || strings.Count(text, "\n") > 4:
		return invalidAnswer("text is longer than five lines")
	case countSentences(text) > 2:
		return invalidAnswer("text has more than two sentences")
	case strings.ContainsFunc(text, func(c rune) bool { return c != '\n' && !unicode.IsGraphic(c) }):
		return invalidAnswer("text has characters that cannot be printed")
	case greeting.MatchString(text):
		return invalidAnswer("text has a greeting")
	case closing.MatchString(inRegardTo.ReplaceAllString(text, "")):
		return invalidAnswer("text has a closing")
	case r.signOff != "" && containsFold(text, r.signOff):
		return invalidAnswer("text has the firm's sign-off line")
	case footerWords.MatchString(text) || r.hasFooterLine(text):
		return invalidAnswer("text has a footer or disclaimer")
	case addresses.MatchString(plainDots(text)):
		return invalidAnswer("text has a web or email address")
	case placeholder.MatchString(text):
		return invalidAnswer("text has a placeholder")
	case r.noAmounts && amount.MatchString(text):
		return invalidAnswer("text has an amount of money")
	}
	return nil
}

// plainDots writes look-alike characters as the ordinary ones a mail program would read them
// as, so that a full-width "ｅｘａｍｐｌｅ．ｃｏｍ" is checked as example.com.
func plainDots(text string) string {
	return strings.ReplaceAll(norm.NFKC.String(text), "。", ".")
}

func (r textRules) hasFooterLine(text string) bool {
	for line := range strings.Lines(r.footer) {
		// Shorter lines, such as a city, can appear in an honest sentence.
		if line = strings.TrimSpace(line); len(line) >= 12 && containsFold(text, line) {
			return true
		}
	}
	return false
}

func containsFold(text, part string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(strings.TrimSpace(part)))
}

var abbreviations = []string{"mr.", "mrs.", "ms.", "dr.", "no.", "nos.", "st.", "ave.", "esq.", "inc.", "co.", "corp.", "ltd.", "vs.", "v.", "re.", "apt.", "approx.", "jan.", "feb.", "aug.", "sept.", "oct.", "nov.", "dec."}

var initials = regexp.MustCompile(`^([a-z]\.)+$`) // J., a.m., u.s.

// countSentences counts words that end in a full stop, question mark or exclamation mark.
//
// ponytail: a word list, not a language library. An unknown abbreviation counts as an extra
// sentence, which costs a retry and then a person's time. Add it to the list when seen.
func countSentences(text string) int {
	words := strings.Fields(text)
	n := 0
	for i, word := range words {
		word = strings.ToLower(strings.Trim(word, `"'()“”‘’`))
		if i == len(words)-1 {
			return n + 1
		}
		if word == "" || !strings.ContainsRune(".?!", rune(word[len(word)-1])) {
			continue
		}
		if !initials.MatchString(word) && !slices.Contains(abbreviations, word) {
			n++
		}
	}
	return n
}
