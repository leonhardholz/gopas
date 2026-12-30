# Compliance with ISO 7185

ISO 7185:1990 requires that a processor for Pascal comes with a document about its compliance (section 5.1). This is the document for gopas. Numbers such as 6.4.3.4 are sections of the standard, and D.1 to D.60 are the errors listed in its Annex D. The README links to an online copy.

## Compliance statement

gopas complies with the requirements of level 1 of ISO/IEC 7185, with the following exceptions:

- The values of a set must have ordinal numbers from 0 to 255 (6.4.3.4). `set of integer` and `set of -5..5` are rejected. A set constructor with a value outside this range stops the program.
- `read` does not accept a string variable. 6.9.1 a) allows one, but does not define what is read.
- A program is rejected when gopas finds an error during the translation, such as a constant that is assigned to a subrange without this value. This is so even if the program would never execute the statement (5.1 f).
- gopas does not report the use of the extensions and of the implementation-dependent features below (5.1 h and i).

## Errors

The standard calls some situations an error, for example an index outside an array, and allows a processor not to report them. The message `runtime error: …` goes to standard error, and the program stops.

### Errors that are always reported

| Situation | Number |
| --- | --- |
| An index is outside the array, also in `pack` and `unpack` | D.1, D.26, D.28, D.29, D.31 |
| A pointer that is nil, or that never had a value, is used or disposed of | D.3, D.4, D.23, D.24 |
| `put`, `write`, `writeln` or `page` without a `rewrite` before it | D.9, D.10, D.11 |
| `get` or `read` while the file is being written, without a `reset`, or at the end of the file | D.14, D.15, D.16, D.57 |
| `ln` of a number that is not positive, `sqrt` of a negative number | D.33, D.34 |
| The result of `trunc` or `round` is too large for an integer | D.35, D.36 |
| Division by zero, `mod` with a divisor that is not positive | D.44, D.45, D.46 |
| `read` finds no number, or an integer that is too large | D.54, D.55, D.56 |
| The file of a program parameter cannot be opened | D.59 |

### Errors that are reported with an option

With `-range`:

| Situation | Number |
| --- | --- |
| A value or a set does not fit the subrange of a variable, a value parameter, a file component or a `for` variable | D.7, D.8, D.17, D.18, D.49, D.50, D.52, D.53, D.55 |
| `chr`, `succ` or `pred` has no result | D.37, D.38, D.39 |
| No label of a `case` statement has the value | D.51 |
| A field width or a number of digits in `write` is less than 1 | D.58 |
| The bounds of a conformant array do not fit the index type of the parameter | D.60 |

With `-overflow`:

| Situation | Number |
| --- | --- |
| The result of an integer operation or of `sqr` is too large | D.32, D.47 |

Without the option, the program continues: a value is stored as it is, `chr` keeps the lowest eight bits, a `case` statement without the label does nothing, a number with a width of 0 is written without spaces, a negative width means the default width, a negative number of digits means the floating-point form, a character, a boolean or a string with a width of 0 is not written, and an integer wraps around.

### Errors that are not reported

| Situation | Number | What happens |
| --- | --- | --- |
| A field of a variant that is not active is used | D.2 | Every variant has its own storage. The field has the value that it was given last, or zero. |
| A variable is disposed of while a variable parameter refers to it. In a `with` statement this is reported. | D.5 | The variable parameter can still be used. |
| A file is changed while a `with` statement or a variable parameter refers to its buffer variable | D.6 | The reference is still to the buffer variable. |
| `put` with an undefined buffer variable | D.12 | The last value of the buffer variable is written. |
| `reset` of a file that was never written and is not a program parameter | D.13 | The file is empty. |
| `readln` while the file is being written, without a `reset`, or at the end of the file | D.14, D.15, D.16 | Nothing. |
| A variable from `new(p, c1, …, cn)` gets a different variant, is used as a whole, or is disposed of with other constants or none | D.19, D.20, D.21, D.22, D.25 | It has all variants, as a variable from `new(p)`. |
| A pointer is used or disposed of after the variable was disposed of through another pointer | D.4, D.24 | The variable still exists. |
| `sqr` of a real is too large. The same is true of other calculations with reals. | D.32 | The result is infinite and is written as `+Inf`. |
| `eof` or `eoln` of a file that was never opened | D.40, D.41 | A text file is at its end, any other file is not. |
| `eoln` at the end of the file | D.42 | The result is true. |
| A variable without a value is used, also in `pack` and `unpack`, or a function has no result | D.27, D.30, D.43, D.48 | The value is zero, false, `chr(0)`, nil or the empty set. |
| `read` of a real that begins with a point, such as `.5` | D.56 | The number is read as 0.5. |

Recursion without an end is reported by Go itself, and output that was not written yet is lost.

## Implementation-defined features

| Feature | In gopas | Number |
| --- | --- | --- |
| Characters in a string | The bytes in the program file | E.1 |
| Alternative symbols | `^` and `@`, `[ ]` and `(. .)`, `{ }` and `(* *)` are all provided | E.2 |
| Values of `real` | 64-bit numbers of IEEE 754 | E.3 |
| Values of `char` | The 256 values of a byte, `chr(0)` to `chr(255)` | E.4, E.5 |
| Characters prohibited from text files | `chr(10)`, and `chr(13)` directly before the end of a line | E.6 |
| When a file operation takes place | A component of a text file is read when the program needs it, of any other file at once. Disk files are written in blocks. `output` is written at `writeln` and `page`, before the program waits for `input`, and at the end. | E.7 |
| `maxint` | 9223372036854775807, on a 32-bit machine 2147483647 | E.8 |
| Accuracy of real operations | An operation is rounded to the nearest `real`. On some processors Go calculates `x * y + z` in one step, which is more accurate. The functions are those of the Go package `math`. | E.9 |
| Default width of an integer | 11 | E.10 |
| Default width of a real | 24 | E.11 |
| Default width of a boolean | 5 | E.12 |
| Digits of the exponent | 3 | E.13 |
| Exponent character | `E` | E.14 |
| Boolean values in the output | `TRUE` and `FALSE` | E.15 |
| `page` | Ends a line that was begun, then writes a form feed, `chr(12)` | E.16 |
| A file that is a program parameter | The file with this name in the current directory, in lower case and without an extension | E.17 |
| `reset(input)` | Goes back to the start of a redirected file. No effect on a pipe or a terminal | E.18 |
| `rewrite(input)` | Stops the program | E.18 |
| `reset(output)`, `rewrite(output)` | No effect | E.18 |

## Implementation-dependent features

A program that relies on one of these can behave differently with another processor, or with another version of gopas or Go.

- `chr(10)` written to a text file ends the line there, and `chr(13)` directly before the end of a line is lost when the file is read (F.1).
- Index expressions, operands, members of a set, parameters and the two sides of an assignment are usually evaluated from left to right (F.2 to F.8). `and` and `or` do not evaluate the second operand when the first decides the result, except with `-complete`.
- `page` leaves a `chr(12)` in the file, which is read like any other character (F.9).
- A program parameter that is not a file is an ordinary variable (F.10).

## Extensions

These are extensions to Pascal as specified by ISO/IEC 7185:

- A packed set can be assigned to a variable of the unpacked set type, or be passed to a value parameter of it, and the other way round (6.4.5).
- Tabs are allowed between the tokens of a program, and before a number that is read.
- A byte order mark at the start of a program and a Ctrl-Z at its end are ignored.
