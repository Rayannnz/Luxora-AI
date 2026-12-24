package rules

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"luxora/backend/internal/core"
)

const (
	maxSentences = 2
	maxLines     = 5
	lineWidth    = 100 // a longer line wraps on screen, so it counts as more than one
)

var (
	greeting = regexp.MustCompile(`(?im)^\s*(?:(?:dear|hi|hello|hey|greetings|good (?:morning|afternoon|evening)|to whom it may concern)\b|counsel\s*,)`)
	// "with regards to" and a last sentence "Thank you." are ordinary text; "Regards," and a
	// line that only says "Thank you," are a sign-off.
	signOff = regexp.MustCompile(`(?im)\b(?:regards|sincerely|respectfully|cordially)\s*(?:,|[.!]?\s*$)|(?:^|[.!?])\s*(?:best(?: wishes)?|yours truly|thanks|thank you|many thanks)\s*(?:,\s*$|,\s*\n)|(?:^|[.!?])\s*best\s*,`)
	// Never the end of a sentence, whatever follows.
	titleWord = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:mr|mrs|ms|dr|no|nos|vs|[a-z])$`)
	// The end of a sentence only when a capital follows.
	abbreviation = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:a\.m|p\.m|e\.g|i\.e|esq|inc|co|corp|ltd|st|ave|dept|approx|etc)$`)
)

// ValidateSentences checks the one or two sentences the AI wrote for an email (PRD FR-12): not
// empty, at most two sentences and five lines, and no greeting or sign-off, because
// ComposeEmail adds those. The error never repeats the text.
func ValidateSentences(text string) error {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return errors.New("rules: the email text is empty")
	}
	lines := 0
	for line := range strings.SplitSeq(text, "\n") {
		lines += max(1, (utf8.RuneCountInString(line)+lineWidth-1)/lineWidth)
	}
	switch {
	case lines > maxLines:
		return errors.New("rules: the email text is longer than five lines")
	case greeting.MatchString(text):
		return errors.New("rules: the email text has its own greeting")
	case signOff.MatchString(text):
		return errors.New("rules: the email text has its own sign-off")
	case countSentences(text) > maxSentences:
		return errors.New("rules: the email text has more than two sentences")
	}
	return nil
}

// countSentences counts strictly: in doubt, for example after "p.m." before a capital, it sees
// two sentences.
func countSentences(text string) int {
	count := 0
	for paragraph := range strings.SplitSeq(text, "\n\n") {
		r := []rune(strings.TrimSpace(paragraph))
		start := 0 // where the current sentence began
		for i := range r {
			if i < start || !strings.ContainsRune(".!?…", r[i]) {
				continue
			}
			next := i + 1
			for next < len(r) && strings.ContainsRune(".!?…\"”’')", r[next]) {
				next++
			}
			spaced := next == len(r) || unicode.IsSpace(r[next])
			for next < len(r) && unicode.IsSpace(r[next]) {
				next++
			}
			capital := next < len(r) && unicode.IsUpper(r[next])
			before := string(r[start:i])
			switch {
			case next == len(r):
			case !spaced && !(capital && i > 0 && unicode.IsLower(r[i-1])): // 10.5, example.com
				continue
			case r[i] == '.' && abbreviation.MatchString(before):
				if !capital {
					continue
				}
			case r[i] == '.' && titleWord.MatchString(before):
				continue
			}
			if strings.ContainsFunc(before, unicode.IsLetter) {
				count++
			}
			start = next
		}
		if start < len(r) && strings.ContainsFunc(string(r[start:]), unicode.IsLetter) {
			count++ // text without a closing mark
		}
	}
	return count
}

// ComposeEmail builds the whole email text (PRD FR-12): the greeting, the sentences, "Regards,",
// the firm's sign-off line, and the firm's footer unchanged. No personal name follows
// "Regards,". salutation comes from Salutation; sentences must pass ValidateSentences.
func ComposeEmail(firm core.Firm, salutation, sentences string) (string, error) {
	if !strings.HasPrefix(salutation, "Dear ") || !strings.HasSuffix(salutation, ",") || oneLine(salutation) != salutation {
		return "", errors.New("rules: the email has no valid greeting")
	}
	if err := ValidateSentences(sentences); err != nil {
		return "", err
	}
	if strings.TrimSpace(firm.SignOffLine) == "" {
		return "", errors.New("rules: the firm has no sign-off line")
	}
	body := salutation + "\n\n" + strings.TrimSpace(strings.ReplaceAll(sentences, "\r\n", "\n")) +
		"\n\nRegards,\n" + strings.TrimSpace(firm.SignOffLine)
	if firm.Footer != "" {
		body += "\n\n" + firm.Footer
	}
	return body, nil
}
