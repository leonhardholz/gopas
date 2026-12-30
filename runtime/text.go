package runtime

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// store is the disk file behind a Pascal file. A file without a name is
// temporary, and tmp is set if it is still to be removed. out is set only for a text file that writes to an
// external writer, such as standard output.
type store struct {
	f    *os.File
	bw   *bufio.Writer
	tmp  bool
	own  bool
	done bool
	ro   bool // the disk file can only be read
}

func remember(s *store) {
	live = append(live, s)
}

// openStore returns s connected to its disk file. trunc replaces the contents.
// An empty name creates a temporary file. foreign is the panic used when s
// already refers to a file this package does not own, such as standard input.
func openStore(s *store, name string, trunc bool, foreign string) *store {
	if s != nil && s.f != nil {
		if !s.own && foreign != "" {
			panic(foreign)
		}
		if s.ro {
			// Only a write opens a file again.
			panic("write to " + name + ": the file is read-only")
		}
		if trunc {
			if err := s.f.Truncate(0); err != nil {
				panic(err)
			}
			if _, err := s.f.Seek(0, io.SeekStart); err != nil {
				panic(err)
			}
		}
		s.bw = bufio.NewWriter(s.f)
		return s
	}
	var (
		f   *os.File
		err error
		tmp bool
		ro  bool
	)
	if name != "" {
		flag := os.O_RDWR
		if trunc {
			flag |= os.O_CREATE | os.O_TRUNC
		}
		f, err = os.OpenFile(name, flag, 0o644)
		if !trunc && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EROFS)) {
			ro = true
			f, err = os.Open(name)
		}
	} else {
		f, err = os.CreateTemp("", "gopas-")
		// A file that is open can be removed at once, except on Windows.
		// Nothing remains then, however the program ends.
		tmp = err == nil && os.Remove(f.Name()) != nil
	}
	if err != nil {
		panic(err)
	}
	s = &store{f: f, bw: bufio.NewWriter(f), tmp: tmp, own: true, ro: ro}
	remember(s)
	return s
}

var live []*store

// Cleanup flushes and closes every disk file opened by this package. A file
// that cannot be written does not keep it from the others.
func Cleanup() {
	if len(live) == 0 {
		return
	}
	defer Cleanup()
	release(live[len(live)-1])
}

// must stops the program when a file cannot be written, as on a full disk.
// A bufio.Writer keeps the first error, so it is enough to test the flush.
func must(err error) {
	if err != nil {
		panic(err)
	}
}

// flush writes what is buffered and ends writing.
func (s *store) flush() {
	if bw := s.bw; bw != nil {
		s.bw = nil
		must(bw.Flush())
	}
}

// release closes s and forgets it. The file opened last is often the first
// to be closed.
func release(s *store) {
	for i := len(live) - 1; i >= 0; i-- {
		if live[i] == s {
			live = append(live[:i], live[i+1:]...)
			s.close()
			return
		}
	}
}

func (s *store) close() {
	if s == nil || s.done {
		return
	}
	s.done = true
	if s.f != nil && s.own {
		defer func() {
			err := s.f.Close()
			if s.tmp {
				os.Remove(s.f.Name())
			}
			must(err)
		}()
	}
	s.flush()
}

// Text is a Pascal text file. Output is standard output and Input is standard input.
// Any other text file is a disk file. Rewrite truncates it and Reset reads it
// from the first byte. Reads and writes go through a buffer.
type Text struct {
	buf      byte // The buffer variable. Use Cur, which loads it.
	name     string
	out      io.Writer
	store    *store
	br       *bufio.Reader
	eof      bool
	gen      bool
	ready    bool
	line     bool
	implicit bool
	past     bool
	saw      bool
	endedNL  bool
	partial  bool // the line being written has no end yet
	prompt   *Text
}

// Output is the program parameter output. Writes are buffered and flushed
// by Ln, Page, and Flush.
func Output() Text { return Text{out: bufio.NewWriter(os.Stdout)} }

// Input is the program parameter input.
func Input() Text {
	t := Text{store: &store{f: os.Stdin}}
	t.br = bufio.NewReader(os.Stdin)
	return t
}

// FlushFirst makes t write what out holds before t waits for input, so that
// a prompt written without a line marker is visible.
func (t *Text) FlushFirst(out *Text) { t.prompt = out }

// Close ends the use of a local file when its routine ends.
func (t *Text) Close() { release(t.store) }

// Bind records the external name of a program parameter.
func (t *Text) Bind(name string) { t.name = name }

// Rewrite empties the file and leaves it ready to write.
// A file connected to an external writer, such as output, stays there.
func (t *Text) Rewrite() {
	t.buf = 0
	t.eof = true
	t.ready = false
	t.line = false
	t.implicit = false
	t.past = false
	t.saw = false
	t.endedNL = false
	t.br = nil
	if t.out != nil {
		t.gen = false
		return
	}
	t.open(true)
	t.gen = true
	t.partial = false
}

// Reset reads the file from the first character. Standard input may be a pipe
// or a terminal, which cannot go back. Reading then continues where it is.
func (t *Text) Reset() {
	if t.store != nil && !t.store.own {
		if _, err := t.store.f.Seek(0, io.SeekStart); err != nil {
			return
		}
	}
	t.ready = false
	t.implicit = false
	t.past = false
	t.line = false
	t.saw = false
	t.endedNL = false
	t.buf = 0
	t.gen = false
	if t.out != nil {
		t.eof = false
		return
	}
	if t.store == nil {
		if t.name == "" {
			t.eof = true
			t.ready = true
			return
		}
		t.open(false)
	}
	t.store.flush()
	if _, err := t.store.f.Seek(0, io.SeekStart); err != nil {
		panic(err)
	}
	t.br = bufio.NewReader(t.store.f)
	t.eof = false
	t.prepare()
}

// open connects t to its disk file. trunc replaces the contents.
func (t *Text) open(trunc bool) {
	t.store = openStore(t.store, t.name, trunc, "rewrite")
}

// Put appends the buffer character. eof must be true.
func (t *Text) Put() {
	if !t.eof {
		panic("put when not eof")
	}
	t.write(string([]byte{t.buf}))
}

// Cur is the buffer variable. The next character is read from the file only
// now, so a program does not wait for input before it needs it.
func (t *Text) Cur() *byte {
	t.prepare()
	return &t.buf
}

// Get advances to the next character. Cur loads it when it is needed.
func (t *Text) Get() {
	t.prepare()
	if t.eof {
		panic("get past eof")
	}
	t.advance()
}

// prepare loads the buffer variable. A line marker is presented as a space.
// A file that does not end with a line marker has one implied line ending
// before end of file.
func (t *Text) prepare() {
	if t.ready || t.gen {
		return
	}
	t.ready = true
	if t.br == nil {
		t.eof = true
		t.line = false
		t.buf = 0
		return
	}
	if t.prompt != nil && t.br.Buffered() == 0 {
		t.prompt.Flush()
	}
	b, err := t.br.ReadByte()
	if err != nil {
		if t.saw && !t.endedNL && !t.past {
			t.eof = false
			t.line = true
			t.buf = ' '
			t.implicit = true
			return
		}
		t.eof = true
		t.line = false
		t.buf = 0
		t.implicit = false
		return
	}
	if b == '\r' {
		// A file from Windows ends a line with two characters.
		if next, err := t.br.Peek(1); err == nil && next[0] == '\n' {
			b, _ = t.br.ReadByte()
		}
	}
	t.saw = true
	t.endedNL = b == '\n'
	t.eof = false
	t.implicit = false
	if b == '\n' {
		t.line = true
		t.buf = ' '
		return
	}
	t.line = false
	t.buf = b
}

func (t *Text) advance() {
	if t.implicit {
		t.implicit = false
		t.past = true
	}
	t.ready = false
}

func (t *Text) write(s string) {
	if s != "" {
		t.partial = s[len(s)-1] != '\n'
	}
	if t.out != nil {
		io.WriteString(t.out, s)
		return
	}
	if t.store == nil || t.store.bw == nil {
		panic("write to a file without rewrite")
	}
	t.store.bw.WriteString(s)
	t.gen = true
	t.eof = true
}

// Ln ends the current line. An external writer is flushed so the line appears.
func (t *Text) Ln() {
	t.write("\n")
	if t.out != nil {
		t.Flush()
	}
}

// Page ends the line being written and writes a form feed, which is not part of
// a line: ISO 7185, 6.9.5. An external writer is flushed.
func (t *Text) Page() {
	if t.partial {
		t.write("\n")
	}
	t.write("\f")
	t.partial = false
	if t.out != nil {
		t.Flush()
	}
}

// Flush writes any buffered output.
func (t *Text) Flush() {
	if f, ok := t.out.(interface{ Flush() error }); ok {
		must(f.Flush())
	}
	if t.store != nil && t.store.bw != nil {
		must(t.store.bw.Flush())
	}
}

// Eof reports whether the text file is exhausted.
func (t *Text) Eof() bool {
	if !t.gen {
		t.prepare()
	}
	return t.eof
}

// Eoln reports whether the file is at the end of a line.
// End of file is also end of line, so a read loop stops instead of waiting.
func (t *Text) Eoln() bool {
	if t.gen {
		return t.eof
	}
	t.prepare()
	return t.eof || t.line
}

// WriteInt writes n in a field of width columns. A negative width selects the
// default of 11. A value longer than width is written in full.
func (t *Text) WriteInt(n int, width int) {
	if width < 0 {
		width = 11
	}
	t.write(pad(strconv.FormatInt(int64(n), 10), width, false))
}

// WriteReal writes x. A negative frac selects scientific notation and a
// default width of 29. A non-negative frac selects fixed point with that
// many digits after the point.
//
// Scientific form uses 17 significant digits. When a width is given and that
// form is longer, fewer digits are used so the text fits, down to one digit
// on each side of the point. A width too small for that shortest form is
// ignored. Fixed point keeps the requested fraction digits and grows the
// field when the integer part needs more room.
func (t *Text) WriteReal(x float64, width, frac int) {
	if frac >= 0 {
		s := formatReal(abs(x), 'f', frac)
		if x < 0 && strings.Trim(s, "0.") != "" {
			s = "-" + strings.TrimPrefix(s, "+")
		}
		if width < 0 {
			width = len(s)
		}
		t.write(pad(s, width, false))
		return
	}
	if width < 0 {
		width = 29
	}
	t.write(pad(fitScientific(x, width), width, false))
}

// fitScientific prints x in floating form. A non-negative value begins with
// a blank where a minus sign would be. At most 17 significant digits are
// used, and fewer when that is what fits in width. A width too small for
// one digit on each side of the point is ignored.
func fitScientific(x float64, width int) string {
	const full = 16
	sign := byte(' ')
	ax := abs(x)
	if x < 0 {
		sign = '-'
	}
	// The sign, a digit, the point and an exponent such as E+00 take 7 columns.
	prec := width - 7
	if prec > full {
		prec = full
	}
	if prec < 1 {
		prec = 1
	}
	s := signedSci(ax, prec, sign)
	for len(s) > width && prec > 1 {
		prec--
		s = signedSci(ax, prec, sign)
	}
	return s
}

func signedSci(ax float64, prec int, sign byte) string {
	return string(sign) + formatReal(ax, 'E', prec)
}

// abs is without the sign of a negative zero, too.
func abs(x float64) float64 {
	if x > 0 {
		return x
	}
	return 0 - x
}

// formatReal is strconv.FormatFloat for ax >= 0, but a value that lies in the
// middle is rounded up as in ISO 7185, 6.9.3.4, and not to the even digit.
func formatReal(ax float64, format byte, prec int) string {
	digits := func(prec int) string {
		s, _, _ := strings.Cut(strconv.FormatFloat(ax, format, prec, 64), "E")
		return s
	}
	const more = 60
	if s := digits(prec + 1); strings.HasSuffix(s, "5") && digits(prec+1+more) == s+strings.Repeat("0", more) {
		ax += ax * 0x1p-52 // the next larger value
	}
	return strconv.FormatFloat(ax, format, prec, 64)
}

// WriteBool writes TRUE or FALSE. A negative width selects the default of 5.
// The field is exactly width columns, padded on the left or cut on the right.
func (t *Text) WriteBool(b bool, width int) {
	s := "FALSE"
	if b {
		s = "TRUE"
	}
	if width < 0 {
		width = 5
	}
	t.write(pad(s, width, true))
}

// WriteChar writes c. A negative width selects the default of 1.
// The field is exactly width columns.
func (t *Text) WriteChar(c byte, width int) {
	if width < 0 {
		width = 1
	}
	t.write(pad(string([]byte{c}), width, true))
}

// WriteStr writes s. A negative width selects the length of s.
// The field is exactly width columns.
func (t *Text) WriteStr(s string, width int) {
	if width < 0 {
		width = len(s)
	}
	t.write(pad(s, width, true))
}

func pad(s string, width int, exact bool) string {
	if width < 0 {
		return s
	}
	if len(s) >= width {
		if exact {
			return s[:width]
		}
		return s
	}
	return strings.Repeat(" ", width-len(s)) + s
}

// ReadChar returns the current character and advances.
// It does not load the character after it, which may still have to be typed.
// At the end of a line the character is a space, not the line marker.
func (t *Text) ReadChar() byte {
	t.prepare()
	if t.eof {
		panic("read past eof")
	}
	c := t.buf
	t.advance()
	return c
}

// ReadInt reads an integer, skipping leading spaces and line breaks.
func (t *Text) ReadInt() int {
	const most = int(^uint(0) >> 1)
	t.skipBlank()
	sign := t.sign(nil)
	n, found := 0, false
	for t.prepare(); !t.eof && t.buf >= '0' && t.buf <= '9'; t.prepare() {
		d := int(t.buf - '0')
		if n > most/10 || n*10 > most-d {
			b := t.digits(strconv.AppendInt(sign, int64(n), 10))
			panic("read: " + string(b) + " is not in -maxint..maxint")
		}
		n = n*10 + d
		found = true
		t.advance()
	}
	if !found {
		t.badNumber(sign, "an integer")
	}
	if len(sign) > 0 && sign[0] == '-' {
		return -n
	}
	return n
}

// ReadReal reads a real, skipping leading spaces and line breaks.
func (t *Text) ReadReal() float64 {
	t.skipBlank()
	b := t.sign(nil)
	b = t.digits(b)
	// A point or an e belongs to the number only when digits follow:
	// ISO 7185, 6.9.1.
	if t.next('.') && t.digitAhead(false) {
		b = t.digits(t.take(b))
	}
	if len(b) > 0 && (t.next('e') || t.next('E')) && t.digitAhead(true) {
		b = t.digits(t.sign(t.take(b)))
	}
	s := string(b)
	x, err := strconv.ParseFloat(s, 64)
	switch {
	case errors.Is(err, strconv.ErrRange):
		panic("read: " + s + " is too large for a real")
	case err != nil:
		t.badNumber(b, "a real")
	}
	return x
}

// next reports that c is the next character of the line.
func (t *Text) next(c byte) bool {
	t.prepare()
	return !t.eof && !t.line && t.buf == c
}

// digitAhead reports whether a digit is behind the next character, also after
// a sign if signed is set. It does not wait for more than the current line.
func (t *Text) digitAhead(signed bool) bool {
	b, _ := t.br.Peek(1)
	if signed && len(b) > 0 && (b[0] == '+' || b[0] == '-') {
		b, _ = t.br.Peek(2)
		b = b[1:]
	}
	return len(b) > 0 && b[0] >= '0' && b[0] <= '9'
}

// take appends the next character to b and moves past it.
func (t *Text) take(b []byte) []byte {
	t.prepare()
	b = append(b, t.buf)
	t.advance()
	return b
}

func (t *Text) sign(b []byte) []byte {
	if t.next('+') || t.next('-') {
		b = t.take(b)
	}
	return b
}

func (t *Text) digits(b []byte) []byte {
	for t.prepare(); !t.eof && t.buf >= '0' && t.buf <= '9'; t.prepare() {
		b = t.take(b)
	}
	return b
}

// badNumber stops the program. b was read, and the rest of the word is added
// to it for the message.
func (t *Text) badNumber(b []byte, want string) {
	for t.prepare(); !t.eof && !t.line && t.buf != ' ' && t.buf != '\t' && len(b) < 20; t.prepare() {
		b = t.take(b)
	}
	if len(b) == 0 {
		panic("read: end of file, but " + want + " is expected")
	}
	panic("read: " + strconv.Quote(string(b)) + " is not " + want)
}

func (t *Text) skipBlank() {
	for {
		t.prepare()
		if t.eof || (!t.line && t.buf != ' ' && t.buf != '\t') {
			return
		}
		t.advance()
	}
}

// ReadLn skips the rest of the current line, including its line marker.
func (t *Text) ReadLn() {
	if t.gen {
		return
	}
	for {
		t.prepare()
		if t.eof {
			return
		}
		marker := t.line
		t.advance()
		if marker {
			return
		}
	}
}
