package nativegen

import (
	"strings"
	"unicode"
)

// initialisms are the words Go style writes in one case: "ID" and "URL" in an
// exported name, never "Id" or "Url"
// (https://go.dev/wiki/CodeReviewComments#initialisms). The list is the union
// of the two lists Go linters ship: commonInitialisms of golint
// (golang.org/x/lint, lint.go) and the default of staticcheck's "initialisms"
// option, which check ST1003 uses. golint contributes LHS and RHS; staticcheck
// contributes AMQP, DB, GID, RTP, SIP and TS; the other 36 are in both.
var initialisms = func() map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(`ACL AMQP API ASCII CPU CSS DB DNS EOF GID GUID HTML HTTP HTTPS ID IP JSON
		LHS QPS RAM RHS RPC RTP SIP SLA SMTP SQL SSH TCP TLS TS TTL UDP UI UID UUID URI URL UTF8 VM XML XMPP XSRF XSS`) {
		set[word] = true
	}
	return set
}()

// splitWords cuts an identifier into words. Underscores and digits form words
// of their own. A run of letters is cut before an upper-case letter that
// follows a lower-case one ("srcPort": "src", "Port") and before the last
// upper-case letter of a run that a lower-case letter follows ("XMLHttp":
// "XML", "Http"). Joining the words gives the identifier back.
func splitWords(name string) []string {
	const (
		underscore = iota
		digit
		letter
	)
	class := func(r rune) int {
		switch {
		case r == '_':
			return underscore
		case unicode.IsDigit(r):
			return digit
		}
		return letter
	}
	runes := []rune(name)
	var words []string
	start := 0
	for i := 1; i <= len(runes); i++ {
		if i < len(runes) {
			a, b := runes[i-1], runes[i]
			cut := class(a) != class(b)
			if !cut && class(a) == letter && unicode.IsUpper(b) {
				cut = unicode.IsLower(a) || unicode.IsUpper(a) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
			}
			if !cut {
				continue
			}
		}
		words = append(words, string(runes[start:i]))
		start = i
	}
	return words
}

// isInitialism reports whether words[i] is an initialism, alone ("Id") or
// with the digits that follow it ("Utf" before "8").
func isInitialism(words []string, i int) bool {
	upper := strings.ToUpper(words[i])
	return initialisms[upper] || i+1 < len(words) && initialisms[upper+words[i+1]]
}

// withInitialisms writes every initialism among the words of name in upper
// case: UserId becomes UserID, ParseUrl ParseURL and Utf8Len UTF8Len. Nothing
// else changes. With keepFirst the first word is left as it is, which suits a
// name that is not exported: Go writes an initialism that starts one in lower
// case (urlOf), so a lower-case first word is already right.
func withInitialisms(name string, keepFirst bool) string {
	words := splitWords(name)
	for i := range words {
		if i == 0 && keepFirst {
			continue
		}
		if isInitialism(words, i) {
			words[i] = strings.ToUpper(words[i])
		}
	}
	return strings.Join(words, "")
}
