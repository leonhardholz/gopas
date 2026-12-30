package check

import (
	"bufio"
	"context"
	"fmt"
	"go/build"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonhardholz/gopas/runtime"
)

func TestRuntimeImports(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		has     []string
		missing []string
	}{
		{
			name:    "text",
			src:     "program hello(output); begin writeln('Hello') end.",
			missing: []string{`"math"`, `"encoding/gob"`, `"encoding/binary"`, `"unsafe"`},
		},
		{
			name:    "set",
			src:     "program s(output); var a: set of 0..9; begin a := [1]; writeln(1 in a) end.",
			missing: []string{`"math"`, `"encoding/gob"`, `"encoding/binary"`, `"unsafe"`},
		},
		{
			name:    "real",
			src:     "program r(output); begin writeln(sin(0)) end.",
			has:     []string{`"math"`},
			missing: []string{`"encoding/gob"`, `"encoding/binary"`, `"unsafe"`},
		},
		{
			name:    "file",
			src:     "program f(output); var g: file of integer; begin rewrite(g); write(g, 1) end.",
			has:     []string{`"encoding/binary"`, `"unsafe"`},
			missing: []string{`"encoding/gob"`},
		},
	}
	for _, tt := range cases {
		src, errs := Generate(parseSource(t, tt.src), nil)
		if len(errs) > 0 {
			t.Fatalf("%s: %v", tt.name, errs)
		}
		for _, s := range tt.has {
			if !strings.Contains(src, s) {
				t.Errorf("%s: missing %s", tt.name, s)
			}
		}
		for _, s := range tt.missing {
			if strings.Contains(src, s) {
				t.Errorf("%s: includes %s", tt.name, s)
			}
		}
	}
}

func TestDisposeExpr(t *testing.T) {
	src := `
program p(output);
type iptr = ^integer;
var n: iptr;
function frp: iptr;
begin
  frp := n
end;
begin
  dispose(frp)
end.
`
	prog := parseSource(t, src)
	if errs := Check(prog); len(errs) != 0 {
		t.Fatal(errs)
	}
	got, errs := Generate(prog, nil)
	if len(errs) > 0 {
		t.Fatal(errs, got)
	}
	if !strings.Contains(got, "rtDisposed(frp())") {
		t.Fatalf("dispose of an expression missing from\n%s", got)
	}
}

func TestISO7185PAT(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	prog := parseFile(t, filepath.Join(root, "testdata/p5/iso7185pat.pas"))
	src, errs := Generate(prog, nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(src, "rtDisposed(frp())") {
		t.Fatal("dispose(frp) was not translated")
	}
	dir := t.TempDir()
	mod := "module example\n\ngo 1.18\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", filepath.Join(dir, "pat"), ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	inPath := filepath.Join(root, "testdata/p5/iso7185pat.inp")
	in, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	run := exec.CommandContext(ctx, filepath.Join(dir, "pat"))
	run.Stdin = in
	out, err := run.CombinedOutput()
	if err != nil {
		tail := out
		if len(tail) > 2000 {
			tail = tail[len(tail)-2000:]
		}
		t.Fatalf("run: %v\n%s", err, tail)
	}
	raw, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatal(err)
	}
	if msgs := checkPATOutput(string(out), string(raw)); len(msgs) > 0 {
		n := len(msgs)
		if n > 40 {
			msgs = msgs[:40]
		}
		t.Fatalf("%d output mismatches\n%s", n, strings.Join(msgs, "\n"))
	}
}

func TestConformantReadOnly(t *testing.T) {
	src := `program p(output);
type rec = record n: integer end;
var r: array [1..3] of integer;
procedure look(a: array [i..j: integer] of integer);
begin
  writeln(a[i]:1)
end;
procedure poke(var a: array [i..j: integer] of integer);
begin
  a[i] := 9
end;
procedure wrap(a: array [i..j: integer] of integer);
begin
  poke(a)
end;
procedure outer(a: array [i..j: integer] of integer);
  procedure inner;
  begin
    a[i] := 9
  end;
begin
  inner
end;
procedure setf(a: array [i..j: integer] of rec);
begin
  with a[i] do n := 9
end;
begin
  r[1] := 1;
  look(r);
  writeln(r[1]:1);
  wrap(r);
  writeln(r[1]:1);
  outer(r);
  writeln(r[1]:1)
end.
`
	prog := parseSource(t, src)
	out, errs := Generate(prog, nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	const cp = "	a = rtCopy(a, j-i+1)\n"
	if !strings.Contains(out, "func look(a *int, i int, j int) {\n") || strings.Contains(out, "func look(a *int, i int, j int) {\n"+cp) {
		t.Fatal("read-only parameter was copied\n", out)
	}
	for _, name := range []string{"wrap", "outer"} {
		if !strings.Contains(out, "func "+name+"(a *int, i int, j int) {\n"+cp) {
			t.Fatalf("%s was not copied\n%s", name, out)
		}
	}
	if !strings.Contains(out, "func setf(a *rec, i int, j int) {\n"+cp) {
		t.Fatal("with assignment was not treated as a write\n", out)
	}
	if got := runGenerated(t, src); got != "1\n1\n1\n1\n" {
		t.Fatalf("got %q", got)
	}
}

// A conformant value parameter keeps its value, in whatever way the routine
// changes the actual parameter.
func TestConformantValueKept(t *testing.T) {
	src := `program p(input, output);
type t = array [1..2] of integer;
  pt = ^t;
  r = record v: t end;
var x: t; y: r; g: pt; f: file of t;
  z: packed array [1..2] of integer;
procedure later; forward;
procedure set9(var n: integer); begin n := 9 end;
function next: integer; begin x[1] := 9; next := 0 end;
procedure global(a: array [l..h: integer] of integer);
begin x[1] := 9; write(a[1]:2) end;
procedure byvar(a: array [l..h: integer] of integer; var b: array [m..n: integer] of integer);
begin b[1] := 9; write(a[1]:2) end;
procedure pointer(a: array [l..h: integer] of integer);
begin g^[1] := 9; write(a[1]:2) end;
procedure ownpointer(a: array [l..h: integer] of integer; q: pt);
var c: pt;
begin c := q; c^[1] := 9; write(a[1]:2) end;
procedure opened(a: array [l..h: integer] of integer);
begin with y do v[1] := 9; write(a[1]:2) end;
procedure reads(a: array [l..h: integer] of integer);
begin read(x[1]); write(a[1]:2) end;
procedure unpacks(a: array [l..h: integer] of integer);
begin unpack(z, x, 1); write(a[1]:2) end;
procedure passes(a: array [l..h: integer] of integer);
begin set9(x[1]); write(a[1]:2) end;
procedure calls(a: array [l..h: integer] of integer; procedure q);
begin q; write(a[1]:2) end;
procedure forwards(a: array [l..h: integer] of integer);
begin later; write(a[1]:2) end;
procedure evaluates(a: array [l..h: integer] of integer);
var n: integer;
begin n := next; write(a[1]:2) end;
procedure inner(a: array [l..h: integer] of integer);
  procedure q; begin x[1] := 9 end;
begin q; write(a[1]:2) end;
procedure buffer(a: array [l..h: integer] of integer);
begin get(f); write(a[1]:2) end;
procedure later; begin x[1] := 9 end;
begin
  z[1] := 9; z[2] := 9; new(g);
  x[1] := 1; global(x);
  x[1] := 1; byvar(x, x);
  g^[1] := 1; pointer(g^);
  g^[1] := 1; ownpointer(g^, g);
  y.v[1] := 1; opened(y.v);
  x[1] := 1; reads(x);
  x[1] := 1; unpacks(x);
  x[1] := 1; passes(x);
  x[1] := 1; calls(x, later);
  x[1] := 1; forwards(x);
  x[1] := 1; evaluates(x);
  x[1] := 1; inner(x);
  rewrite(f); f^[1] := 1; put(f); f^[1] := 9; put(f); reset(f);
  buffer(f^)
end.
`
	want := strings.Repeat(" 1", 13)
	if got := runGeneratedInput(t, src, "9\n"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A routine that changes only its own variables does not need a copy.
func TestConformantNoCopy(t *testing.T) {
	src := `program p(output);
type t = array [1..3] of integer;
var x: t;
function double(n: integer): integer; begin double := 2 * n end;
function sum(a: array [l..h: integer] of integer): integer;
var i, s: integer;
  own: t;
  procedure add(n: integer); begin s := s + n end;
begin
  s := 0;
  for i := l to h do begin own[1] := a[i]; add(double(own[1])) end;
  writeln('sum');
  sum := s
end;
begin
  x[1] := 1; x[2] := 2; x[3] := 3;
  writeln(sum(x):1)
end.
`
	out, errs := Generate(parseSource(t, src), nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "func sum(a *int, l int, h int)") || strings.Contains(out, "a = rtCopy(") {
		t.Fatalf("the parameter is copied:\n%s", out)
	}
	if got := runGenerated(t, src); got != "sum\n12\n" {
		t.Fatalf("got %q", got)
	}
}

// A range test is part of its expression. It runs as often as the expression,
// not at all when that is skipped, and it does not repeat or reorder calls.
func TestRangeInExpression(t *testing.T) {
	src := `program p(output);
type digit = 0..9; low = 'a'..'f'; yes = true..true; small = set of 0..3;
  color = (red, green, blue); warm = red..green;
var i, n: integer; w: warm; s: small;
function same(k: digit): integer; begin n := n + 1; same := k end;
function ok(k: digit): boolean; begin n := n + 1; ok := true end;
function one: integer; begin write('a'); one := 1 end;
function two(k: digit): integer; begin write('b'); two := k end;
function code(c: low): integer; begin code := ord(c) end;
function flag(b: yes): boolean; begin flag := b end;
function count(q: small): integer; begin if 3 in q then count := 1 else count := 0 end;
function len(a: packed array [l..h: integer] of char): integer; begin len := h end;
begin
  i := 0;
  while same(i) < 3 do i := i + 1;
  writeln(i:1);
  i := 20;
  if (i < 10) and ok(i) then writeln('no') else writeln('skipped');
  n := 0;
  if same(same(same(1))) > 0 then writeln(n:1);
  i := one + two(one);
  writeln(i:2);
  i := 0;
  while len('abc') > i do i := i + 1;
  writeln(i:1);
  i := 0;
  while count([i]) = 0 do i := i + 1;
  writeln(i:1);
  w := green; s := [1, 2];
  writeln(code('a'):1, flag(true), ord(w):2, 2 in s)
end.
`
	want := "3\nskipped\n3\naab 2\n3\n3\n97 TRUE 1 TRUE\n"
	got, err := runOutput(t, src, &Options{Range: true})
	if err != nil || got != want {
		t.Fatalf("got %q, want %q: %v", got, want, err)
	}
	for _, body := range []string{
		"n := 10; if n > 0 then writeln(same(n))",
		"n := 4; s := [n]",
		"w := succ(green)",
	} {
		i := strings.LastIndex(src, "\nbegin\n")
		if got, err := runOutput(t, src[:i]+"\nbegin "+body+" end.\n", &Options{Range: true}); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("%s: got %q, %v, want a range error", body, got, err)
		}
	}
}

func TestMixedArithmetic(t *testing.T) {
	src := `program p(output);
var i: integer; x: real;
begin
  i := 3; x := 0.5;
  writeln(i + x:4:1, x - i:5:1, i * x:4:1, i / 2:4:1, i > x, x = i)
end.
`
	for _, opt := range []*Options{nil, {Overflow: true}} {
		got, err := runOutput(t, src, opt)
		if err != nil || got != " 3.5 -2.5 1.5 1.5 TRUEFALSE\n" {
			t.Errorf("got %q: %v", got, err)
		}
	}
}

// The names a and b of a program are not hidden by a helper of the generator.
func TestSetAndCompleteNames(t *testing.T) {
	src := `program p(output);
const low = 'a'; two = 2;
type color = (red, green, blue);
var a: integer; b: integer; n: integer; c: char; k: color;
function yes: boolean; begin n := n + 1; yes := true end;
function no: boolean; begin n := n + 1; no := false end;
function next: integer; begin n := n + 1; next := n end;
procedure flags; var a, b: boolean;
begin a := true; b := false; writeln(b and a, b or a, a and b, a or b) end;
begin
  a := 1; b := 3;
  writeln(3 in [b], 2 in [a..b], 4 in [a..b], [b, two] = [2..3]);
  writeln([5..1] = [], [b..a] = [], 0 in [0..255], 255 in [0..255]);
  c := '''';
  writeln(c in ['''', '*'..'/'], 'k' in [low..'z', '0'..'9'], '5' in [low..'z', '0'..'9'], 'K' in [low..'z']);
  k := blue;
  writeln(k in [red, blue], green in [red, blue], true in [false..true], not (1 in [-two + 4]));
  n := 0;
  writeln([next, next..next] = [1..3]);
  flags;
  n := 0;
  if (no and yes) or (yes or no) then writeln(n:1)
end.
`
	want := " TRUE TRUEFALSE TRUE\n TRUE TRUE TRUE TRUE\n TRUE TRUE TRUEFALSE\n TRUEFALSE TRUE TRUE\n TRUE\nFALSE TRUEFALSE TRUE\n4\n"
	got, err := runOutput(t, src, &Options{CompleteBool: true})
	if err != nil || got != want {
		t.Fatalf("got %q, want %q: %v", got, want, err)
	}
}

func TestConstantSet(t *testing.T) {
	src := "program p(output); var c: char; begin c := 'k'; if c in ['a'..'z', '0'..'9'] then writeln('ok') end.\n"
	out, errs := Generate(parseSource(t, src), nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if want := "rtBits{0x3ff000000000000, 0x7fffffe00000000} /* 'a'..'z', '0'..'9' */"; !strings.Contains(out, want) {
		t.Fatalf("no %s in\n%s", want, out)
	}
}

// A name can hide a type in Pascal while the Go code still needs that type.
func TestNamesHideTypes(t *testing.T) {
	src := `program p(output);
type node = record node: integer end;
  link = ^node;
  digits = set of 0..9;
  color = (red, green, blue);
  word = packed array [1..5] of char;
var g: link; s: digits; c: color; w: word; str3: integer;
procedure byvar; var node, link: integer;
begin node := 1; link := 2; new(g); g^.node := node + link; write(g^.node:2) end;
procedure byparam(color: integer; var digits: integer);
begin c := succ(red); s := [color, digits]; digits := 7; write(ord(c):2, color in s) end;
procedure byconst; const digits = 4;
begin s := [digits]; write(digits in s) end;
procedure byroutine;
  function node: integer; begin node := 5 end;
begin new(g); g^.node := node; write(g^.node:2) end;
procedure bystring; var str5, word: integer;
begin str5 := 5; word := 1; w := 'hello'; write(' ', w, str5 + word:2) end;
procedure inner; type str5 = integer; low = 1..3;
  var x: str5; y: low;
  procedure q; var low: integer; begin low := 2; y := low end;
begin x := 4; q; write(x + y:2) end;
function result(integer: color): color; begin result := integer end;
function bound(color: packed array [node..link: integer] of char): integer;
begin c := blue; new(g); bound := link - node + ord(c) end;
begin
  str3 := 8;
  byvar; byparam(3, str3); byconst; byroutine; bystring; inner;
  writeln(ord(result(blue)):2, bound('abc'):2, str3:2)
end.
`
	want := " 3 1 TRUE TRUE 5 hello 6 6 2 4 7\n"
	if got := runGenerated(t, src); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	src = "program p(output); type n = 0..maxint; var g: n;\n" +
		"procedure q; var maxint: integer; begin maxint := 5; g := maxint + 1; writeln(g:1) end; begin q end.\n"
	if got, err := runOutput(t, src, &Options{Range: true}); err != nil || got != "6\n" {
		t.Fatalf("got %q: %v", got, err)
	}
}

// A string constant is a Go variable, which Go requires to be used.
func TestLocalStringConstant(t *testing.T) {
	src := `program p(output);
procedure q;
const never = 'abc'; used = 'defg'; inner = 'hi';
  procedure r; begin write(inner) end;
begin write(used); r end;
begin q; writeln end.
`
	if got := runGenerated(t, src); got != "defghi\n" {
		t.Fatalf("got %q", got)
	}
	out, errs := Generate(parseSource(t, src), nil)
	if len(errs) > 0 || !strings.Contains(out, "_ = never") || strings.Contains(out, "_ = used") {
		t.Fatalf("%v\n%s", errs, out)
	}
}

// A line can end as on Windows. A carriage return alone is a character.
func TestWindowsLineEnd(t *testing.T) {
	src := `program p(input, output);
var n: integer; c: char; f: text;
begin
  while not eoln do begin read(n); write(n:1, ' ') end;
  readln;
  read(n); readln; write(n:1, ' ');
  while not eoln do begin read(c); write(ord(c):1, ' ') end;
  readln;
  rewrite(f); write(f, 'x', chr(13)); writeln(f); reset(f);
  read(f, c); writeln(c, eoln(f), eof)
end.
`
	if got := runGeneratedInput(t, src, "1 2\r\n3\r\na\rb\r\n"); got != "1 2 3 97 13 98 x TRUE TRUE\n" {
		t.Fatalf("got %q", got)
	}
}

// trunc and round stop when the integer does not exist.
func TestTruncTooLarge(t *testing.T) {
	src := "program p(output); var x: real; begin x := -2.5; write(trunc(x):1, round(x):3); x := 1e18; writeln(trunc(x) - round(x):2) end.\n"
	if got := runGenerated(t, src); got != "-2 -3 0\n" {
		t.Fatalf("got %q", got)
	}
	for _, f := range []string{"trunc(1e30)", "round(x)", "trunc(-x)"} {
		src := "program p(output); var x: real; begin x := 9.3e18; writeln(" + f + ") end.\n"
		if got, err := runOutput(t, src, nil); err == nil || !strings.Contains(err.Error(), "is too large for an integer") {
			t.Errorf("%s: got %q, %v", f, got, err)
		}
	}
}

// A member of a set constructor after in can have any value. Elsewhere it is
// limited to what a set can hold.
func TestLargeSetMember(t *testing.T) {
	src := `program p(output);
const top = 1000;
var i, n: integer; s: set of 0..9;
function next: integer; begin n := n + 1; next := 300 + n end;
begin
  i := 300; n := 0;
  writeln(i in [1..top], i in [i], i in ([5, 299..301]), i in [301..top], -1 in [-5..5], i in [500..400]);
  writeln(i in [i - 1..i + 1], 301 in [next], n:2, 7 in [i, 7]);
  s := [i - 299]; writeln(1 in s, [i..1] = [])
end.
`
	if got := runGenerated(t, src); got != " TRUE TRUE TRUEFALSE TRUEFALSE\n TRUE TRUE 1 TRUE\n TRUE TRUE\n" {
		t.Fatalf("got %q", got)
	}
	for _, body := range []string{"s := [i]", "s := [1..i]", "if [i] = [1] then", "s := s + [-i]"} {
		src := "program p(output); var i: integer; s: set of 0..9; begin i := 300; " + body + " end.\n"
		if got, err := runOutput(t, src, nil); err == nil || !strings.Contains(err.Error(), "set element out of 0..255") {
			t.Errorf("%s: got %q, %v", body, got, err)
		}
	}
	for _, body := range []string{"s := [300]", "s := s + [0..256]", "if 1 in s + [-1] then"} {
		src := "program p(output); var s: set of 0..9; begin s := []; " + body + " end.\n"
		_, errs := Generate(parseSource(t, src), nil)
		if len(errs) != 1 || errs[0].Code != ErrSetMemberRange {
			t.Errorf("%s: got %v", body, errs)
		}
	}
}

// A character outside ASCII is the bytes it has in the program, as in a file.
func TestTextIsBytes(t *testing.T) {
	src := `program p(input, output);
const euro = '€';
var s: packed array [1..4] of char; c: char; n: integer;
procedure show(a: packed array [l..h: integer] of char);
begin write(a[l], a[l + 1], h:2, ' ') end;
begin
  s := 'aüb'; writeln(s, ' Grüße ', euro, s = 'aüb');
  show('ü'); n := 0;
  while not eoln do begin read(c); write(c); n := n + 1 end;
  writeln(n:2)
end.
`
	if got := runGeneratedInput(t, src, "Grüße\n"); got != "aüb Grüße € TRUE\nü 2 Grüße 7\n" {
		t.Fatalf("got %q", got)
	}
	for _, body := range []string{"c := 'ü'", "s := 'üb'"} {
		src := "program p; var c: char; s: packed array [1..2] of char; begin " + body + " end.\n"
		if _, errs := Generate(parseSource(t, src), nil); len(errs) != 1 || errs[0].Code != ErrTypeConflict {
			t.Errorf("%s: got %v", body, errs)
		}
	}
}

// A division by a constant zero stops the program only when it is reached.
func TestDivisionByConstantZero(t *testing.T) {
	src := "program p(output); const z = 0; var i: integer; begin i := 5; if z <> 0 then i := i div z + 1 mod z; write(i:1); %s end.\n"
	if got := runGenerated(t, fmt.Sprintf(src, "writeln")); got != "5\n" {
		t.Fatalf("got %q", got)
	}
	for _, body := range []string{"i := i div z", "i := 1 div (z)", "i := 7 mod 0"} {
		if got, err := runOutput(t, fmt.Sprintf(src, body), nil); err == nil || !strings.Contains(err.Error(), "runtime error: ") {
			t.Errorf("%s: got %q, %v", body, got, err)
		}
	}
}

// The elements of a conformant array can be arrays of a fixed length.
func TestConformantRows(t *testing.T) {
	src := `program p(output);
type row = array [1..3] of integer;
  name = packed array [1..4] of char;
  rows = array [1..2] of row;
  cube = array [0..1, 1..2] of row;
var x: rows; r: row; n: array [1..2] of name; c: cube; i: integer;
procedure set1(var r: row); begin r[1] := 5 end;
procedure change(var a: array [l..h: integer] of row);
begin
  a[l][2] := 7; a[h, 3] := a[l, 2] + 1; set1(a[h]);
  r := a[h]; r[2] := 4; a[l] := r
end;
procedure nested(var a: array [l..h: integer] of row); begin change(a) end;
function total(a: array [l..h: integer] of row): integer;
var i, s: integer;
begin
  s := 0; x[1][1] := 100;
  for i := l to h do begin a[i][1] := a[i][1] + 1; s := s + a[i][1] end;
  total := s
end;
procedure names(a: array [l..h: integer] of name);
var i: integer;
begin for i := l to h do write(a[i], ' ', a[i][4], ' ', a[i] < 'bob ', ' ') end;
procedure deep(var a: array [l..h: integer; m..n: integer] of row);
begin a[h][n][3] := 9; a[l, m] := a[h, n]; write(a[l][m][3]:1, h - l:2, n - m:2) end;
begin
  nested(x);
  for i := 1 to 3 do write(x[1][i]:1, x[2][i]:2, ' ');
  writeln(total(x):1, x[1][1]:4, x[2][1]:2);
  n[1] := 'anna'; n[2] := 'carl'; names(n); writeln;
  deep(c); writeln(c[0, 1][3]:2)
end.
`
	want := "5 5 4 0 8 8 12 100 5\nanna a  TRUE carl l FALSE \n9 1 1 9\n"
	if got := runGenerated(t, src); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A program can have procedures of its own named read and write.
func TestOwnReadAndWrite(t *testing.T) {
	src := `program p(output);
var g: integer;
procedure read(var a: integer); begin a := 7 end;
procedure readln(var a: integer; b: integer); begin a := a + b end;
procedure outer;
var n: integer;
  procedure read(c: char; i: integer); begin n := n + i; writeln(c, n:2) end;
  procedure write(i: integer); begin n := n - i end;
  procedure both; begin write(1); read('x', 2) end;
begin n := 2; both end;
procedure write(a: integer); begin writeln('w', a:2) end;
begin
  read(g); writeln(g:1); readln(g, 4); writeln(g:1); outer; write(g)
end.
`
	if got := runGenerated(t, src); got != "7\n11\nx 3\nw11\n" {
		t.Fatalf("got %q", got)
	}
	src = "program p(input, output); begin read(4) end.\n"
	if _, errs := Generate(parseSource(t, src), nil); len(errs) != 1 || errs[0].Code != ErrReadVar {
		t.Fatal(errs)
	}
}

// A goto cannot lead into a branch of an if or case statement.
func TestGotoIntoBranch(t *testing.T) {
	for _, body := range []string{
		"if i = 1 then\n goto 1 else 1: i := 2",
		"if i = 1 then 1: i := 2 else\n goto 1",
		"case i of 1:\n goto 1; 2: 1: i := 2 end",
		"if i = 1 then 1: i := 2;\n goto 1",
		"q; if i = 1 then 1: i := 2",
	} {
		src := "program p; label 1; var i: integer; procedure q; begin if i = 5 then\n goto 1 end; begin i := 1; " + body + " end.\n"
		if !strings.HasPrefix(body, "q;") {
			src = "program p; label 1; var i: integer; begin i := 1; " + body + " end.\n"
		}
		_, errs := Generate(parseSource(t, src), nil)
		if len(errs) != 1 || errs[0].Code != ErrGoto || errs[0].Line != 2 || errs[0].Col != 2 {
			t.Errorf("%s: got %v", body, errs)
		}
	}
	src := `program p(output); label 1, 2, 3; var i: integer;
begin
  i := 0;
  if i = 0 then 1: begin i := i + 1; if i < 3 then goto 1 end else goto 2;
  case i of 3: 3: begin i := i + 1; if i < 6 then goto 3 end end;
  2: writeln(i:1)
end.
`
	if got := runGenerated(t, src); got != "6\n" {
		t.Fatalf("got %q", got)
	}
}

// Errors come in the order of the program, the same in every run.
func TestErrorOrder(t *testing.T) {
	src := `program p;
label 4, 3, 2, 1;
procedure z; forward;
procedure b; forward;
procedure a; forward;
begin end.
`
	want := "[p.pas:2:7 p.pas:2:10 p.pas:2:13 p.pas:2:16 p.pas:3:11 p.pas:4:11 p.pas:5:11]"
	for i := 0; i < 20; i++ {
		_, errs := Generate(parseSource(t, src), nil)
		var at []string
		for _, e := range errs {
			at = append(at, fmt.Sprintf("p.pas:%d:%d", e.Line, e.Col))
		}
		if got := fmt.Sprint(at); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
}

// A run-time error is one line. The output and the files before it are kept,
// and temporary files are removed.
func TestRuntimeErrorMessage(t *testing.T) {
	for body, want := range map[string]string{
		"a[i] := 1":            "index out of range",
		"i := i div (i - 9)":   "division by zero",
		"p := nil; p^ := 1":    "the pointer is nil or undefined",
		"i := i mod (i - 9)":   "invalid modulus",
		"writeln(trunc(1e30))": "1e+30 is too large for an integer",
		"q":                    "index out of range",
	} {
		src := `program t(output); label 1;
var a: array [1..3] of integer; i: integer; p: ^integer; f: text;
procedure q; label 2; begin if i = 0 then goto 1; a[i] := 2; goto 2; 2: end;
begin i := 9; rewrite(f); write(f, 'x'); write('before '); ` + body + "; 1: end.\n"
		_, err := runOutput(t, src, nil)
		if err == nil || err.Error() != "exit status 1\nbefore runtime error: "+want+"\nexit status 2\n" {
			t.Errorf("%s: got %v", body, err)
		}
	}
	// Without any other part of the runtime.
	src := "program t; var i: integer; begin i := 0; i := 1 div i end.\n"
	if _, err := runOutput(t, src, nil); err == nil || !strings.Contains(err.Error(), "\nruntime error: division by zero\n") {
		t.Errorf("got %v", err)
	}
}

// Constants are calculated with the precision of variables.
func TestRealConstants(t *testing.T) {
	src := `program p(output);
const a = 0.1; b = 0.2; n = 3; big = 1e200;
var x, y, z: real;
begin
  x := a; y := b;
  write(a + b = x + y, 0.1 + 0.2 = x + 0.2, 0.2 + 0.1 = a + y, (a + b) + n = x + y + 3);
  z := 0.1 + 0.2; write(z = x + y, x = 0.1, n * a = x * 3, -a * (1 + 2) = -x * 3);
  writeln(a + b = 0.3, 0.1 = 0.10000000000000001, big * big > 1e300, -1 - 0.5:5:1, ord('a') * 0.5:5:1)
end.
`
	want := strings.Repeat(" TRUE", 8) + "FALSE TRUE TRUE -1.5 48.5\n"
	if got := runGenerated(t, src); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	src = "program p(output); var x: real; begin x := 2; x := 0.5 * x + 1.5; writeln(x:1:1) end.\n"
	out, errs := Generate(parseSource(t, src), nil)
	if len(errs) > 0 || strings.Contains(out, "rtReal(") {
		t.Fatalf("%v\n%s", errs, out)
	}
}

// An index is written without a calculation when it is a constant.
func TestIndexForm(t *testing.T) {
	src := `program p(output);
const n = 2;
type e = (red, green);
var a: array [1..3] of integer; b: array [-2..2] of integer; c: array ['a'..'c', 0..9] of integer;
  d: array [e] of integer; f: array [boolean] of integer; g: array [5..6] of integer; i: integer; ch: char;
begin
  i := 1; ch := 'b';
  a[3] := 1; a[i] := 2; a[n] := 3; a[i + 1] := a[i + 1] + 1;
  b[-2] := 5; b[i] := 6; b[-i] := 7;
  c['c', 4] := 8; c[ch, i] := 9;
  d[green] := 10; f[true] := 11; g[i + 4] := 12;
  writeln(a[1]:1, a[2]:2, a[3]:2, b[-2]:2, b[-1]:2, b[1]:2, c['c'][4]:2, c['b'][1]:2, d[green]:3, f[i = 1]:3, g[5]:3)
end.
`
	if got := runGenerated(t, src); got != "2 4 1 5 7 6 8 9 10 11 12\n" {
		t.Fatalf("got %q", got)
	}
	out, _ := Generate(parseSource(t, src), nil)
	for _, want := range []string{"a[2] = 1", "a[i-1] = 2", "a[n-1] = 3", "b[0] = 5", "b[i+2] = 6", "c[2][4] = 8", "c[int(ch)-97][i] = 9", "WriteInt(a[0], 1)"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in\n%s", want, out[strings.Index(out, "func main"):])
		}
	}
}

// The last value of a for statement can be the largest of its type.
func TestForLimits(t *testing.T) {
	src := `program p(output);
type e = (red, green, blue);
var i, n: integer; c: char; b: boolean; x: e; s: 1..3;
function f(k: integer): integer; begin write('f', k:1, ' '); f := k end;
function last: integer; begin n := 9; last := 2 end;
begin
  n := 1;
  for i := n to last do write(i:1, ' ');
  n := 0;
  for i := maxint - 1 to maxint do n := n + 1;
  for i := -maxint + 1 downto -maxint do n := n + 1;
  for c := chr(254) to chr(255) do n := n + 1;
  for c := 'a' to 'c' do write(c);
  for c := 'c' downto 'a' do write(c);
  for b := false to true do write(b:6);
  for b := true downto false do write(b:6);
  for x := red to blue do write(ord(x):2);
  for x := blue downto red do write(ord(x):2);
  for s := 1 to 3 do write(s:2);
  writeln(n:2);
  i := 3;
  for i := f(1) to f(i) do write(i:1);
  for i := f(3) downto 2 do write(i:1);
  for i := 5 to 4 do write('no');
  for i := n to 5 do write('no');
  for i := 1 to 3 do if i = 2 then writeln(' ', i:1)
end.
`
	want := "1 2 abccba FALSE  TRUE  TRUE FALSE 0 1 2 2 1 0 1 2 3 6\nf1 f3 123f3 32 2\n"
	for _, opt := range []*Options{nil, {Range: true, Overflow: true}} {
		if got, err := runOutput(t, src, opt); err != nil || got != want {
			t.Fatalf("got %q, want %q, %v", got, want, err)
		}
	}
	out, _ := Generate(parseSource(t, src), nil)
	for _, want := range []string{"for c = 'a'; c <= 'c'; c++ {", "for x = blue; x >= red; x-- {", "for i = _t"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in\n%s", want, out[strings.Index(out, "func main"):])
		}
	}
}

// A pointer to a file has a type with a name, which has no methods in Go.
func TestPointerToFile(t *testing.T) {
	src := `program p(output);
type f = text; ptr = ^f; r = record q: ptr end;
var a: ptr; b: r; c: char;
begin
  new(a); b.q := a; rewrite(a^); writeln(a^, 'xy'); reset(b.q^);
  read(a^, c); write(c, a^^); if not eoln(b.q^) then writeln
end.
`
	if got := runGenerated(t, src); got != "xy\n" {
		t.Fatalf("got %q", got)
	}
}

// A routine that is an actual parameter is the one that the name denotes
// there, also when others have the same name.
func TestRoutineArgument(t *testing.T) {
	src := `program p(output);
var n: integer;
procedure app(procedure f); begin f end;
procedure twice(function g(x: integer): integer; x: integer); begin writeln(g(g(x)):1) end;
procedure q; begin writeln('global') end;
procedure a; procedure q; begin writeln('a') end; begin app(q) end;
procedure b;
var k: integer;
  procedure q; begin writeln('b', k:2) end;
  procedure r; begin k := k + 1; app(q) end;
  function sum(x: integer): integer; begin sum := x + k end;
begin k := 1; r; app(r); twice(sum, 1) end;
procedure main; begin n := n + 1; writeln('main', n:2) end;
begin n := 0; a; b; app(q); app(main) end.
`
	if got := runLimited(t, src); got != "a\nb 2\nb 3\n7\nglobal\nmain 1\n" {
		t.Fatalf("got %q", got)
	}
}

// A nested routine can call a procedural parameter of an enclosing one, and
// pass it on.
func TestOuterRoutineParameter(t *testing.T) {
	src := `program p(output);
procedure app(procedure f); begin f end;
procedure a(procedure f; function g(x: integer): integer);
  procedure b;
    procedure c; begin f; app(f); writeln(g(1):1) end;
  begin c end;
begin b; app(b) end;
procedure h; begin write('h ') end;
function k(x: integer): integer; begin k := x + 1 end;
begin a(h, k) end.
`
	if got := runGenerated(t, src); got != "h h 2\nh h 2\n" {
		t.Fatalf("got %q", got)
	}
}

// An index outside a conformant array stops the program without -range too.
func TestConformantIndex(t *testing.T) {
	src := `program p(output);
var m: array [1..2, 0..3] of integer; i, j: integer;
procedure q(var x: array [a..b: integer; c..d: integer] of integer; i, j: integer);
begin x[i, j] := 7; write(x[i][j]:1) end;
begin for i := 1 to 2 do for j := 0 to 3 do q(m, i, j); q(m, %s) end.
`
	for _, at := range []string{"0, 0", "3, 0", "1, 4", "2, -1", "1, maxint", "1, -maxint", "-maxint - 1, 0"} {
		_, err := runOutput(t, fmt.Sprintf(src, at), nil)
		if err == nil || !strings.Contains(err.Error(), "\n77777777runtime error: index out of range\n") {
			t.Errorf("%s: %v", at, err)
		}
	}
}

// read stores like an assignment, so it takes components that cannot be a
// variable parameter.
func TestReadComponent(t *testing.T) {
	src := `program p(input, output);
type name = packed array [1..3] of char;
var r: packed record i: integer; x: real; n: name end; a: packed array [1..3] of integer;
  v: record case b: boolean of true: (k: integer); false: (y: real) end;
  f: file of boolean; g: file of integer;
begin
  read(r.i, a[2], r.x, r.n[1]); read(r.n[2]); with r do read(n[3]); readln;
  rewrite(f); write(f, true); reset(f); read(f, v.b);
  rewrite(g); write(g, 5, 6); reset(g); read(g, r.i, a[1]);
  writeln(r.i:1, a[1]:2, a[2]:2, r.x:4:1, r.n, v.b)
end.
`
	if got := runGeneratedInput(t, src, "4 7 1.5abc\n"); got != "5 6 7 1.5abc TRUE\n" {
		t.Fatalf("got %q", got)
	}
}

// An empty statement with the label 0 can be the target of a goto.
func TestLabelZero(t *testing.T) {
	src := `program p(output); label 0, 1; var i: integer;
procedure q; begin i := i + 1; if i < 3 then goto 0 end;
begin 0: ; 1: write(i:1, ' '); q; writeln('done') end.
`
	if got := runLimited(t, src); got != "0 1 2 done\n" {
		t.Fatalf("got %q", got)
	}
}

// A string of the program can contain any Go code.
func TestGoCodeInString(t *testing.T) {
	src := `program p(output);
procedure q; begin writeln('func main() { x'); writeln('defer rtStop()', '*/ /* " \') end;
begin q end.
`
	if got := runGenerated(t, src); got != "func main() { x\ndefer rtStop()*/ /* \" \\\n" {
		t.Fatalf("got %q", got)
	}
}

// Go calculates a constant expression at compile time. One that has no value
// stops the program only when it is reached.
func TestConstantWithoutValue(t *testing.T) {
	src := `program p(output);
type color = (red, blue);
var i: integer; x: real; a: array [0..3] of integer;
begin
  i := 5; x := 1;
  if i > 9 then begin
    i := i div ord(red); i := maxint * ord('a'); i := maxint * (ord('a') + 1);
    i := -(-maxint - 1); x := ord('a') * 1.0e308; x := -ord('b') * 1e308
  end;
  a[ord(blue)] := ord('a') - ord('0');
  writeln(i:1, x:4:1, a[1]:3, -ord('a'):4, ord(blue) * 0.5:4:1, ord(true):2);
  %s
end.
`
	if got := runGenerated(t, fmt.Sprintf(src, "")); got != "5 1.0 49 -97 0.5 1\n" {
		t.Fatalf("got %q", got)
	}
	if _, err := runOutput(t, fmt.Sprintf(src, "i := i div ord(red)"), nil); err == nil || !strings.Contains(err.Error(), "runtime error: division by zero") {
		t.Fatalf("got %v", err)
	}
}

func TestCaseOfConstant(t *testing.T) {
	src := `program p(output);
const c = 'a'; n = 2;
begin
  case c of '\', '''': writeln('no'); 'a': write('yes ') end;
  case '\' of 'a': writeln('no'); '\': write('yes ') end;
  case n of 1: writeln('no'); 2: writeln('yes') end
end.
`
	if got := runGenerated(t, src); got != "yes yes yes\n" {
		t.Fatalf("got %q", got)
	}
}

// The variable of a with statement cannot be disposed of, through any
// pointer. Another one can.
func TestDisposeInWith(t *testing.T) {
	src := `program p(output);
type link = ^node; node = record v: integer; next: link end;
var p, q: link; a: array [1..2] of link; n: integer;
function f(i: integer): integer; begin n := n + 1; f := i end;
begin
  n := 0; new(p); p^.v := 1; new(p^.next); p^.next^.v := 2; q := p; new(a[1]); a[2] := q;
  with p^ do begin
    p := next; dispose(p); dispose(a[f(1)]); next := nil;
    write(v:1, n:2, p = nil, a[1] = nil);
    with q^ do begin %s end
  end;
  dispose(q); writeln(q = nil)
end.
`
	if got := runGenerated(t, fmt.Sprintf(src, "")); got != "1 1 TRUE TRUE TRUE\n" {
		t.Fatalf("got %q", got)
	}
	for _, body := range []string{"dispose(q)", "dispose(a[2])"} {
		if _, err := runOutput(t, fmt.Sprintf(src, body), nil); err == nil || !strings.Contains(err.Error(), "runtime error: dispose of a variable in use by with\n") {
			t.Errorf("%s: %v", body, err)
		}
	}
}

// The result of succ and pred can lie outside the subrange of the argument.
func TestStepOfSubrange(t *testing.T) {
	src := `program p(output);
type color = (red, green, blue);
var x: 1..10; c: red..green; d: color; i: integer; l: 'a'..'b';
begin
  x := 10; i := succ(x); write(i:1); x := 1; write(pred(x):2);
  c := green; d := succ(c); write(ord(d):2); l := 'b'; write(succ(l):2);
  %s; writeln
end.
`
	opt := &Options{Range: true}
	if got, err := runOutput(t, fmt.Sprintf(src, "x := succ(x)"), opt); err != nil || got != "11 0 2 c\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, body := range []string{"x := pred(x)", "c := succ(c)", "d := succ(succ(c))", "i := maxint; i := succ(i)"} {
		if got, err := runOutput(t, fmt.Sprintf(src, body), opt); err == nil {
			t.Errorf("%s: got %q", body, got)
		}
	}
}

func TestFileOfChar(t *testing.T) {
	src := `program p(output, f, g);
type name = packed array [1..3] of char; rec = record n: name; c: 'a'..'z'; i: integer; b: boolean end;
var f: file of char; g: file of rec; r: rec; c: char;
begin
  reset(f); while not eof(f) do begin read(f, c); write(ord(c):4) end; writeln;
  rewrite(f); for c := 'a' to 'e' do write(f, c);
  r.n := 'xyz'; r.c := 'q'; r.i := 258; r.b := true; rewrite(g); write(g, r);
  r.n := '   '; r.i := 0; reset(g); read(g, r); writeln(r.n, r.c, r.i:4, r.b:5)
end.
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("A\n\xff\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(buildGenerated(t, src))
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "  65  10 255   0\nxyzq 258 TRUE\n" {
		t.Fatalf("got %q, %v", out, err)
	}
	for name, want := range map[string]string{"f": "abcde", "g": "xyzq\x02\x01\x00\x00\x00\x00\x00\x00\x01"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != want {
			t.Errorf("%s: got %q, %v", name, b, err)
		}
	}
}

// The files of a routine are closed when it ends, also by a goto, and
// nothing remains of them when the program is killed.
func TestLocalFiles(t *testing.T) {
	src := `program p(input, output);
label 9;
type rec = record n: integer; a: array [1..2, boolean] of text; case b: boolean of false: (); true: (f: file of integer) end;
var i: integer; g: text;
procedure q(i: integer);
var f: text; h: file of char; r: rec; c: char;
begin
  rewrite(f); writeln(f, i); reset(f); rewrite(h); write(h, 'x'); reset(h); read(h, c);
  rewrite(r.a[1, true]); rewrite(r.a[2, false]); rewrite(r.f); write(r.f, i);
  if i > 0 then q(i - 1) else goto 9
end;
begin
  i := 0; rewrite(g); writeln(g, 'global');
  9: i := i + 1; if i < 60 then q(3);
  reset(g); while not eoln(g) do begin write(g^); get(g) end; writeln; readln
end.
`
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip(err)
	}
	tmp := t.TempDir()
	cmd := exec.Command("sh", "-c", `ulimit -n 60 && exec "$0"`, buildGenerated(t, src))
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errs strings.Builder
	cmd.Stderr = &errs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	cmd.Process.Kill()
	cmd.Wait()
	if line != "global\n" {
		t.Fatalf("got %q, %s", line, &errs)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) > 0 {
		t.Errorf("%v remains, %v", left, err)
	}
}

// A write error stops the program, and the other files are still written.
func TestWriteError(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("needs /dev/full")
	}
	src := `program p(output, f, g, h);
var f, g: text; h: file of integer; i: integer;
begin
  rewrite(g); writeln(g, 'kept');
  %s
end.
`
	for body, want := range map[string]string{
		"writeln('x')":                "write /dev/stdout",
		"write('x')":                  "write /dev/stdout",
		"rewrite(f); writeln(f, 'x')": "write f",
		"rewrite(f); write(f, 'x'); reset(f); rewrite(g)":                       "write f",
		"rewrite(h); write(h, 1)":                                               "write h",
		"rewrite(f); for i := 1 to 9999 do writeln(f, i); i := 0; i := 1 div i": "",
	} {
		dir := t.TempDir()
		for _, name := range []string{"f", "h"} {
			if err := os.Symlink("/dev/full", filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
		full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer full.Close()
		cmd := exec.Command(buildGenerated(t, fmt.Sprintf(src, body)))
		cmd.Dir = dir
		cmd.Stdout = full
		var errs strings.Builder
		cmd.Stderr = &errs
		err = cmd.Run()
		if cmd.ProcessState.ExitCode() != 2 || !strings.HasPrefix(errs.String(), "runtime error: "+want) || !strings.HasSuffix(errs.String(), ": no space left on device\n") {
			t.Errorf("%s: got %q, %v", body, &errs, err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "g")); err != nil || string(b) != "kept\n" {
			t.Errorf("%s: g has %q, %v", body, b, err)
		}
	}
}

// A constant expression follows the integer size of the machine that the
// program is built for, as one with variables does.
func TestConstantsOn32Bit(t *testing.T) {
	src := `program p(output);
const n = 70000; big = maxint;
var i, one: integer;
procedure same(a, b: integer); begin write(a = b) end;
begin
  one := 1;
  i := n; same(n * n, i * n);
  i := 1000000; same(1000000 * 1000000, i * 1000000);
  same(maxint + 1, big + one); same(-maxint - 2, -big - one - 1); same(-(-maxint - 1), -(-big - one));
  i := -2147483647; same(-(-2147483647 - 1), -(i - 1));
  same(maxint div 1000 * 2000, big div (1000 * one) * 2000);
  same(-2147483648, -2147483647 - one);
  writeln
end.
`
	want := strings.Repeat(" TRUE", 8) + "\n"
	if got := runGenerated(t, src); got != want {
		t.Fatalf("got %q", got)
	}
	arch := map[string]string{"arm64": "arm", "amd64": "386"}[build.Default.GOARCH]
	if arch == "" {
		t.Skip("no 32-bit version of this machine")
	}
	cmd := exec.Command("go", "build", "-o", "p32", ".")
	cmd.Dir = translate(t, src, nil)
	cmd.Env = append(os.Environ(), "GOARCH="+arch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := exec.Command(filepath.Join(cmd.Dir, "p32")).CombinedOutput()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		t.Skip("cannot run a 32-bit program: ", err)
	}
	if err != nil || string(out) != want {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestWriteWithoutValue(t *testing.T) {
	for stmt, code := range map[string]Code{
		"write(f)": ErrWriteValue, "write(output)": ErrWriteValue, "write(g)": ErrWriteValue,
		"writeln(f)": 0, "writeln": 0, "write(f, 1)": 0,
	} {
		errs := Check(parseSource(t, "program p(output); var f: text; g: file of char; begin rewrite(f); "+stmt+" end.\n"))
		if code == 0 && len(errs) > 0 || code != 0 && (len(errs) != 1 || errs[0].Code != code || errs[0].Col != 68) {
			t.Errorf("%s: %v", stmt, errs)
		}
	}
}

func TestSchemaWithDigraphs(t *testing.T) {
	src := `program p(output);
type e = packed array (.1..2.) of char;
var a: array (.1..2, 1..3.) of integer; s: e;
procedure q(var x: array (.l..h: integer; m..n: integer.) of integer; y: packed array (.i..j: integer] of char);
begin x(.l, n.) := h + n; write(x[1, 3]:1, y[2]) end;
begin s := 'ab'; q(a, s); writeln end.
`
	if got := runGenerated(t, src); got != "5b\n" {
		t.Fatalf("got %q", got)
	}
}

// A comment can start with { and end with *), or the other way round.
func TestCommentInVariantPart(t *testing.T) {
	src := `program p(output);
var r: record case b: boolean of true: (x: integer); false { a *) , (* b } true (**) : { ( *) (y: real) end;
begin r.y := 1; writeln(r.y:3:1) end.
`
	src = strings.Replace(src, ", (* b } true", "(* b }", 1)
	if got := runGenerated(t, src); got != "1.0\n" {
		t.Fatalf("got %q", got)
	}
}

func TestErrorPlaceInVariantPart(t *testing.T) {
	for src, want := range map[string]Error{
		"n: integer;\ncase k: nix of 1: (a: integer)":             {Code: ErrNotDeclared, Line: 2, Col: 9},
		"n: integer;\ncase real of 1: (a: integer)":               {Code: ErrTagOrdinal, Line: 2, Col: 6},
		"n: integer; case boolean of true: ();\nfalse: (n: char)": {Code: ErrDupIdent, Line: 2, Col: 1},
	} {
		errs := Check(parseSource(t, "program p; type t = record "+src+" end; begin end.\n"))
		if len(errs) == 0 || errs[0].Code != want.Code || errs[0].Line != want.Line || errs[0].Col != want.Col {
			t.Errorf("%s: %+v", src, errs)
		}
	}
}

// Only the smallest integer divided by -1 is too large.
func TestDivOverflow(t *testing.T) {
	src := `program p(output); var i, j: integer;
begin i := -maxint - 1; j := -1; write((i + 1) div j = maxint, 7 div (-2), i div 2 < 0); i := %s; writeln end.
`
	opt := &Options{Overflow: true}
	if got, err := runOutput(t, fmt.Sprintf(src, "(i + 1) div (-1)"), opt); err != nil || got != " TRUE         -3 TRUE\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, e := range []string{"i div j", "i div (-1)", "(-maxint - 1) div (-1)"} {
		if _, err := runOutput(t, fmt.Sprintf(src, e), opt); err == nil || !strings.Contains(err.Error(), "runtime error: overflow") {
			t.Errorf("%s: %v", e, err)
		}
		if _, err := runOutput(t, fmt.Sprintf(src, e), nil); err != nil {
			t.Errorf("%s: %v", e, err)
		}
	}
}

// A program can have any encoding that contains ASCII. Every letter that is
// not ASCII is one byte here, as in Latin-1.
func TestOneByteEncoding(t *testing.T) {
	latin1 := func(s string) string {
		var b []byte
		for _, r := range s {
			b = append(b, byte(r))
		}
		return string(b)
	}
	src := `program p(input, output);
{ Größe ü } (* é *)
const u = 'ü'; w = 'Grüße';
type t = 'ä'..'ü';
var c: char; x: t; s: packed array [1..5] of char; m: set of char; a: array ['ä'..'ü'] of integer;
begin
  c := 'ü'; x := 'ä'; s := 'Grüße'; m := ['a', 'ä'..'ö', 'ü']; a['ü'] := 3; a[c] := a[c] + 1;
  case c of 'ä': writeln('no'); 'ü': write('yes ') end;
  write(c, x, s, w, u, 'ß', c in m, 'à' in m, c in ['ü'], a['ü']:2, ord(c):4, s = 'Grüße', c = 'ü');
  while not eoln do begin read(c); if c in ['ä', 'ö'..'ü'] then write(ord(c):4) end; writeln
end.
`
	want := latin1("yes üäGrüßeGrüßeüß TRUEFALSE TRUE 4 252 TRUE TRUE 252 246\n")
	if got := runGeneratedInput(t, latin1(src), latin1("Gürö\n")); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A constant is a const in Go, also when the calculations are checked.
func TestNegativeConstant(t *testing.T) {
	src := `program p(output);
const a = 3; b = -a; c = -1.5; d = -c; m = -2147483648; n = -m;
type t = b..a;
var x: t; y: array [t] of integer; i: integer;
procedure q;
const l = -2;
begin write(l:3) end;
begin
  q; x := b; y[b] := 7;
  case x of -3: write(y[-3]:2) end;
  for i := -1 downto b do write(i:3);
  writeln(d:4:1, m + n:2)
end.
`
	for _, opt := range []*Options{nil, {Overflow: true}} {
		if got, err := runOutput(t, src, opt); err != nil || got != " -2 7 -1 -2 -3 1.5 0\n" {
			t.Errorf("%v: got %q, %v", opt, got, err)
		}
	}
	const sub = "const b = -a\n"
	if out, _ := Generate(parseSource(t, src), &Options{Overflow: true}); !strings.Contains(out, sub) {
		t.Errorf("no %q in\n%s", sub, out)
	}
}

// Page ends a line only when one was begun. A rewrite of output changes nothing.
func TestPageEndsLine(t *testing.T) {
	src := `program p(output);
var f: text; c: char; n: integer;
begin
  page; write('a'); page; page; writeln('b'); page; write('c');
  rewrite(output); page; writeln('d');
  rewrite(f); write(f, 'x'); rewrite(f); page(f); write(f, 'a'); page(f); write(f, 'b');
  reset(f); n := 0;
  while not eof(f) do begin
    while not eoln(f) do begin read(f, c); if ord(c) <> 12 then write(c) end;
    readln(f); n := n + 1
  end;
  writeln(n:2)
end.
`
	if got, want := runGenerated(t, src), "\fa\n\f\fb\n\fc\n\fd\nab 2\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// input and output are free names when they are not program parameters, and in
// a routine: ISO 7185, 6.2.2.10.
func TestOwnInputOutput(t *testing.T) {
	for src, want := range map[string]string{
		`program p(output);
var input: integer;
procedure s; begin input := input + 1 end;
begin input := 1; s; writeln(input:1) end.`: "2\n",
		`program p(output);
const input = 4;
var x: integer;
procedure s; var input: integer; begin input := 2; x := input end;
begin s; writeln(x + input:1) end.`: "6\n",
		`program p(input, output);
var c: char;
procedure s;
var input, output: integer;
begin input := 2; output := 3; read(c); writeln(c, input + output:1) end;
begin s; read(input, c); writeln(output, c) end.`: "z5\ny\n",
	} {
		if got := runGeneratedInput(t, src, "zy\n"); got != want {
			t.Errorf("got %q, want %q\n%s", got, want, src)
		}
	}
	// Without output there is nothing to write to, whatever its name.
	src := `program p;
var output: integer;
procedure s; begin output := 1 end;
begin s end.`
	if got := runGenerated(t, src); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestWriteStringInParentheses(t *testing.T) {
	src := `program p(output);
const k = 'xyz';
var s: packed array [1..3] of char;
begin
  s := 'abc';
  writeln(('def'), (('gh')):4, ('ij'):1, ('c'), (s), ((k)))
end.
`
	if got := runGenerated(t, src); got != "def  ghicabcxyz\n" {
		t.Fatalf("got %q", got)
	}
}

func TestStringsInOneSection(t *testing.T) {
	src := `program p(output);
const k = 'ghi';
procedure s(a, b: packed array [l..h: integer] of char);
begin writeln(a[l], b[h], h:2) end;
begin s('abc', 'def'); s(k, 'jkl') end.
`
	if got := runGenerated(t, src); got != "af 3\ngl 3\n" {
		t.Fatalf("got %q", got)
	}
}

// Any variable can be a program parameter, but only a file is bound to
// something outside of the program: ISO 7185, 6.10.
func TestProgramParameterNotFile(t *testing.T) {
	src := `program p(output, x, a, r);
var x: integer; a: array [1..2] of text; r: record n: integer end;
begin
  x := 1; r.n := 2;
  rewrite(a[1]); write(a[1], 3:1); reset(a[1]);
  writeln(x:1, r.n:1, a[1]^)
end.
`
	if got := runGenerated(t, src); got != "123\n" {
		t.Fatalf("got %q", got)
	}
	unused := "program p(output, x); var x: array [1..2] of text; begin writeln('ok') end."
	if got := runGenerated(t, unused); got != "ok\n" {
		t.Fatalf("got %q", got)
	}
}

// Only the variable that directly contains the component must not be packed.
func TestUnpackedInPacked(t *testing.T) {
	src := `program p(output);
type r = record x: integer end;
var a: packed array [1..2] of r;
  b: packed record c: array [1..2] of integer end;
procedure s(var n: integer);
begin n := 3 end;
begin s(a[1].x); s(b.c[2]); with a[2] do s(x); writeln(a[1].x + a[2].x + b.c[2]:1) end.
`
	if got := runGenerated(t, src); got != "9\n" {
		t.Fatalf("got %q", got)
	}
}

func TestRequiredProceduresOnPacked(t *testing.T) {
	src := `program p(output);
var r: packed record a: ^integer; b: file of integer end;
begin
  new(r.a); r.a^ := 4;
  rewrite(r.b); write(r.b, r.a^); reset(r.b);
  writeln(r.b^:1, eof(r.b));
  with r do dispose(a)
end.
`
	if got := runGenerated(t, src); got != "4FALSE\n" {
		t.Fatalf("got %q", got)
	}
}

func TestGotoInsideWith(t *testing.T) {
	src := `program p(output);
label 1, 2;
var r: record a: integer end;
begin
  r.a := 0;
  with r do begin 1: a := a + 1; if a < 3 then goto 1 end;
  with r do 2: begin a := a + 1; if a < 6 then goto 2 end;
  writeln(r.a:1)
end.
`
	if got := runGenerated(t, src); got != "6\n" {
		t.Fatalf("got %q", got)
	}
}

func TestCaseLabelPlace(t *testing.T) {
	src := "program p;\nvar i: integer;\nbegin\n  case i of\n    1: ;\n    2, 1: ;\n    'a': ;\n    3: \n  end\nend.\n"
	var got []string
	for _, e := range Check(parseSource(t, src)) {
		got = append(got, fmt.Sprintf("%d:%d %d", e.Line, e.Col, e.Code))
	}
	if want := "[6:8 156 7:5 147]"; fmt.Sprint(got) != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

func TestPackAlwaysChecked(t *testing.T) {
	src := `program p(output);
var a: array [1..4] of integer; z: packed array [1..2] of integer; i: integer;
begin for i := 1 to 4 do a[i] := i; pack(a, 3, z); writeln(z[2]:1); i := 4; %s end.
`
	for _, body := range []string{"pack(a, i, z)", "unpack(z, a, i)", "pack(a, i - 4, z)"} {
		if _, err := runOutput(t, fmt.Sprintf(src, body), nil); err == nil || !strings.Contains(err.Error(), "4\nruntime error: index out of range\n") {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestDisposeNil(t *testing.T) {
	src := `program p(output);
type q = ^integer;
var a: q; b: array [1..2] of q; r: record p: q end; i: integer;
procedure s(var x: q; y: q); begin dispose(x); dispose(y) end;
function next: integer; begin i := i + 1; next := i end;
function none: q; begin none := nil end;
begin
  i := 0; new(a); new(b[1]); new(b[2]); new(r.p);
  dispose(b[next]); with r do dispose(p); s(a, a);
  writeln(i:1, a = nil, b[1] = nil, b[2] = nil, r.p = nil);
  %s
end.
`
	for _, body := range []string{"dispose(a)", "dispose(b[1])", "dispose(none)", "new(a); with a^ do ; dispose(a); dispose(a)"} {
		src := strings.Replace(src, "^integer", "^e; e = record end", 1)
		_, err := runOutput(t, fmt.Sprintf(src, body), nil)
		if err == nil || !strings.Contains(err.Error(), "1 TRUE TRUEFALSE TRUE\nruntime error: dispose: the pointer is nil or undefined\n") {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestWidthBelowOne(t *testing.T) {
	src := "program p(output); const n = 0; var i: integer; begin i := 0; writeln(1:i + 1, 2.5:4:1); writeln(%s) end."
	for _, arg := range []string{"1:0", "1:n", "'a':i", "1.5:5:0", "true:i - 1", "1.5:i", "'abc':-3"} {
		src := fmt.Sprintf(src, arg)
		if _, err := runOutput(t, src, &Options{Range: true}); err == nil || !strings.Contains(err.Error(), "1 2.5\nruntime error: the width in write is less than 1\n") {
			t.Errorf("%s: %v", arg, err)
		}
	}
	if got := runGenerated(t, fmt.Sprintf(src, "12:0, 1:3")); got != "1 2.5\n12  1\n" {
		t.Errorf("got %q", got)
	}
}

func TestConformantBoundsInRange(t *testing.T) {
	src := `program p(output);
type i5 = 1..5; c5 = 'a'..'e';
var a: array [1..%d] of integer; b: array ['a'..'%c'] of integer;
procedure inner(var x: array [l..h: i5] of integer); begin write(h:1) end;
procedure outer(var x: array [l..h: integer] of integer); begin inner(x) end;
procedure cinner(var x: array [l..h: c5] of integer); begin write(h) end;
procedure couter(var x: array [l..h: char] of integer); begin cinner(x) end;
begin outer(a); couter(b); writeln end.
`
	for _, opt := range []*Options{nil, {Range: true}} {
		if got, err := runOutput(t, fmt.Sprintf(src, 5, 'e'), opt); err != nil || got != "5e\n" {
			t.Errorf("got %q, %v", got, err)
		}
	}
	for _, src := range []string{fmt.Sprintf(src, 6, 'e'), fmt.Sprintf(src, 5, 'f')} {
		if _, err := runOutput(t, src, &Options{Range: true}); err == nil || !strings.Contains(err.Error(), "value out of range") {
			t.Errorf("got %v", err)
		}
	}
}

func TestFileOfEmptyRecord(t *testing.T) {
	src := `program p(output);
type e = record end;
var f: file of e; g: file of array [1..3] of e; n: integer;
begin
  rewrite(f); put(f); put(f); reset(f); n := 0;
  while not eof(f) and (n < 9) do begin get(f); n := n + 1 end;
  rewrite(g); put(g); reset(g);
  while not eof(g) and (n < 9) do begin get(g); n := n + 1 end;
  writeln(n:1)
end.
`
	if got := runGenerated(t, src); got != "3\n" {
		t.Fatalf("got %q", got)
	}
}

// The same name can be declared again at every level.
func TestNestedNames(t *testing.T) {
	for want, src := range map[string]string{
		"0\n1\n2\n3\n5\n3\n2\n1\n0\n": `program p(output);
procedure f; begin writeln('0') end;
procedure a;
  procedure f; begin writeln('1') end;
  procedure b;
    procedure f; begin writeln('2') end;
    procedure c;
      procedure f; begin writeln('3') end;
      procedure d;
        var f: integer;
        procedure e;
        begin f := f + 1 end;
      begin f := 4; e; writeln(f:1) end;
    begin f; d; f end;
  begin f; c; f end;
begin f; b; f end;
begin f; a; f end.
`,
		"1 0 8 2\n1 2\n5 102\n": `program p(output);
procedure a;
  var len, n: integer;
  function red: integer; begin n := n + 1; red := 100 + n end;
  procedure b;
    type c = (green, red, len);
    var x: c;
    procedure d;
      type c = (len, red);
      var y: c; green: integer;
      procedure e; begin green := green + 1; y := red; writeln(ord(y):1, ord(len):2, green:2, ord(x):2) end;
    begin green := 7; e end;
  begin n := n + 1; x := len; d; writeln(ord(red):1, ord(len):2) end;
begin len := 5; n := 0; b; writeln(len:1, red:4) end;
begin a end.
`,
		"len 0\nlen 1\nrune\n43\n3\nlen 0\n": `program p(output);
label 9;
var n: integer;
procedure len; begin writeln('len 0'); if n > 3 then goto 9 end;
procedure a;
  var f: integer;
  procedure len; begin writeln('len 1') end;
  procedure b;
    var len: integer;
    procedure c;
      function f: integer; begin f := 42 end;
      procedure rune; begin writeln('rune') end;
    begin len := len + f; rune end;
  begin len := 1; c; writeln(len:1) end;
begin f := 3; len; b; writeln(f:1) end;
begin n := 0; len; a; n := 4; len; writeln('no'); 9: end.
`,
	} {
		if got := runGenerated(t, src); got != want {
			t.Errorf("got %q, want %q\n%s", got, want, src)
		}
	}
}

func TestDisposeOwnCall(t *testing.T) {
	for want, src := range map[string]string{
		"3\n": `program p(output);
type q = ^integer;
var g: integer; w: q;
function f: q; var x: q; begin g := g + 1; new(x); f := x; if g < 3 then dispose(f) end;
begin g := 0; w := f; writeln(g:1) end.
`,
	} {
		if got := runGenerated(t, src); got != want {
			t.Errorf("got %q, want %q\n%s", got, want, src)
		}
	}
}

func TestReadSubrangeIntoReal(t *testing.T) {
	for want, src := range map[string]string{
		" 3.0\n": `program p(output);
var f: file of 1..10; r: real;
begin rewrite(f); write(f, 3); reset(f); read(f, r); writeln(r:4:1) end.
`,
	} {
		if got := runGenerated(t, src); got != want {
			t.Errorf("got %q, want %q\n%s", got, want, src)
		}
	}
}

func TestDisposeNilInWith(t *testing.T) {
	src := `program p(output);
type q = ^r; r = record x: integer end;
var a: q;
function f: q; begin f := nil end;
begin new(a); with a^ do begin x := 1; dispose(f) end; writeln('no error') end.
`
	if err := runOpt(t, src, nil); err == nil || !strings.Contains(err.Error(), "dispose: the pointer is nil") {
		t.Errorf("got %v", err)
	}
}

func TestConstantsOfOuterRoutine(t *testing.T) {
	for want, src := range map[string]string{
		"b\n3 7\n": `program p(output);
procedure a;
  const k = 7; m = 'b';
  type e = (one, two);
  var n: integer;
  procedure b(c: char; x: e);
    type s = 1..k; r = record case s of 1, 3, 4, 5, 6, k: (i: integer); 2: (j: integer) end;
    var v: array[1..k] of integer; w: r;
  begin
    case c of 'a': writeln('a'); m: writeln('b') end;
    case x of two: v[k] := 3; one: v[k] := 4 end;
    w.i := k;
    writeln(v[k]:1, w.i:2)
  end;
begin n := 1; b('b', two) end;
begin a end.
`,
	} {
		if got := runGenerated(t, src); got != want {
			t.Errorf("got %q, want %q\n%s", got, want, src)
		}
	}
}

// A goto to a label of the program leaves routines that are Go functions.
func TestGotoProgramLabel(t *testing.T) {
	src := `program p(output);
label 1, 2, 9;
var n: integer;
procedure leave(k: integer);
  label 1;
begin
  if k = 1 then goto 1;
  if k = 2 then goto 2;
  goto 9;
1: writeln('own 1')
end;
procedure a(d: integer);
  var f: text; v: integer;
  procedure b;
    procedure leave; begin v := v + 1; if n = 2 then goto 1; writeln('no jump', v:3) end;
  begin leave end;
begin
  rewrite(f); writeln(f, 'x'); v := d;
  if d > 0 then a(d - 1) else b
end;
begin
  n := 0;
1: n := n + 1; writeln('n =', n:2);
  if n < 5 then begin
    a(3);
    if n = 1 then goto 1;
    leave(1);
    leave(2)
  end;
  writeln('skipped?');
2: writeln('two', n:2);
  if n < 4 then goto 1;
  leave(3); writeln('never');
9: writeln('end')
end.
`
	if out, _ := Generate(parseSource(t, src), nil); !strings.Contains(out, "\nfunc leave(k int) {") {
		t.Errorf("leave is not a Go function\n%s", out)
	}
	if got, want := runGenerated(t, src), "n = 1\nno jump  1\nn = 2\nn = 3\nno jump  1\nown 1\ntwo 3\nn = 4\nno jump  1\nown 1\ntwo 4\nend\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestStringOrder(t *testing.T) {
	src := `program p(output);
var s, t: packed array [1..4] of char;
begin
  s := 'abxd';
  t := 'abyd';
  writeln(s < t, s > t, s <= t, s >= t, s = t);
  s := t;
  writeln(s < t, s <= t, 'abxd' < t)
end.
`
	out, errs := Generate(parseSource(t, src), nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "rtStrLess(") || strings.Contains(out, "func() bool") {
		t.Fatalf("string comparison was not a call:\n%s", out)
	}
	if got := runGenerated(t, src); got != " TRUEFALSE TRUEFALSEFALSE\nFALSE TRUE TRUE\n" {
		t.Fatalf("got %q", got)
	}
}

func TestPromptVisibleBeforeRead(t *testing.T) {
	for _, body := range []string{
		"write('go'); readln",
		"write('go'); read(c)",
		"write('go'); if eoln then",
		"write('go'); if eof then",
		"write('go'); get(input)",
		"write('go'); c := input^",
	} {
		expectBeforeInput(t, "", "go", body)
	}
}

// Reading a line end does not wait for the line after it.
func TestLineEndDoesNotWait(t *testing.T) {
	for _, body := range []string{
		"read(c); read(c); writeln('go')",
		"get(input); get(input); writeln('go')",
		"readln; writeln('go')",
	} {
		expectBeforeInput(t, "x\n", "go", body)
	}
}

// expectBeforeInput runs a program with body as its statements. It sends
// first, and then want must appear while the program has no more input.
func expectBeforeInput(t *testing.T, first, want, body string) {
	t.Helper()
	src := "program p(input, output);\nvar c: char;\nbegin " + body + " end.\n"
	bin := buildGenerated(t, src)
	cmd := exec.Command(bin)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	if _, err := io.WriteString(stdin, first); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(stdout, got)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s: no output before the next input", body)
	}
	if string(got) != want {
		t.Fatalf("%s: got %q", body, got)
	}
	// A program that reads no more may have ended, so an error is fine here.
	io.WriteString(stdin, "\n")
	stdin.Close()
	cmd.Wait()
}

// The buffer variable of a text file holds the next character even when no
// read, get, eof, or eoln has loaded it yet.
func TestTextBufferVariable(t *testing.T) {
	src := `program p(input, output);
var
  n: integer;
  t: text;
  r: record f: text end;
procedure show(var f: text);
begin
  write(f^)
end;
procedure showchar(var c: char);
begin
  write(c)
end;
begin
  write(input^);
  readln;
  write(input^);
  readln(n);
  show(input);
  showchar(input^);
  rewrite(t);
  t^ := 'x';
  put(t);
  t^ := 'y';
  put(t);
  writeln(t);
  writeln(t, 'z');
  reset(t);
  write(t^);
  get(t);
  write(t^);
  readln(t);
  write(t^);
  rewrite(r.f);
  writeln(r.f, 'k');
  writeln(r.f, 'l');
  reset(r.f);
  with r do
    begin
      readln(f);
      write(f^)
    end
end.
`
	if got := runGeneratedInput(t, src, "a\n12\nb\n"); got != "a1bbxyzl" {
		t.Fatalf("got %q", got)
	}
}

// The argument of sqr is evaluated once, so a function in it is called once.
// Pascal names may be those of the runtime, its imports, or Go itself.
func TestNamesDoNotClash(t *testing.T) {
	names := append(runtime.Imports(), "main", "init", "live", "store", "fill", "pad",
		"text1", "rtlive", "string", "len", "func", "panic")
	var b strings.Builder
	b.WriteString("program p(output);\nvar r: real; t: file of integer;\n")
	// Each name is a global variable, or a routine with a local of that name.
	fmt.Fprintf(&b, "%s: integer;\n", strings.Join(names, ", "))
	b.WriteString(`procedure q(a: array [lo..hi: integer] of char);
var u: packed array [1..2] of char;
`)
	fmt.Fprintf(&b, "%s: integer;\n", strings.Join(names, ", "))
	b.WriteString("begin\n  pack(a, 1, u);\n")
	for _, n := range names {
		fmt.Fprintf(&b, "  %s := 1;\n", n)
	}
	fmt.Fprintf(&b, "  write(u, %s:3)\nend;\n", strings.Join(names, "+"))
	b.WriteString("procedure s; var c: array [1..2] of char; begin c[1] := 'o'; c[2] := 'k'; q(c) end;\nbegin\n")
	for _, n := range names {
		fmt.Fprintf(&b, "  %s := 1;\n", n)
	}
	b.WriteString("  r := sin(0.0); rewrite(t); write(t, 1); s;\n")
	fmt.Fprintf(&b, "  writeln(%s:3)\nend.\n", strings.Join(names, "+"))
	want := fmt.Sprintf("ok%3d%3d\n", len(names), len(names))
	if got := runGenerated(t, b.String()); got != want {
		t.Fatalf("got %q want %q", got, want)
	}

	b.Reset()
	b.WriteString("program p(output);\n")
	for _, n := range names {
		fmt.Fprintf(&b, "procedure %s; begin write('.') end;\n", n)
	}
	fmt.Fprintf(&b, "begin %s; writeln end.\n", strings.Join(names, "; "))
	want = strings.Repeat(".", len(names)) + "\n"
	if got := runGenerated(t, b.String()); got != want {
		t.Fatalf("routines: got %q want %q", got, want)
	}
}

func TestSqrEvaluatesOnce(t *testing.T) {
	src := `program p(output);
var n: integer;
function next: integer;
begin
  n := n + 1;
  next := n
end;
begin
  n := 2;
  writeln(sqr(next):1, n:2);
  writeln(sqr(next + 0.5):1:2, n:2)
end.
`
	const want = "9 3\n20.25 4\n"
	if got := runGenerated(t, src); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, err := runOutput(t, src, &Options{Overflow: true}); err != nil || got != want {
		t.Fatalf("with overflow check: got %q want %q, %v", got, want, err)
	}
}

// Standard input that is a pipe cannot go back, so reset has no effect on it.
func TestResetPipedInput(t *testing.T) {
	src := `program p(input, output);
var c: char;
begin
  reset(input);
  read(c);
  write(c);
  reset(input);
  write(input^);
  readln;
  reset(input);
  read(c);
  writeln(c)
end.
`
	if got := runGeneratedInput(t, src, "ab\nc\n"); got != "abc\n" {
		t.Fatalf("got %q", got)
	}
}

func TestFlushPartialLine(t *testing.T) {
	src := `program p(output);
begin
  write('x')
end.
`
	if got := runGenerated(t, src); got != "x" {
		t.Fatalf("got %q", got)
	}
}

func TestDirectFunc(t *testing.T) {
	src := `program p(output);
var n: integer;
procedure inc;
begin
  n := n + 1
end;
procedure outer;
var m: integer;
  procedure inner;
  begin
    m := 4
  end;
begin
  m := 1;
  inner;
  n := m
end;
begin
  outer;
  inc;
  writeln(n:1)
end.
`
	prog := parseSource(t, src)
	out, errs := Generate(prog, nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "func inc(") || !strings.Contains(out, "func outer(") {
		t.Fatalf("routine was not a function\n%s", out)
	}
	if strings.Contains(out, "var inc func") || strings.Contains(out, "var outer func") {
		t.Fatalf("routine is still a function variable\n%s", out)
	}
	if !strings.Contains(out, "inner = func(") {
		t.Fatalf("capturing routine was not a closure\n%s", out)
	}
	if got := runGenerated(t, src); got != "5\n" {
		t.Fatalf("got %q", got)
	}
	same := `program p(output);
procedure a;
  procedure q;
  begin
    writeln(1:1)
  end;
begin
  q
end;
procedure b;
  procedure q;
  begin
    writeln(2:1)
  end;
begin
  q
end;
begin
  a;
  b
end.
`
	if got := runGenerated(t, same); got != "1\n2\n" {
		t.Fatalf("same name: got %q", got)
	}
	mutual := `program p(output);
procedure a(k: integer); forward;
procedure b(k: integer);
begin
  if k > 0 then a(k - 1)
end;
procedure a;
begin
  writeln(k:1);
  if k > 0 then b(k - 1)
end;
begin
  a(2)
end.
`
	if got := runGenerated(t, mutual); got != "2\n0\n" {
		t.Fatalf("mutual: got %q", got)
	}
}

func TestDiscardUnread(t *testing.T) {
	src := `program p(output);
procedure q(a, b: integer);
var c: integer;
begin
  c := a;
  writeln(c:1)
end;
procedure sink;
var n: integer;
begin
  n := 1
end;
procedure outer(i: integer);
  procedure inner(i: integer);
  begin
    writeln(i:1)
  end;
begin
  inner(7)
end;
begin
  q(3, 4);
  sink;
  outer(9)
end.
`
	prog := parseSource(t, src)
	out, errs := Generate(prog, nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if strings.Contains(out, "_ = &") {
		t.Fatalf("address taken to silence an unused name\n%s", out)
	}
	// Go accepts an unused parameter.
	if strings.Contains(out, "_ = a") || strings.Contains(out, "_ = b") || strings.Contains(out, "_ = c") {
		t.Fatalf("a read name was discarded\n%s", out)
	}
	if got := runGenerated(t, src); got != "3\n7\n" {
		t.Fatalf("got %q", got)
	}
}

func TestNestedResultAndFarGoto(t *testing.T) {
	cases := []struct {
		src, want string
	}{
		{`program p(output);
function junk20: integer;
var i: integer;
function inner: integer;
begin
  inner := 12;
  junk20 := 37
end;
begin
  i := inner
end;
begin
  writeln(junk20:1)
end.
`, "37\n"},
		{`program p(output);
label 1;
procedure j;
begin
  goto 1
end;
begin
  j;
  writeln('bad');
  1: writeln('ok')
end.
`, "ok\n"},
	}
	for _, tc := range cases {
		if got := runGenerated(t, tc.src); got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
}

// A goto inside one routine is a Go goto. Go rejects a jump over a declaration
// and a label that is not used, so both must not appear in the output.
func TestLocalGoto(t *testing.T) {
	src := `program p(output);
label 1, 2, 3, 4, 5, 6, 7;
type rec = record x: integer end;
var
  i, n: integer;
  a: array [1..3] of rec;
  s: packed array [1..2] of char;
procedure nested;
label 1, 2;
var k: integer;
  procedure inner;
  label 1;
  begin
    goto 1;
    write('bad');
    1: goto 2
  end;
begin
  k := 0;
  1: k := k + 1;
  if k < 3 then goto 1;
  inner;
  write('bad');
  2: write('k', k:1)
end;
begin
  goto 1;
  with a[1] do x := 9;
  s := 'no';
  for i := 1 to 3 do write('bad');
  1: with a[1] do x := 1;
  for i := 1 to 3 do
    begin
      if i = 2 then goto 2;
      write(i:1);
      2:
    end;
  n := 0;
  repeat
    n := n + 1;
    if n = 2 then goto 3;
    write('r', n:1);
    3:
  until n = 3;
  while true do
    with a[1] do
      begin
        x := x + 1;
        if x > 4 then goto 4
      end;
  4: write('x', a[1].x:1);
  if n = 0 then
  else 6: case n of
    3: begin n := 2; goto 6 end;
    2: write('c')
  end;
  7: nested;
  goto 5;
  write('bad');
  5: writeln
end.
`
	out, errs := Generate(parseSource(t, src), nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "goto l4") || strings.Contains(out, "l7:") {
		t.Fatalf("unexpected labels\n%s", out)
	}
	if got := runGenerated(t, src); got != "13r1r3x5ck3\n" {
		t.Fatalf("got %q", got)
	}
}

// A simple program variable that no routine uses is a local of main.
func TestProgramVariableLocal(t *testing.T) {
	src := `program p(output);
label 9;
type link = ^node; node = record v: integer; next: link end;
var
  i, sum, hidden, used, viavar, unread, inner: integer;
  r: real;
  head: link;
  a: array [1..3] of integer;
procedure add(var x: integer; hidden: integer);
  procedure deep;
  begin
    inner := inner + 1;
    if inner = 3 then goto 9
  end;
begin
  used := used + 1;
  x := x + hidden;
  deep
end;
begin
  sum := 0; hidden := 5; used := 0; viavar := 0; unread := 1; inner := 0;
  r := 0.5;
  new(head);
  head^.v := 7;
  for i := 1 to 3 do a[i] := i;
  for i := 1 to 3 do sum := sum + a[i];
  add(viavar, 2);
  add(viavar, 3);
  write(sum:1, hidden:2, used:2, viavar:2, head^.v:2, r:4:1);
  add(viavar, 4);
  write('bad');
  9: writeln(viavar:2)
end.
`
	out, errs := Generate(parseSource(t, src), nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	globals, main, ok := strings.Cut(out, "func main() {")
	if !ok {
		t.Fatal("no main")
	}
	for _, name := range []string{"i", "sum", "hidden", "viavar", "unread", "r", "head"} {
		if !strings.Contains(main, "\tvar "+name+" ") || strings.Contains(globals, "\nvar "+name+" ") {
			t.Errorf("%s is not a local of main", name)
		}
	}
	for _, name := range []string{"used", "inner", "a"} {
		if !strings.Contains(globals, "\nvar "+name+" ") {
			t.Errorf("%s is not global", name)
		}
	}
	if got := runGenerated(t, src); got != "6 5 2 5 7 0.5 9\n" {
		t.Fatalf("got %q", got)
	}
}

// A goto out of a function takes effect wherever the function is called.
func TestGotoOutOfExpression(t *testing.T) {
	uses := []string{
		"n := f",
		"n := 1 + f * 2",
		"n := h(f)",
		"p(f)",
		"a[f] := 1",
		"write(f)",
		"write(1:f)",
		"if (n = 0) and (f = 1) then n := 0",
		"while f = 1 do n := 0",
		"repeat n := 0 until f = 1",
		"for n := f to 2 do a[1] := 0",
		"for n := 1 to f do a[1] := 0",
		"case f of 1: n := 0 end",
	}
	var b strings.Builder
	b.WriteString(`program p(output);
var a: array [1..2] of integer;
function h(x: integer): integer;
begin
  h := x;
  write('bad')
end;
procedure p(x: integer);
begin
  write('bad', x)
end;
`)
	for i, use := range uses {
		fmt.Fprintf(&b, `procedure t%d;
label 1;
var n: integer;
function f: integer;
begin
  f := 1;
  goto 1
end;
begin
  n := 0;
  %s;
  write('bad');
  1: write('.')
end;
`, i, use)
	}
	b.WriteString("begin\n")
	for i := range uses {
		fmt.Fprintf(&b, "  t%d;\n", i)
	}
	b.WriteString("  writeln\nend.\n")
	want := strings.Repeat(".", len(uses)) + "\n"
	if got := runGenerated(t, b.String()); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// A goto passes through blocks that hold other labels, reaches the right
// activation of a recursive routine, and can go back to an earlier label.
func TestFarGotoTargets(t *testing.T) {
	src := `program p(output);
label 9, 3;
var n: integer;
function back: integer;
begin
  back := 0;
  n := n + 1;
  if n < 3 then goto 3
end;
procedure outer;
label 5;
  procedure jump(k: integer);
  begin
    if k = 1 then goto 5 else goto 9
  end;
begin
  jump(1);
  write('bad');
  5: write('5');
  jump(2);
  write('bad')
end;
procedure rec(k: integer; procedure q);
label 7;
  procedure j;
  begin
    goto 7
  end;
begin
  if k = 0 then q
  else if k = 3 then rec(k - 1, j)
  else rec(k - 1, q);
  write('bad');
  7: write('r', k:1)
end;
procedure none;
begin
end;
begin
  n := 0;
  3: write(n:1);
  n := n + back;
  rec(3, none);
  outer;
  write('bad');
  9: writeln('9')
end.
`
	if got := runGenerated(t, src); got != "012r359\n" {
		t.Fatalf("got %q", got)
	}
}

// A run-time error is not mistaken for a goto.
func TestErrorPassesLabel(t *testing.T) {
	src := `program p(output);
label 9;
var a: array [1..2] of integer; n: integer;
procedure q;
begin
  if n = 0 then goto 9;
  a[n] := 1
end;
begin
  n := 7;
  q;
  9: writeln('bad')
end.
`
	out, err := runOutput(t, src, nil)
	if err == nil || !strings.Contains(err.Error(), "index out of range") || strings.Contains(err.Error(), "bad") {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestLoopRestartsAfterGoto(t *testing.T) {
	// A goto to a label in a loop body must not decide where the next
	// pass starts. The P5 compiler does this in new and dispose:
	// while sy = comma, with goto 1 at the end of the body.
	// n counts the statement the goto skips. k counts arrivals at the label.
	cases := []struct {
		src, want string
	}{
		{`program p(output);
label 1;
var i, n, k: integer;
begin
  i := 0;
  while i < 2 do
    begin
      i := i+1;
      goto 1;
      n := n+1;
      1: k := k+1
    end;
  writeln(i:1);
  writeln(n:1);
  writeln(k:1)
end.
`, "2\n0\n2\n"},
		{`program p(output);
label 1;
var i, n, k: integer;
begin
  i := 0;
  repeat
    i := i+1;
    goto 1;
    n := n+1;
    1: k := k+1
  until i = 2;
  writeln(i:1);
  writeln(n:1);
  writeln(k:1)
end.
`, "2\n0\n2\n"},
		{`program p(output);
label 1;
var i, n, k: integer;
begin
  for i := 1 to 2 do
    begin
      n := n+1;
      goto 1;
      n := n+10;
      1: k := k+1
    end;
  writeln(n:1);
  writeln(k:1)
end.
`, "2\n2\n"},
	}
	for _, tc := range cases {
		if got := runLimited(t, tc.src); got != tc.want {
			t.Fatalf("got %q want %q\n%s", got, tc.want, tc.src)
		}
	}
}

// translate writes the Go program for src into a new module and returns its
// directory.
func translate(t *testing.T, src string, opt *Options) string {
	t.Helper()
	out, errs := Generate(parseSource(t, src), opt)
	if len(errs) > 0 {
		t.Fatal(errs, out)
	}
	dir := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module example\n\ngo 1.18\n", "main.go": out} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// buildGenerated returns the path of the executable for src.
func buildGenerated(t *testing.T, src string) string {
	t.Helper()
	dir := translate(t, src, nil)
	bin := filepath.Join(dir, "p")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func runLimited(t *testing.T, src string) string {
	t.Helper()
	bin := buildGenerated(t, src)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := exec.CommandContext(ctx, bin).CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("program did not finish\n%s", src)
	}
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, got, src)
	}
	return string(got)
}

func runGenerated(t *testing.T, src string) string {
	t.Helper()
	return runGeneratedInput(t, src, "")
}

// runGeneratedInput runs src with input as its standard input.
func runGeneratedInput(t *testing.T, src, input string) string {
	t.Helper()
	got, err := goRun(translate(t, src, nil), input)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, src)
	}
	return got
}

// goRun runs the program in dir. The error includes the output.
func goRun(dir, input string) (string, error) {
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)
	got, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v\n%s", err, got)
	}
	return string(got), nil
}

func TestRangeChecks(t *testing.T) {
	stops := []string{
		`program p; var i: 1..9; begin for i := 0 to 10 do begin end end.`,
		`program p; var a: set of 1..5; begin a := [3, 6] end.`,
		`program p; type e = (one, two, three); var f: file of two..three; begin rewrite(f); write(f, one) end.`,
	}
	for _, src := range stops {
		if err := runOpt(t, src, &Options{Range: true}); err == nil {
			t.Fatalf("completed with range checks:\n%s", src)
		}
	}
	open := []string{
		`program p; var i: 1..9; begin for i := 10 to 0 do begin end end.`,
	}
	for _, src := range open {
		if err := runOpt(t, src, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := runOpt(t, open[0], &Options{Range: true}); err != nil {
		t.Fatal(err)
	}
}

func runOpt(t *testing.T, src string, opt *Options) error {
	t.Helper()
	_, err := runOutput(t, src, opt)
	return err
}

func runOutput(t *testing.T, src string, opt *Options) (string, error) {
	t.Helper()
	return goRun(translate(t, src, opt), "")
}

func TestConstOverflow(t *testing.T) {
	pos := `program p(output);
var i: integer;
begin
  i := (maxint - (maxint div 2)) * 2 + 2;
  if i > 0 then writeln('pos') else writeln('neg')
end.`
	out, errs := Generate(parseSource(t, pos), nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "rtMul(") {
		t.Fatalf("overflow stayed a constant:\n%s", out)
	}
	if got := runGenerated(t, pos); got != "neg\n" {
		t.Fatalf("got %q", got)
	}
	if err := runOpt(t, pos, &Options{Overflow: true}); err == nil {
		t.Fatal("overflow check did not stop")
	}
	neg := `program p(output);
var i: integer;
begin
  i := (-maxint - (-maxint div 2)) * 2 - 2;
  writeln('done')
end.`
	out, errs = Generate(parseSource(t, neg), nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "rtSub(") {
		t.Fatalf("overflow stayed a constant:\n%s", out)
	}
	if err := runOpt(t, neg, nil); err != nil {
		t.Fatal(err)
	}
	fit := `program p(output);
var i: integer;
begin
  i := 1 + 2
end.`
	out, errs = Generate(parseSource(t, fit), nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if strings.Contains(out, "rtAdd(") {
		t.Fatalf("in-range addition was a call:\n%s", out)
	}
}

func TestGenerateSwitches(t *testing.T) {
	src := "program p(output); var n: 1..2; begin n := 1; case n of 1: n := 2 end end."
	got, errs := Generate(parseSource(t, src), &Options{Range: true})
	if len(errs) > 0 {
		t.Fatal(errs, got)
	}
	if !strings.Contains(got, `panic("case")`) || !strings.Contains(got, "rtInRange") {
		t.Fatalf("range switch missing from\n%s", got)
	}
	got, errs = Generate(parseSource(t, "program p(output); var b: boolean; begin b := true and false end."), &Options{CompleteBool: true})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(got, "rtAnd(") {
		t.Fatalf("complete evaluation missing from\n%s", got)
	}
}
