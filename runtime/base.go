package runtime

import "bytes"

// MaxInt is the largest value of Go's int, and of Pascal's integer.
// MinInt is the smallest.
const (
	MaxInt = int(^uint(0) >> 1)
	MinInt = -MaxInt - 1
)

// Bits is a set whose ordinals lie in 0..255. Pascal set types are distinct
// named types with this underlying type; operations convert to Bits and back.
type Bits [4]uint64

// Incl returns s with n added. It panics when n is outside 0..255.
func Incl(s Bits, n int) Bits {
	if n < 0 || n > 255 {
		panic("set element out of 0..255")
	}
	s[uint(n)/64] |= 1 << (uint(n) % 64)
	return s
}

// InclRange returns s with every ordinal from lo through hi added. It panics
// when one is outside 0..255. When lo is greater than hi there is none.
func InclRange(s Bits, lo, hi int) Bits {
	if lo <= hi && (lo < 0 || hi > 255) {
		panic("set element out of 0..255")
	}
	return fill(s, lo, hi)
}

// fill sets every ordinal from lo through hi that lies in 0..255.
func fill(s Bits, lo, hi int) Bits {
	if lo < 0 {
		lo = 0
	}
	if hi > 255 {
		hi = 255
	}
	for n := lo; n <= hi; n++ {
		s[uint(n)/64] |= 1 << (uint(n) % 64)
	}
	return s
}

// In reports whether n is a member of s.
func In(n int, s Bits) bool {
	if n < 0 || n > 255 {
		return false
	}
	return s[uint(n)/64]&(1<<(uint(n)%64)) != 0
}

// Div returns a / b, or stops when the result is too large.
func Div(a, b int) int {
	if a == MinInt && b == -1 {
		panic("overflow")
	}
	return a / b
}

// DivZero is the division of n by a constant that is zero.
func DivZero(n int) int { panic("division by zero") }

// InRanges reports whether n is in one of the ranges, whose ends can lie
// outside 0..255.
func InRanges(n int, ranges ...[2]int) bool {
	for _, r := range ranges {
		if n >= r[0] && n <= r[1] {
			return true
		}
	}
	return false
}

// One is the range that has only n.
func One(n int) [2]int { return [2]int{n, n} }

// Union is the set sum.
func Union(a, b Bits) Bits {
	for i := range a {
		a[i] |= b[i]
	}
	return a
}

// Inter is the set intersection.
func Inter(a, b Bits) Bits {
	for i := range a {
		a[i] &= b[i]
	}
	return a
}

// Diff is the set difference a − b.
func Diff(a, b Bits) Bits {
	for i := range a {
		a[i] &^= b[i]
	}
	return a
}

// Subset reports whether every member of a is a member of b.
func Subset(a, b Bits) bool {
	for i := range a {
		if a[i]&^b[i] != 0 {
			return false
		}
	}
	return true
}

// Idx converts an index of a conformant array to a zero-based offset. The
// array is only a pointer, so Go does not test the index itself.
func Idx(i, lo, hi int) int {
	i -= lo
	// An index below lo is negative here, and so a very large uint.
	if uint(i) > uint(hi-lo) {
		panic("index out of range")
	}
	return i
}

// Pack copies len(dst) components from src, starting at the zero-based index start.
// When check is set, a start that does not leave room for every component panics.
// Otherwise a start past the end copies nothing, and a start that runs past the
// end copies only the components that remain.
func Pack[T any](dst, src []T, start int, check bool) {
	if start < 0 || start > len(src) || start+len(dst) > len(src) {
		if check {
			panic("pack")
		}
		if start < 0 || start > len(src) {
			return
		}
	}
	copy(dst, src[start:])
}

// Unpack copies src into dst, starting at the zero-based index start.
// When check is set, a start that does not leave room for every component panics.
func Unpack[T any](src, dst []T, start int, check bool) {
	if start < 0 || start > len(dst) || start+len(src) > len(dst) {
		if check {
			panic("unpack")
		}
		if start < 0 || start > len(dst) {
			return
		}
	}
	copy(dst[start:], src)
}

// And is a and b. A call evaluates both, unlike && in Go.
func And(a, b bool) bool { return a && b }

// Or is a or b. A call evaluates both, unlike || in Go.
func Or(a, b bool) bool { return a || b }

// SetFit returns s, and panics when s contains an ordinal outside lo..hi.
func SetFit(s Bits, lo, hi int) Bits {
	allow := fill(Bits{}, lo, hi)
	for i := range s {
		if s[i]&^allow[i] != 0 {
			panic("set element out of range")
		}
	}
	return s
}

// InRange returns n, and panics when n is outside lo..hi.
func InRange[T ~int | ~int64 | ~uint8](n T, lo, hi int) T {
	if int(n) < lo || int(n) > hi {
		panic("value out of range")
	}
	return n
}

// Step adds dir to n. When check is set, n must lie in lo..hi and the result
// must too. The sum is not formed first, so a result past the ends of int
// is still reported.
func Step(n, lo, hi int, dir int, check bool) int {
	if check && (n < lo || n > hi || (dir > 0 && n >= hi) || (dir < 0 && n <= lo)) {
		panic("ordinal out of range")
	}
	return n + dir
}

// Add returns a+b. When check is set, signed overflow panics.
func Add(a, b int, check bool) int {
	c := a + b
	if check && ((b > 0 && c < a) || (b < 0 && c > a)) {
		panic("overflow")
	}
	return c
}

// Sub returns a-b. When check is set, signed overflow panics.
func Sub(a, b int, check bool) int {
	c := a - b
	if check && ((b < 0 && c < a) || (b > 0 && c > a)) {
		panic("overflow")
	}
	return c
}

// Mul returns a*b. When check is set, signed overflow panics.
func Mul(a, b int, check bool) int {
	if !check || a == 0 || b == 0 {
		return a * b
	}
	if (a == MinInt && b == -1) || (b == MinInt && a == -1) {
		panic("overflow")
	}
	c := a * b
	if c/a != b {
		panic("overflow")
	}
	return c
}

// Mod returns a mod b. A zero or negative divisor panics.
// For a positive divisor the remainder is in 0..b-1, so a negative
// dividend does not keep the sign Go's remainder operator uses.
func Mod(a, b int) int {
	if b <= 0 {
		panic("invalid modulus")
	}
	r := a % b
	if r < 0 {
		r += b
	}
	return r
}

// Real returns x. The result is not a Go constant, so what is calculated with
// it is rounded like the value of a variable.
func Real(x float64) float64 { return x }

// Quo returns a/b. Division by zero panics.
func Quo(a, b float64) float64 {
	if b == 0 {
		panic("division by zero")
	}
	return a / b
}

// AbsInt returns the absolute value of n.
// When check is set, abs of the most negative int panics.
func AbsInt(n int, check bool) int {
	if n < 0 {
		if check && n == MinInt {
			panic("overflow")
		}
		return -n
	}
	return n
}

// SqrInt returns n * n. When check is set, overflow panics.
func SqrInt(n int, check bool) int { return Mul(n, n, check) }

// StrLess reports whether a is lexicographically before b.
// Both slices are Pascal strings of the same length.
func StrLess(a, b []byte) bool {
	return bytes.Compare(a, b) < 0
}

// B2I maps false to 0 and true to 1.
func B2I(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Chr returns the character with ordinal n.
// When check is set, n outside 0..255 panics.
func Chr(n int, check bool) byte {
	if check && (n < 0 || n > 255) {
		panic("chr out of range")
	}
	return byte(n)
}
