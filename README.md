# gopas

gopas translates Standard Pascal (ISO 7185:1990) into Go. The output is a single Go file that needs only the standard library, so an old Pascal program builds wherever Go does.

A variant record and a function that uses it

```pascal
type
  kind = (circle, rectangle);
  shape = record
    name: char;
    case tag: kind of
      circle: (radius: real);
      rectangle: (width, height: real)
  end;

function area(var s: shape): real;
begin
  with s do
    case tag of
      circle: area := 3.14159 * radius * radius;
      rectangle: area := width * height
    end
end;
```

become a struct and a switch:

```go
type (
	kind  int64
	shape struct {
		name   uint8
		tag    kind
		radius float64
		width  float64
		height float64
	}
)

const (
	circle kind = iota
	rectangle
)

func area(s *shape) float64 {
	var _res0 float64
	_t0 := s
	switch _t0.tag {
	case circle:
		_res0 = 3.14159 * _t0.radius * _t0.radius
	case rectangle:
		_res0 = _t0.width * _t0.height
	}
	return _res0
}
```

The [online copy of the standard](https://www.cs.utexas.edu/users/novak/iso7185.pdf) cannot be part of this repository because of its copyright. Section numbers such as 6.9.3.4 in comments and commit messages refer to it.

It covers the language at Level 0 and Level 1, with the exceptions in [COMPLIANCE.md](COMPLIANCE.md): nested procedures, non-local `goto`, variant records, sets, file buffers and conformant arrays. It is tested against the complete Pascal Validation Suite, version 5.7.

## Try it

```
go install github.com/leonhardholz/gopas/cmd/gopas@latest
gopas hello.pas
```

Go must be installed to run gopas as well, because it uses the Go compiler to build the translated program. Turbo Pascal and Delphi extensions are not supported.

## Examples

The programs in `examples` each show a part of the language:

- `queens.pas` solves the eight queens puzzle with recursion and sets.
- `words.pas` counts the words of a text in a binary tree of records and pointers.
- `calc.pas` is a calculator with nested functions. After an error, a `goto` leaves all of them at once.
- `equations.pas` solves linear equations of any size with conformant arrays.
- `mergesort.pas` sorts numbers with temporary files and their buffer variables.
- `life.pas` plays the Game of Life with an array of booleans and a `case` statement.

Three of them read their input:

```
gopas examples/queens.pas
gopas examples/words.pas < README.md
gopas -b calc examples/calc.pas
./calc < examples/calc.in
```

A larger program is the [Star Trek game](https://github.com/samiam95124/Pascal-P6/blob/master/sample_programs/startrek.pas) that comes with Pascal-P6. gopas translates it without a change.

## Build

Go 1.18 or later.

```
go build -o gopas ./cmd/gopas
```

`make gopas` does the same.

## Usage

```
gopas file.pas
gopas -o main.go file.pas
gopas -b hello file.pas
```

The first form translates the program and runs it in the current directory. `-o` writes the Go source instead, and `-o -` writes that source to standard output. `-b` writes an executable to the given path and does not run it. `-o` and `-b` cannot be used together.

The defaults are short-circuit `and` and `or`, no overflow check, no range check, and `dispose` of a pointer variable.

- `-complete` evaluates both operands of `and` and `or`.
- `-overflow` stops the program when integer arithmetic overflows.
- `-range` stops when a value is outside its range, a `case` has no matching label, or a width in `write` is less than 1.
- `-disposeexpr` has no effect any more. `dispose` always allows a pointer expression, as the standard does.

The options only add checks. None of them turns off a safety check of Go. For example, an index outside an array always stops the program.

## Translation

`integer` is a Go `int`, `real` is `float64`, `char` is a byte, and `boolean` is `bool`. An array is a Go array. A set is a bit vector of the ordinals 0 through 255. A nested routine is a Go function, or a closure when it uses an enclosing variable. A `goto` inside a routine is a Go `goto`. One out of a routine is a panic that the block with the label recovers. A simple program variable that no routine uses is a local variable of `main`, and any other is global. The runtime is copied into the generated program. `input` and `output` are standard input and standard output. `reset(input)` goes back to the start of a redirected file. It has no effect on a pipe or a terminal.

## What the translation does not carry out

`packed` does not change the layout. A packed array, record, set, or file uses the same storage as the unpacked form. The checker still treats them as different where the standard does, except that a packed and an unpacked set can be assigned to each other. `pack` and `unpack` still copy elements.

A variant record stores every field of every variant at once. The variants do not overlap. `new(p, c1, …, cn)` and `dispose(p, c1, …, cn)` check that the constants select a variant, then allocate or clear the pointer as `new(p)` and `dispose(p)` do. The constants are not written into the tag.

`dispose` does not free the record. It sets the pointer variable to nil, and the Go garbage collector reclaims the storage. Disposing a pointer that a `with` statement is using stops the program.

A subrange is stored as its host type. Without `-range`, a value outside the subrange is kept. An index outside a Go array still stops the program, because the array has a fixed length.

In a file of any type but `text`, a `char` or a `boolean` takes one byte, and an integer or a real eight bytes, the lowest first.

A pointer in a file is the address only, as in Free Pascal. It is valid as long as the same program also keeps the pointer in a variable, because Go frees memory that no variable points to.

A run-time error is reported in one line on standard error, such as `runtime error: index out of range`, and the exit status is 2. Recursion without an end is reported by Go itself, with a stack trace.

## Benchmarks

Both sides used the sources in `testdata/bench`. Free Pascal 3.2.2 was built with `-Miso -O3`. Compare gopas with Free Pascal on the same machine only: the two machines differ in processor, clock and cooling.

AMD Ryzen 7 5700U laptop, one run of about a second, with an earlier gopas that translated `goto` and program variables to slower code:

| Program | gopas | Free Pascal |
| --- | --- | --- |
| Whetstone | 2080 MWIPS (1.01 s) | 1736 MWIPS (1.21 s) |
| Dhrystone | 15.5 million/s (1.06 s) | 5.56 million/s (2.97 s) |

Raspberry Pi 3 Model B+ (ARM, 1.4 GHz), Dhrystone with 5 million runs:

| Program | gopas | Free Pascal |
| --- | --- | --- |
| Whetstone | 816 MWIPS (2.57 s) | 582 MWIPS (3.61 s) |
| Dhrystone | 4.24 million/s (1.18 s) | 1.02 million/s (4.92 s) |

The Raspberry Pi figures are the median of seven runs on an otherwise idle system. The programs took turns, each run started below 58 °C, and the processor stayed at its full clock.

`go test -count=1 -v -run 'TestWhetstone|TestDhrystone' ./cmd/gopas` repeats the gopas measurement. Run it on an idle machine. A laptop should be plugged in and cool.

### Why Gopas is Faster

Whetstone is mostly floating-point arithmetic, and there the difference is smaller. Dhrystone also compares and copies text and calls many small procedures. Its difference comes from these points, the largest first:

- **Comparing packed arrays of char.** Free Pascal copies both arrays into short strings and compares those. gopas compares the arrays directly.
- **Assigning string constants.** Free Pascal calls a general copy routine. In the translated program, the Go compiler copies the few bytes in place.
- **Inlining.** The Go compiler inserts small procedures where they are called. Free Pascal calls them.

## Tests

```
make test
```

This runs `go test ./...`.

`testdata/pvs` is the Pascal Validation Suite, version 5.7, copyright the British Standards Institution. It is included so the translator can be checked against ISO 7185. Running it here is not a validation by BSI or by anyone else, and the result is for the whole suite.

A conformance program must run and report PASS. The empty program is the exception and prints nothing. A deviance or extension program must be rejected before it finishes. An error-handling pretest must run; the error itself may be left undetected. An implementation-defined or implementation-dependent program must run.

`testdata/p5` is the P5 Pascal-P test suite. A test of a designated error that the standard allows an implementation to leave unreported is skipped.

## Limits

gopas implements the language of ISO 7185:1990 at level 1 and rejects a program that depends on an extension from another compiler. [COMPLIANCE.md](COMPLIANCE.md) lists the exceptions, the errors that are not reported, and what the standard leaves to the implementation.

`integer` is Go's `int`. `maxint` is the largest value of that type, and the smallest integer is `-maxint - 1`. On a 64-bit machine `maxint` is 9223372036854775807, on a 32-bit machine 2147483647. An integer operation that overflows wraps within that range. With `-overflow`, the program stops instead.

`div` truncates toward zero, so `(-7) div 2` is `-3`. `mod` with a positive divisor returns a remainder in `0` through `divisor - 1`, so `(-7) mod 2` is `1`. Division by zero stops the program, as does `mod` with a zero or negative divisor. Real division also stops on a zero divisor.

`real` is a 64-bit floating-point number on every machine. A file has the same form on every machine, too. `read` stops the program when an integer in it is too large for the machine.

The standard leaves the value of a fresh variable undefined. gopas sets it to zero: a number is 0, a boolean is false, a character is `chr(0)`, a pointer is nil, and every component of an array, record, or set is zero in the same way.

A character is a byte. A program can have any encoding that contains ASCII, and gopas does not convert it: a string has the bytes that the program file has, and text is read and written unchanged. In Latin-1 or an old DOS encoding `'ü'` is a `char`. In UTF-8 it is several bytes, and so a string of length 2. A byte order mark at the start of the program and a Ctrl-Z at its end are ignored.

A line of a text file ends with a line feed, or with a carriage return and a line feed as on Windows. `write` always ends it with a line feed.

`eoln(f)` is true when the text file `f` is at the end of a line, and also when it is at the end of the file. A loop that reads until end of line therefore stops at the end of the file as well.

`read` of an integer or a real stops the program when there is no number, at the end of the file, and when the number is too large. After the last number of a file the line end is still to be read, so `while not eof do read(n)` stops with that error. Use `readln(n)` there.

`write` of a real with no fraction width uses scientific notation with an exponent of three digits, such as `1.2500000000000000E+001`. A larger width gives more digits. A fraction width selects fixed point with that many digits after the decimal point. When the total width is omitted, an integer uses 11 columns, a real in scientific form uses 24, a boolean uses 5 (`TRUE` or `FALSE`), a character uses 1, and a string uses its own length. A value longer than the requested width is written in full, except a boolean or a string, which is cut to fit.

A violation of a language rule is reported and the program is not run. A designated error is a situation the standard lists as an error and allows an implementation to leave undetected. gopas may let such a program continue, and [COMPLIANCE.md](COMPLIANCE.md) says for each error what happens. Storing a value outside a subrange is one of these: the value is kept, unless `-range` is set, in which case the program stops. An index outside an array still stops the program, because a Go array has a fixed length.

## License

gopas is released under the MIT License, see `LICENSE`. The third-party programs in `testdata/pvs`, `testdata/p5` and `testdata/bench` are not covered by it and keep their own terms.
