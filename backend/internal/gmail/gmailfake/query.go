package gmailfake

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A term is an optional minus, an optional operator, and a word or a quoted phrase.
var term = regexp.MustCompile(`(-?)(?:([A-Za-z0-9_]+):)?("[^"]*"|[^\s"]+)`)

// parseQuery reads a Gmail search. All its terms must match the same message.
func parseQuery(query string) (func(*message) bool, error) {
	if strings.ContainsAny(query, "(){}") || slices.Contains(strings.Fields(query), "OR") {
		return nil, badRequest("the stand-in does not know OR or groups")
	}
	if strings.Count(query, `"`)%2 != 0 {
		return nil, badRequest("a quoted phrase is not closed")
	}
	var terms []func(*message) bool
	for _, part := range term.FindAllStringSubmatch(query, -1) {
		value := strings.ToLower(strings.Trim(part[3], `"`))
		match, err := parseTerm(strings.ToLower(part[2]), value)
		if err != nil {
			return nil, err
		}
		negated := part[1] == "-"
		terms = append(terms, func(m *message) bool { return match(m) != negated })
	}
	return func(m *message) bool {
		for _, match := range terms {
			if !match(m) {
				return false
			}
		}
		return true
	}, nil
}

func parseTerm(operator, value string) (func(*message) bool, error) {
	inHeaders := func(names ...string) func(*message) bool {
		return func(m *message) bool {
			for _, name := range names {
				if strings.Contains(strings.ToLower(m.header(name)), value) {
					return true
				}
			}
			return false
		}
	}
	switch operator {
	case "":
		headers := inHeaders("Subject", "From", "To", "Cc")
		return func(m *message) bool { return headers(m) || strings.Contains(strings.ToLower(m.text), value) }, nil
	case "from":
		return inHeaders("From"), nil
	case "to":
		return inHeaders("To", "Cc"), nil
	case "subject":
		return inHeaders("Subject"), nil
	case "rfc822msgid":
		return func(m *message) bool {
			return strings.Trim(strings.ToLower(m.header("Message-ID")), "<>") == strings.Trim(value, "<>")
		}, nil
	case "in":
		if value == "anywhere" {
			return func(*message) bool { return true }, nil
		}
		label := strings.TrimSuffix(strings.ToUpper(value), "S") // Gmail takes in:draft and in:drafts
		if !slices.Contains(systemLabels, label) {
			return nil, badRequest("the stand-in does not know this place")
		}
		return func(m *message) bool { return m.has(label) }, nil
	case "is":
		label := strings.ToUpper(value)
		if !slices.Contains([]string{"UNREAD", "STARRED", "IMPORTANT"}, label) {
			return nil, badRequest("the stand-in knows is:unread, is:starred and is:important")
		}
		return func(m *message) bool { return m.has(label) }, nil
	case "after", "before":
		seconds, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, badRequest("the stand-in takes only a Unix time in after: and before:")
		}
		if operator == "after" {
			return func(m *message) bool { return m.date.Unix() >= seconds }, nil
		}
		return func(m *message) bool { return m.date.Unix() < seconds }, nil
	}
	return nil, badRequest("the stand-in does not know the search operator " + operator)
}
