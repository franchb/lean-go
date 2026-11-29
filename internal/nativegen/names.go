package nativegen

import (
	"fmt"
	"go/token"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// allocator hands out deterministic, collision-free Go identifiers. The first
// request for a name receives it unchanged; later requests get a numeric suffix.
type allocator map[string]bool

func (a allocator) allocate(preferred string) string {
	name := preferred
	for suffix := 2; a[name]; suffix++ {
		name = fmt.Sprintf("%s%d", preferred, suffix)
	}
	a[name] = true
	return name
}

// ExportedName derives an exported Go identifier from the last component of a
// Lean name. Source text is never inserted verbatim: characters that are not
// letters, digits or underscores become underscores, and names whose first
// letter has no upper case get an X prefix. Initialisms are written in upper
// case, so the Lean field id is the Go field ID and parseUrl is ParseURL.
//
// It is the one rule for every exported name of a native package. A generator
// that names something after the same Lean name (the wire-format adapter)
// calls it and gets the same identifier, unless the package had to add a
// numeric suffix to keep two names apart; the manifest's go_api has the names
// a package actually uses.
func ExportedName(lean string) string {
	lean = lean[strings.LastIndex(lean, ".")+1:]
	var b strings.Builder
	for _, r := range lean {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	name := b.String()
	if name == "" {
		return "X"
	}
	first, width := utf8.DecodeRuneInString(name)
	name = string(unicode.ToUpper(first)) + name[width:]
	first, _ = utf8.DecodeRuneInString(name)
	if !unicode.IsUpper(first) {
		name = "X" + name
	}
	name = withInitialisms(name, false)
	if !token.IsIdentifier(name) || !token.IsExported(name) {
		return "X"
	}
	return name
}

func exportedName(lean string) string { return ExportedName(lean) }

// lowerFirst turns an exported identifier into an unexported one. An
// initialism that starts the name is written in lower case as a whole: IDOf
// becomes idOf and UTF8Len utf8Len.
func lowerFirst(name string) string {
	words := splitWords(name)
	var lower string
	if len(words) > 0 && isInitialism(words, 0) {
		lower = strings.ToLower(words[0]) + strings.Join(words[1:], "")
	} else {
		first, width := utf8.DecodeRuneInString(name)
		lower = string(unicode.ToLower(first)) + name[width:]
	}
	if token.IsExported(lower) || !token.IsIdentifier(lower) {
		return "x" + name
	}
	return lower
}

// Generated function bodies use these local names; package-level unexported
// identifiers must not shadow or be shadowed by them.
var localPattern = regexp.MustCompile(`^([vnj][0-9]+|f[0-9]+_[0-9]+)$`)

const reservedInternal = `break case chan const continue default defer else fallthrough for func go goto if
import interface map package range return select struct switch type var
any bool byte comparable complex64 complex128 error float32 float64 int int8 int16 int32 int64 rune string
uint uint8 uint16 uint32 uint64 uintptr true false iota nil
append cap clear close complex copy delete imag len make max min new panic print println real recover
errors d err state data b i n v ok zero next tag p node`

func newInternalAllocator() allocator {
	a := allocator{}
	for _, name := range strings.Fields(reservedInternal) {
		a[name] = true
	}
	return a
}

func (a allocator) allocateInternal(preferred string) string {
	if localPattern.MatchString(preferred) {
		preferred = "fn" + preferred
	}
	// When preferred is taken and every suffixed form of it matches
	// localPattern (preferred is v, n, j or f<digits>_), no suffix can
	// succeed: use the fn prefix, whose suffixed forms never match. Whenever
	// the search below ended without this, it still returns the same name.
	if a[preferred] && localPattern.MatchString(preferred+"2") {
		preferred = "fn" + preferred
	}
	name := preferred
	for suffix := 2; a[name] || localPattern.MatchString(name); suffix++ {
		name = fmt.Sprintf("%s%d", preferred, suffix)
	}
	a[name] = true
	return name
}
