package runtime

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestStrLess(t *testing.T) {
	if !StrLess([]byte("abxd"), []byte("abyd")) {
		t.Fatal("abxd < abyd")
	}
	if StrLess([]byte("abyd"), []byte("abxd")) || StrLess([]byte("abyd"), []byte("abyd")) {
		t.Fatal("order")
	}
}

func TestBundleParts(t *testing.T) {
	prog := "package main\nfunc main() {}\n"
	text, err := Bundle(prog, PartText)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "encoding/gob") || strings.Contains(text, "\"math\"") {
		t.Fatal("text runtime includes an unused import")
	}
	if !strings.Contains(text, "func rtOutput()") || !strings.Contains(text, "func rtCleanup()") {
		t.Fatal("text runtime is incomplete")
	}
	files, err := Bundle(prog, PartFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files, "encoding/binary") || strings.Contains(files, "\"math\"") || strings.Contains(files, "encoding/gob") {
		t.Fatal("typed-file runtime has the wrong imports")
	}
	real, err := Bundle(prog, PartReal)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(real, "\"math\"") || strings.Contains(real, "rtCleanup") || strings.Contains(real, "encoding/binary") {
		t.Fatal("real runtime has the wrong imports")
	}
}

func TestWriteWidths(t *testing.T) {
	var b bytes.Buffer
	w := Text{out: &b}
	w.WriteInt(1, -1)
	w.WriteBool(true, -1)
	w.WriteBool(false, -1)
	w.WriteChar('X', -1)
	w.WriteStr("Hello", -1)
	w.WriteChar('X', 0)
	w.Ln()
	got := b.String()
	want := "          1 TRUEFALSEXHello\n"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestWriteRealWidth(t *testing.T) {
	cases := []struct {
		x     float64
		width int
		frac  int
		want  string
	}{
		{1.2345678901234567, -1, -1, " 1.2345678901234567E+000"},
		{1.554, 15, -1, " 1.5540000E+000"},
		{1.2345678901234567, 8, -1, " 1.2E+000"},
		{1.2345678901234567, 1, -1, " 1.2E+000"},
		{1.2345678901234567, 10, -1, " 1.23E+000"},
		{-5.565, 15, -1, "-5.5650000E+000"},
		{9.99, 7, -1, " 1.0E+001"},
		{1.5e100, 12, -1, " 1.5000E+100"},
		{1.5e-100, 8, -1, " 1.5E-100"},
		{9.96e99, 10, -1, " 9.96E+099"},
		{9.996e99, 10, -1, " 1.00E+100"},
		{5e-324, 9, -1, " 4.9E-324"},
		{0, 12, -1, " 0.0000E+000"},
		{2, 40, -1, " 2.00000000000000000000000000000000E+000"},
		{0.1, 29, -1, " 1.000000000000000055511E-001"},
		{1.25, 1, 2, "1.25"},
	}
	for _, tc := range cases {
		var b bytes.Buffer
		w := Text{out: &b}
		w.WriteReal(tc.x, tc.width, tc.frac)
		if b.String() != tc.want {
			t.Errorf("WriteReal(%v, %d, %d) = %q want %q", tc.x, tc.width, tc.frac, b.String(), tc.want)
		}
	}
}

func TestLineFlush(t *testing.T) {
	var b bytes.Buffer
	w := Text{out: bufio.NewWriter(&b)}
	w.WriteStr("hi", -1)
	if b.Len() != 0 {
		t.Fatalf("visible before newline: %q", b.String())
	}
	w.Ln()
	if b.String() != "hi\n" {
		t.Fatalf("after newline %q", b.String())
	}
	w.WriteChar('z', -1)
	w.Flush()
	if b.String() != "hi\nz" {
		t.Fatalf("after flush %q", b.String())
	}
}

func TestReadCharBuffer(t *testing.T) {
	defer Cleanup()
	f := textFrom("4.0")
	if c := f.ReadChar(); c != '4' || *f.Cur() != '.' {
		t.Fatalf("after 4: char %q buffer %q", c, *f.Cur())
	}
	if c := f.ReadChar(); c != '.' || *f.Cur() != '0' {
		t.Fatalf("after dot: char %q buffer %q", c, *f.Cur())
	}
	lines := textFrom("a\nb")
	if c := lines.ReadChar(); c != 'a' || *lines.Cur() != ' ' || !lines.Eoln() {
		t.Fatalf("after a: char %q buffer %q eoln %v", c, *lines.Cur(), lines.Eoln())
	}
	if c := lines.ReadChar(); c != ' ' || *lines.Cur() != 'b' || lines.Eoln() {
		t.Fatalf("after end of line: char %q buffer %q eoln %v", c, *lines.Cur(), lines.Eoln())
	}
}

func TestReadChunk(t *testing.T) {
	defer Cleanup()
	f := textFrom("A")
	if c := f.ReadChar(); c != 'A' {
		t.Fatalf("char %q", c)
	}
	g := textFrom("abcdef")
	var b strings.Builder
	for !g.Eof() {
		if g.Eoln() {
			g.ReadChar()
			continue
		}
		b.WriteByte(g.ReadChar())
	}
	if b.String() != "abcdef" {
		t.Fatalf("%q", b.String())
	}
}

func textFrom(s string) Text {
	f, err := os.CreateTemp("", "gopas-test")
	if err != nil {
		panic(err)
	}
	if _, err := f.WriteString(s); err != nil {
		panic(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		panic(err)
	}
	st := &store{f: f, own: true, tmp: true}
	remember(st)
	return Text{store: st, br: bufio.NewReader(f)}
}

func TestTextFile(t *testing.T) {
	defer Cleanup()
	var f Text
	f.Rewrite()
	f.WriteInt(42, -1)
	f.Ln()
	f.Reset()
	if f.Eoln() {
		t.Fatal("eoln at the first digit")
	}
	var n int
	got := 0
	for !f.Eoln() {
		c := f.ReadChar()
		got++
		if c != ' ' && (c < '0' || c > '9') {
			t.Fatalf("char %q", c)
		}
	}
	if got != 11 {
		t.Fatalf("line length %d", got)
	}
	f.Reset()
	if n = int(f.ReadInt()); n != 42 {
		t.Fatalf("read %d", n)
	}
}

func TestTextPut(t *testing.T) {
	defer Cleanup()
	var f Text
	f.Rewrite()
	*f.Cur() = 'G'
	f.Put()
	*f.Cur() = 'H'
	f.Put()
	f.Reset()
	if c := f.ReadChar(); c != 'G' {
		t.Fatalf("first %q", c)
	}
	if c := f.ReadChar(); c != 'H' {
		t.Fatalf("second %q", c)
	}
	f.Reset()
	defer func() {
		if recover() == nil {
			t.Fatal("put when not eof did not stop")
		}
	}()
	f.Put()
}

// A file without write permission can be read. A rewrite of it stops.
func TestReadOnlyFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write to every file")
	}
	defer Cleanup()
	dir := t.TempDir()
	text, nums := filepath.Join(dir, "text"), filepath.Join(dir, "nums")
	if err := os.WriteFile(text, []byte("ab\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	var w File[int]
	w.Bind(nums)
	w.Rewrite()
	w.Write(42)
	Cleanup()
	if err := os.Chmod(nums, 0o444); err != nil {
		t.Fatal(err)
	}
	var f Text
	f.Bind(text)
	var g File[int]
	g.Bind(nums)
	for i := 0; i < 2; i++ {
		f.Reset()
		g.Reset()
		if c, n := *f.Cur(), g.Read(); c != 'a' || n != 42 {
			t.Fatalf("got %q and %d", c, n)
		}
	}
	for name, fn := range map[string]func(){
		"text":  f.Rewrite,
		"typed": g.Rewrite,
	} {
		func() {
			defer func() {
				if s, _ := recover().(string); !strings.Contains(s, "read-only") {
					t.Errorf("%s: got %q", name, s)
				}
			}()
			fn()
		}()
	}
}

// Only rewrite opens a file for writing. Any other write stops and leaves the
// file as it was: ISO 7185, 6.6.5.2.
func TestWriteWithoutRewrite(t *testing.T) {
	defer Cleanup()
	name := filepath.Join(t.TempDir(), "file")
	for _, reset := range []bool{false, true} {
		if err := os.WriteFile(name, []byte("ab\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var f Text
		var g File[byte]
		f.Bind(name)
		g.Bind(name)
		if reset {
			f.Reset()
			for g.Reset(); !g.Eof(); {
				g.Get()
			}
		}
		for kind, write := range map[string]func(){
			"text":  func() { f.WriteStr("x", -1) },
			"typed": func() { g.Write('x') },
		} {
			func() {
				defer func() {
					if recover() == nil {
						t.Errorf("%s, reset %t: the write did not stop", kind, reset)
					}
				}()
				write()
			}()
		}
		Cleanup()
		if b, _ := os.ReadFile(name); string(b) != "ab\n" {
			t.Errorf("reset %t: the file is now %q", reset, b)
		}
	}
}

// Every selection of parts is a correct Go program. A name that is not renamed
// everywhere, or one of another package that is, would be undefined.
func TestBundleTypes(t *testing.T) {
	imp := importer.Default()
	seen := map[string]bool{}
	for part := PartStop; part < PartStop<<1; part++ {
		src, err := Bundle("package main\n\nfunc main() {\n\tdefer rtStop()\n}\n", part)
		if err != nil {
			t.Fatal(err)
		}
		if seen[src] {
			continue
		}
		seen[src] = true
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "main.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (&types.Config{Importer: imp}).Check("main", fset, []*ast.File{f}, nil); err != nil {
			t.Errorf("parts %b: %v", part, err)
		}
	}
}

// ISO 7185, 6.9.3.4: half a unit of the last digit is added, the rest is cut
// off, and a minus sign needs a digit other than 0.
func TestWriteRealRounding(t *testing.T) {
	zero := 0.0
	for _, tc := range []struct {
		x           float64
		width, frac int
		want        string
	}{
		{0.125, 6, 2, "  0.13"}, {-0.125, 6, 2, " -0.13"}, {0.375, 6, 2, "  0.38"}, {0.25, 1, 1, "0.3"},
		{0.5, 1, 1, "0.5"}, {9.5, 1, 1, "9.5"}, {99.96875, 1, 4, "99.9688"}, {0.15, 1, 1, "0.1"}, {1.005, 1, 2, "1.00"},
		{-zero, 6, 2, "  0.00"}, {zero * -1, 1, 1, "0.0"}, {-0.001, 6, 2, "  0.00"}, {-0.005, 6, 2, " -0.01"}, {-0.0078125, 1, 6, "-0.007813"},
		{1.25, 8, -1, " 1.3E+000"}, {-1.25, 8, -1, "-1.3E+000"}, {9.75, 8, -1, " 9.8E+000"}, {1250, 8, -1, " 1.3E+003"},
		{99.5, 8, -1, " 1.0E+002"}, {0 * -1.0, 8, -1, " 0.0E+000"}, {-zero, 8, -1, " 0.0E+000"}, {1.5, 1, 1, "1.5"},
		// 2 to the power of -21 lies in the middle at its last digit.
		{0x1p-21, 1, 20, "0.00000047683715820313"}, {0x1p-21, 21, -1, " 4.7683715820313E-007"},
	} {
		x := tc.x
		if x == 0 {
			x = -zero
		}
		var b strings.Builder
		w := Text{out: &b}
		w.WriteReal(x, tc.width, tc.frac)
		if b.String() != tc.want {
			t.Errorf("WriteReal(%v, %d, %d) = %q want %q", x, tc.width, tc.frac, b.String(), tc.want)
		}
	}
	for x, want := range map[float64]string{math.Inf(1): "+Inf", math.Inf(-1): "-Inf"} {
		var b strings.Builder
		w := Text{out: &b}
		w.WriteReal(x, 1, 2)
		if b.String() != want {
			t.Errorf("got %q want %q", b.String(), want)
		}
	}
}

// int32 is the integer type of a 32-bit machine.
func TestReadIntegerTooLarge(t *testing.T) {
	name := filepath.Join(t.TempDir(), "f")
	var w File[int64]
	w.Bind(name)
	w.Rewrite()
	w.Write(-1 << 31)
	w.Write(1<<32 + 7)
	w.Close()
	var r File[int32]
	r.Bind(name)
	r.Reset()
	defer r.Close()
	if r.Buf != -1<<31 {
		t.Errorf("got %d", r.Buf)
	}
	defer func() {
		if v := recover(); v != "4294967303 in the file is too large for an integer" {
			t.Errorf("got %v", v)
		}
	}()
	r.Get()
	t.Errorf("read %d", r.Buf)
}

func TestTextLines(t *testing.T) {
	defer Cleanup()
	var f Text
	f.Rewrite()
	f.WriteStr("how now", -1)
	f.Ln()
	f.WriteStr("brown cow", -1)
	f.Ln()
	f.Reset()
	var b strings.Builder
	for !f.Eof() {
		if f.Eoln() {
			b.WriteString("<eoln>")
		}
		b.WriteByte(f.ReadChar())
	}
	if b.String() != "how now<eoln> brown cow<eoln> " {
		t.Fatalf("%q", b.String())
	}
}

func TestInputEnds(t *testing.T) {
	defer Cleanup()
	f := textFrom("Test line 1\n4567\n-1.5e-10\n")
	var b strings.Builder
	for !f.Eoln() {
		b.WriteByte(f.ReadChar())
	}
	f.ReadLn()
	if b.String() != "Test line 1" {
		t.Fatalf("line %q", b.String())
	}
	if n := f.ReadInt(); n != 4567 {
		t.Fatalf("int %d", n)
	}
	f.ReadLn()
	if x := f.ReadReal(); x != -1.5e-10 {
		t.Fatalf("real %g", x)
	}
	f.ReadLn()
	if !f.Eof() {
		t.Fatal("expected end of file")
	}
	empty := textFrom("")
	if !empty.Eoln() || !empty.Eof() {
		t.Fatal("empty input should end the read loop")
	}
}

func TestMod(t *testing.T) {
	if got := Mod(7, 5); got != 2 {
		t.Fatalf("7 mod 5 = %d", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("mod by a negative divisor did not stop")
		}
	}()
	Mod(1, -1)
}

func TestStepBounds(t *testing.T) {
	if got := Step(1, -MaxInt, MaxInt, 1, true); got != 2 {
		t.Fatalf("succ(1) = %d", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("succ(maxint) did not stop")
		}
	}()
	Step(MaxInt, -MaxInt, MaxInt, 1, true)
}

func TestStepBelow(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("pred(-maxint) did not stop")
		}
	}()
	Step(-MaxInt, -MaxInt, MaxInt, -1, true)
}

func TestSetFit(t *testing.T) {
	ok := Incl(Incl(Bits{}, 1), 2)
	SetFit(ok, 1, 5)
	defer func() {
		if recover() == nil {
			t.Fatal("element 6 did not stop")
		}
	}()
	SetFit(Incl(ok, 6), 1, 5)
}

// A character that cannot continue the number stays in the file.
func TestReadRealEnd(t *testing.T) {
	for in, want := range map[string]string{
		"1.x": "1 .", "2e\n": "2 e", "3e+\n": "3 e", "4E-x": "4 E", "5.": "5 .", "6e": "6 e",
		"7.5.1": "7.5 .", "8.5e2e3": "850 e", "9e-1-": "0.9 -", "-1.5E+1x": "-15 x", ".5 ": "0.5  ",
	} {
		var f Text
		f.br = bufio.NewReader(strings.NewReader(in))
		x := f.ReadReal()
		if got := fmt.Sprintf("%v %c", x, f.ReadChar()); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// The integers reach from -maxint - 1 to maxint. On a 64-bit machine a real
// cannot hold maxint, which becomes 1 more.
func TestTruncLimits(t *testing.T) {
	min := float64(-MaxInt - 1)
	ok := []float64{min, min + 0.4, -1.5, 0}
	bad := []float64{-min, min * 1.001, math.Inf(1), math.Inf(-1), math.NaN()}
	if strconv.IntSize == 32 {
		ok = append(ok, min-0.4, -min-0.6)
		bad = append(bad, min-1, -min+0.1)
	}
	for _, x := range ok {
		if got, want := Trunc(x), math.Trunc(x); float64(got) != want {
			t.Errorf("trunc(%v) is %d", x, got)
		}
		if got, want := Round(x), math.Round(x); float64(got) != want {
			t.Errorf("round(%v) is %d", x, got)
		}
	}
	for _, x := range bad {
		for name, fn := range map[string]func(float64) int{"trunc": Trunc, "round": Round} {
			func() {
				defer func() {
					if s, _ := recover().(string); !strings.Contains(s, "too large") {
						t.Errorf("%s(%v) did not stop", name, x)
					}
				}()
				fn(x)
			}()
		}
	}
}

// A goto out of a routine closes the files of that routine. If one cannot be
// written, the program stops and does not go on at the label.
func TestJumpKeepsError(t *testing.T) {
	bad := errors.New("no space left on device")
	for _, fail := range []bool{false, true} {
		var got any
		pc := 0
		func() {
			defer func() { got = recover() }()
			defer Land(&pc)
			defer func() {
				if fail {
					panic(bad)
				}
			}()
			Jump(&pc, 1)
		}()
		if want := map[bool]any{true: bad}[fail]; got != want || JumpTarget != nil {
			t.Errorf("fail %t: got %v, want %v", fail, got, want)
		}
	}
}

func TestPackCheck(t *testing.T) {
	src, dst := []int{1, 2, 3, 4}, []int{0, 0}
	Pack(dst, src, 2)
	Unpack(dst, src, 0)
	if fmt.Sprint(dst, src) != "[3 4] [3 4 3 4]" {
		t.Fatalf("got %v %v", dst, src)
	}
	for _, start := range []int{-1, 3, 5} {
		for name, fn := range map[string]func(){
			"pack":   func() { Pack(dst, src, start) },
			"unpack": func() { Unpack(dst, src, start) },
		} {
			func() {
				defer func() {
					if recover() == nil {
						t.Errorf("%s at %d did not stop", name, start)
					}
				}()
				fn()
			}()
		}
	}
}

func TestFileRoundTrip(t *testing.T) {
	defer Cleanup()
	var f File[int]
	f.Rewrite()
	for _, n := range []int{1, 2, 3} {
		f.Write(n)
	}
	f.Reset()
	var got []int
	for !f.Eof() {
		got = append(got, f.Read())
	}
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("%v", got)
	}
}

func TestFileRecord(t *testing.T) {
	defer Cleanup()
	type rec struct {
		n int
		b bool
	}
	var f File[rec]
	f.Rewrite()
	f.Write(rec{n: 7, b: true})
	f.Write(rec{n: 8, b: false})
	f.Reset()
	first := f.Read()
	second := f.Read()
	if first.n != 7 || !first.b || second.n != 8 || second.b || !f.Eof() {
		t.Fatalf("%+v %+v eof %v", first, second, f.Eof())
	}
}

func TestReadNumbers(t *testing.T) {
	big := strconv.Itoa(MaxInt)
	for _, c := range []struct {
		in, want string
		real     bool
	}{
		{in: "  -5\n", want: "-5"},
		{in: "\n\t+12abc", want: "12"},
		{in: "3.7", want: "3"},
		{in: big, want: big},
		{in: "-" + big, want: "-" + big},
		{in: "x\n", want: `read: "x" is not an integer`},
		{in: "+ 5", want: `read: "+" is not an integer`},
		{in: "-x1 2", want: `read: "-x1" is not an integer`},
		{in: " \n", want: "read: end of file, but an integer is expected"},
		{in: strconv.Itoa(-MaxInt-1) + " ", want: strconv.Itoa(-MaxInt - 1)},
		{in: strconv.Itoa(-MaxInt - 1)[1:], want: "read: " + strconv.Itoa(-MaxInt - 1)[1:] + " is too large for an integer"},
		{in: strconv.Itoa(-MaxInt-1) + "0", want: "read: " + strconv.Itoa(-MaxInt-1) + "0 is too large for an integer"},
		{in: "-0", want: "0"},
		{in: big + "0", want: "read: " + big + "0 is too large for an integer"},
		{in: "-1e+3", want: "-1000", real: true},
		{in: ".5", want: "0.5", real: true},
		{in: "1.\n", want: "1", real: true},
		{in: "1.5.2", want: "1.5", real: true},
		{in: "1e-999", want: "0", real: true},
		{in: ".\n", want: `read: "." is not a real`, real: true},
		{in: "1e999", want: "read: 1e999 is too large for a real", real: true},
		{in: "", want: "read: end of file, but a real is expected", real: true},
	} {
		f := Text{br: bufio.NewReader(strings.NewReader(c.in))}
		got := func() (s string) {
			defer func() {
				if r := recover(); r != nil {
					s = fmt.Sprint(r)
				}
			}()
			if c.real {
				return fmt.Sprint(f.ReadReal())
			}
			return strconv.Itoa(f.ReadInt())
		}()
		if got != c.want {
			t.Errorf("%q: got %s, want %s", c.in, got, c.want)
		}
	}
}
