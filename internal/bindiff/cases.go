package bindiff

import (
	"hash/fnv"
	"math/rand/v2"
	"strconv"
	"strings"
)

// Case is one call: a root and its encoded arguments.
type Case struct {
	Function string   `json:"function"`
	Args     []string `json:"args"`
}

// Line is the case in the wire format both programs read.
func (c Case) Line() string { return c.Function + " " + strings.Join(c.Args, " ") }

func boundaries(k Kind) []string {
	switch k {
	case Bool:
		return []string{"0", "1"}
	case Bytes:
		return []string{"-", "0", "255", "0,0", "255,255", "1,2,3,4,5,6,7,8", "49,50,51,52,53,54,55,56,57"}
	}
	w := k.bits()
	max := uint64(1)<<(w-1)<<1 - 1 // 2^w-1 without overflow for w = 64
	half := uint64(1) << (w - 1)
	values := []uint64{0, 1, 2, 3, half - 1, half, half + 1, max - 1, max, 0x5555555555555555 & max, 0xaaaaaaaaaaaaaaaa & max}
	if w > 8 {
		values = append(values, 0xff, 0x100, uint64(1)<<(w/2)-1, uint64(1)<<(w/2))
	}
	if w == 64 {
		values = append(values, 1<<53, 1<<53+1, 1<<32-1, 1<<32)
	}
	out := make([]string, 0, len(values))
	seen := map[uint64]bool{}
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			out = append(out, strconv.FormatUint(v, 10))
		}
	}
	return out
}

func randomValue(k Kind, r *rand.Rand) string {
	switch k {
	case Bool:
		return strconv.Itoa(r.IntN(2))
	case Bytes:
		n := r.IntN(65)
		if n == 0 {
			return "-"
		}
		parts := make([]string, n)
		for i := range parts {
			parts[i] = strconv.Itoa(r.IntN(256))
		}
		return strings.Join(parts, ",")
	}
	w := k.bits()
	mask := uint64(1)<<(w-1)<<1 - 1
	switch r.IntN(4) {
	case 0: // near a power of two
		p := uint64(1) << r.IntN(w)
		return strconv.FormatUint((p+uint64(r.IntN(3))-1)&mask, 10)
	case 1: // few significant bits
		return strconv.FormatUint(r.Uint64()&mask>>r.IntN(w), 10)
	default:
		return strconv.FormatUint(r.Uint64()&mask, 10)
	}
}

func adjacent(value string, k Kind, r *rand.Rand) string {
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil || k.bits() == 0 {
		return value
	}
	mask := uint64(1)<<(k.bits()-1)<<1 - 1
	switch r.IntN(3) {
	case 0:
		return value
	case 1:
		return strconv.FormatUint((n+1)&mask, 10)
	}
	return strconv.FormatUint((n-1)&mask, 10)
}

// Generate returns count cases of f, deterministic in seed: first the
// cross product of each parameter's boundary values (up to count), then
// random values, a quarter of them near powers of two and, for two
// parameters of one type, some equal or adjacent pairs.
func Generate(f Function, count int, seed uint64) []Case {
	h := fnv.New64a()
	h.Write([]byte(f.Lean))
	r := rand.New(rand.NewPCG(seed, h.Sum64()))
	var out []Case
	var product func(i int, args []string)
	product = func(i int, args []string) {
		if len(out) >= count {
			return
		}
		if i == len(f.Params) {
			out = append(out, Case{Function: f.Lean, Args: append([]string(nil), args...)})
			return
		}
		for _, v := range boundaries(f.Params[i]) {
			product(i+1, append(args, v))
		}
	}
	product(0, nil)
	for len(out) < count {
		args := make([]string, len(f.Params))
		for i, k := range f.Params {
			if r.IntN(4) == 0 {
				b := boundaries(k)
				args[i] = b[r.IntN(len(b))]
			} else {
				args[i] = randomValue(k, r)
			}
		}
		if len(f.Params) == 2 && f.Params[0] == f.Params[1] && r.IntN(6) == 0 {
			args[1] = adjacent(args[0], f.Params[0], r)
		}
		out = append(out, Case{Function: f.Lean, Args: args})
	}
	return out
}
