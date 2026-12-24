package rules

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"luxora/backend/internal/core"
)

var (
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+'-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`)
	phonePattern = regexp.MustCompile(`\+?\(?\d[\d\s().-]{8,}\d`)
)

// oneLine collapses all whitespace and drops control characters, so a value from an email or
// Clio can never add lines to a task or a greeting.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// words lower-cases s and splits it into words for comparison. Both sides of a comparison go
// through it. A possessive or plural s is dropped ("Seller's", "sellers"), counsel, lawyer and
// atty all become attorney, and a dash, colon or semicolon between words becomes "|".
func words(s string) []string {
	s = strings.ReplaceAll(strings.ToLower(oneLine(s)), "’", "'")
	s = strings.NewReplacer(" - ", " | ", "–", " | ", "—", " | ", ":", " | ", ";", " | ").Replace(" " + s + " ")
	s = strings.ReplaceAll(s, "'s ", " ")
	s = strings.ReplaceAll(s, "'", "")
	var out []string
	for _, w := range strings.FieldsFunc(s, func(r rune) bool {
		return r != '|' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(w) > 3 {
			w = strings.TrimSuffix(w, "s")
		}
		switch w {
		case "esq":
			continue
		case "counsel", "lawyer", "atty":
			w = "attorney"
		}
		out = append(out, w)
	}
	return out
}

// phrase is words without the separators, joined by single spaces.
func phrase(s string) string {
	return strings.Join(slices.DeleteFunc(words(s), func(w string) bool { return w == "|" }), " ")
}

// hasPhrase reports whether text holds p as whole words. Both must come from words or phrase.
func hasPhrase(text, p string) bool {
	return p != "" && strings.Contains(" "+text+" ", " "+p+" ")
}

// sameRole compares two free-text roles without regard to case or spacing.
func sameRole(a, b string) bool {
	a, b = strings.ReplaceAll(phrase(a), " ", ""), strings.ReplaceAll(phrase(b), " ", "")
	return a != "" && a == b
}

// matterField reads the matter field the firm configured under our key. It is "" when the firm
// has not configured that field or the matter has no value.
func matterField(firm core.Firm, matter core.Matter, key string) string {
	name := firm.CustomFieldNames[key]
	if strings.TrimSpace(name) == "" {
		return ""
	}
	value, _ := matter.Field(name)
	return value
}

// addressesIn returns the distinct lower-case email addresses found in the texts, in order.
func addressesIn(texts ...string) []string {
	var out []string
	for _, text := range texts {
		for _, a := range emailPattern.FindAllString(text, -1) {
			if a = strings.ToLower(a); !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

func normalAddress(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// publicDomains are mail services anyone can use. Two people there are not one office.
// ponytail: a hand-kept list. With a provider missing here, a stranger's authenticated message
// in the thread can pass for the person's office and stop a reminder or restart the count,
// and unverified strangers at the firm's own provider send the thread to a person. It never
// proves a message is the firm's, or decides who a reminder goes to, or which matter an email is placed on.
var publicDomains = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "yahoo.com": true, "ymail.com": true, "rocketmail.com": true,
	"outlook.com": true, "hotmail.com": true, "live.com": true, "msn.com": true, "aol.com": true, "aim.com": true,
	"icloud.com": true, "me.com": true, "mac.com": true, "proton.me": true, "protonmail.com": true, "pm.me": true,
	"gmx.com": true, "gmx.net": true, "mail.com": true, "zoho.com": true, "yandex.com": true, "fastmail.com": true,
	"comcast.net": true, "verizon.net": true, "optonline.net": true, "optimum.net": true, "att.net": true,
	"sbcglobal.net": true, "bellsouth.net": true, "cox.net": true, "charter.net": true, "earthlink.net": true,
	"juno.com": true, "qq.com": true, "163.com": true,
}

// sameOffice reports whether the address shares a private mail domain with any of the others.
func sameOffice(address string, others []string) bool {
	domain := core.Address{Email: address}.Domain()
	if domain == "" || publicDomains[domain] {
		return false
	}
	return slices.ContainsFunc(others, func(o string) bool { return core.Address{Email: o}.Domain() == domain })
}
