package nativegen

import (
	"slices"
	"strings"
	"testing"
)

// The two published lists the set is the union of, copied from their sources:
// golang.org/x/lint lint.go (commonInitialisms) and the default of
// staticcheck's "initialisms" option.
const (
	golintInitialisms = `ACL API ASCII CPU CSS DNS EOF GUID HTML HTTP HTTPS ID IP JSON LHS QPS RAM RHS RPC SLA SMTP SQL
		SSH TCP TLS TTL UDP UI UID UUID URI URL UTF8 VM XML XMPP XSRF XSS`
	staticcheckInitialisms = `ACL API ASCII CPU CSS DNS EOF GUID HTML HTTP HTTPS ID IP JSON QPS RAM RPC SLA SMTP SQL SSH
		TCP TLS TTL UDP UI GID UID UUID URI URL UTF8 VM XML XMPP XSRF XSS SIP RTP AMQP DB TS`
)

func TestInitialismsAreTheUnionOfTheLinterLists(t *testing.T) {
	want := map[string]bool{}
	for _, list := range []string{golintInitialisms, staticcheckInitialisms} {
		for _, word := range strings.Fields(list) {
			want[word] = true
		}
	}
	if len(strings.Fields(golintInitialisms)) != 38 || len(strings.Fields(staticcheckInitialisms)) != 42 || len(want) != 44 {
		t.Fatalf("list sizes %d, %d, union %d", len(strings.Fields(golintInitialisms)), len(strings.Fields(staticcheckInitialisms)), len(want))
	}
	if len(initialisms) != len(want) {
		t.Fatalf("%d initialisms, want %d", len(initialisms), len(want))
	}
	for word := range want {
		if !initialisms[word] {
			t.Errorf("%s is missing", word)
		}
	}
}

func TestSplitWords(t *testing.T) {
	for name, want := range map[string]string{
		"":               "",
		"x":              "x",
		"Id":             "Id",
		"ID":             "ID",
		"IDs":            "I Ds",
		"srcPort":        "src Port",
		"SrcPort":        "Src Port",
		"Qdcount":        "Qdcount",
		"XMLHttpRequest": "XML Http Request",
		"HTTPServer":     "HTTP Server",
		"HTTPSPort":      "HTTPS Port",
		"B10":            "B 10",
		"Utf8Len":        "Utf 8 Len",
		"user_id":        "user _ id",
		"a__b":           "a __ b",
		"_x":             "_ x",
		"x_":             "x _",
		"Id2name":        "Id 2 name",
		"ΑβΓδ":           "Αβ Γδ",
		"x١y":            "x ١ y",
	} {
		words := splitWords(name)
		if got := strings.Join(words, " "); got != want {
			t.Errorf("splitWords(%q) = %q, want %q", name, got, want)
		}
		if strings.Join(words, "") != name {
			t.Errorf("splitWords(%q) does not join back: %q", name, words)
		}
		if slices.Contains(words, "") {
			t.Errorf("splitWords(%q) has an empty word: %q", name, words)
		}
	}
}

func TestWithInitialisms(t *testing.T) {
	for _, c := range []struct{ name, exported, kept string }{
		{"Id", "ID", "Id"},
		{"id", "ID", "id"},
		{"ID", "ID", "ID"},
		{"UserId", "UserID", "UserID"},
		{"userId", "userID", "userID"},
		{"ParseUrl", "ParseURL", "ParseURL"},
		{"XMLHttpRequest", "XMLHTTPRequest", "XMLHTTPRequest"},
		{"xmlHttpRequest", "XMLHTTPRequest", "xmlHTTPRequest"},
		{"HttpsPort", "HTTPSPort", "HttpsPort"},
		{"Utf8Len", "UTF8Len", "Utf8Len"},
		{"lenUtf8", "lenUTF8", "lenUTF8"},
		{"Id2", "ID2", "Id2"},
		{"Ip4Addr", "IP4Addr", "Ip4Addr"},
		{"user_id", "user_ID", "user_ID"},
		{"Lhs", "LHS", "Lhs"},
		{"Gid", "GID", "Gid"},
		// Not initialisms: longer words that contain one, plurals, and what
		// neither linter lists.
		{"Idle", "Idle", "Idle"},
		{"Identity", "Identity", "Identity"},
		{"Ids", "Ids", "Ids"},
		{"IDs", "IDs", "IDs"},
		{"Urls", "Urls", "Urls"},
		{"Utf16", "Utf16", "Utf16"},
		{"Crc16", "Crc16", "Crc16"},
		{"Qdcount", "Qdcount", "Qdcount"},
		{"SrcPort", "SrcPort", "SrcPort"},
		{"B10", "B10", "B10"},
		{"", "", ""},
	} {
		if got := withInitialisms(c.name, false); got != c.exported {
			t.Errorf("withInitialisms(%q, false) = %q, want %q", c.name, got, c.exported)
		}
		if got := withInitialisms(c.name, true); got != c.kept {
			t.Errorf("withInitialisms(%q, true) = %q, want %q", c.name, got, c.kept)
		}
		// Applying the rule twice changes nothing more.
		if once := withInitialisms(c.name, false); withInitialisms(once, false) != once {
			t.Errorf("withInitialisms is not idempotent on %q", c.name)
		}
	}
}
