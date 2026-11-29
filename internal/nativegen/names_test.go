package nativegen

import (
	"go/token"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// allocateWithin runs allocateInternal under a deadline, so that a request
// that never returns fails the test instead of hanging it.
func allocateWithin(t *testing.T, a allocator, preferred string) string {
	t.Helper()
	done := make(chan string, 1)
	go func() { done <- a.allocateInternal(preferred) }()
	select {
	case name := <-done:
		return name
	case <-time.After(10 * time.Second):
		t.Fatalf("allocateInternal(%q) did not return", preferred)
		return ""
	}
}

// Every suffixed form of v, n, j or f0_ matches localPattern, so a request for
// one of them that is already taken must not search the suffixes forever.
func TestAllocateInternalTerminates(t *testing.T) {
	a := newInternalAllocator()
	for _, c := range []struct{ preferred, want string }{
		{"v", "fnv"}, {"n", "fnn"}, {"j", "j"}, {"j", "fnj"}, {"f0_", "f0_"}, {"f0_", "fnf0_"},
		{"v", "fnv2"}, {"fnv", "fnv3"}, {"f12_", "f12_"}, {"f12_", "fnf12_"},
	} {
		if got := allocateWithin(t, a, c.preferred); got != c.want {
			t.Errorf("allocateInternal(%q) = %q, want %q", c.preferred, got, c.want)
		}
	}
}

// For arbitrary requests the allocator returns a fresh Go identifier that is
// neither reserved nor shaped like a local of a generated body.
func TestAllocateInternalProperty(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	pieces := []string{"v", "n", "j", "f", "fn", "0", "1", "2", "_", "len", "d", "x", "err", "state"}
	for range 200 {
		a := newInternalAllocator()
		reserved := map[string]bool{}
		for name := range a {
			reserved[name] = true
		}
		seen := map[string]bool{}
		for range 40 {
			var b strings.Builder
			for k := r.Intn(4) + 1; k > 0; k-- {
				b.WriteString(pieces[r.Intn(len(pieces))])
			}
			preferred := b.String()
			if !token.IsIdentifier(preferred) {
				continue
			}
			name := allocateWithin(t, a, preferred)
			if !token.IsIdentifier(name) || reserved[name] || localPattern.MatchString(name) || seen[name] {
				t.Fatalf("allocateInternal(%q) = %q", preferred, name)
			}
			seen[name] = true
		}
	}
}
