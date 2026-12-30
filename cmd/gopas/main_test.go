package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTranslateHello(t *testing.T) {
	src, err := translate(filepath.Join("..", "..", "testdata", "ok", "hello.pas"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(src, "package main") || !strings.Contains(src, "Hello") || strings.Contains(src, "gopas/runtime") {
		t.Fatalf("generated source:\n%s", src)
	}
}

func TestTranslateRejects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.pas")
	if err := os.WriteFile(path, []byte("program p(output); begin n := 1 end."), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := translate(path, nil)
	if err == nil {
		t.Fatal("expected errors")
	}
	got := err.Error()
	want := path + ":1:26: 104: identifier 'n' not declared\nprogram p(output); begin n := 1 end.\n                         ^"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestTranslateSyntax(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.pas")
	src := "program p(output); begin $ end."
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := translate(path, nil)
	if err == nil {
		t.Fatal("expected a syntax error")
	}
	got := err.Error()
	if !strings.Contains(got, path+":1:26: 6: expected") {
		t.Fatalf("got\n%s", got)
	}
	if !strings.Contains(got, "\nprogram p(output); begin $ end.\n                         ^") {
		t.Fatalf("got\n%s", got)
	}
}

func TestEmit(t *testing.T) {
	out := filepath.Join(t.TempDir(), "main.go")
	hello := filepath.Join("..", "..", "testdata", "ok", "hello.pas")
	if err := run([]string{"-o", out, hello}, stdio{}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "package main") {
		t.Fatalf("wrote:\n%s", b)
	}
}

func TestBuildHello(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "hello")
	hello := filepath.Join("..", "..", "testdata", "ok", "hello.pas")
	if err := run([]string{"-b", bin, hello}, stdio{}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if string(out) != "Hello\n" {
		t.Fatalf("output %q", out)
	}
}

func TestRunHello(t *testing.T) {
	var out bytes.Buffer
	hello := filepath.Join("..", "..", "testdata", "ok", "hello.pas")
	err := run([]string{hello}, stdio{in: strings.NewReader(""), out: &out, errOut: &out})
	if err != nil {
		t.Fatal(err, out.String())
	}
	if out.String() != "Hello\n" {
		t.Fatalf("output %q", out.String())
	}
}

// The module of a program is not part of the user's workspace.
func TestBuildInWorkspace(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "go.work")
	if err := os.WriteFile(work, []byte("go 1.18\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", work)
	hello := filepath.Join("..", "..", "testdata", "ok", "hello.pas")
	if err := run([]string{"-b", filepath.Join(dir, "hello"), hello}, stdio{}); err != nil {
		t.Error(err)
	}
}

func TestRunUsesCurrentDirectory(t *testing.T) {
	path := writePascal(t, `program t(dat, res);
var dat, res: text; c: char;
begin reset(dat); read(dat, c); rewrite(res); writeln(res, c) end.
`)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "dat"), []byte("q\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	var out bytes.Buffer
	if err := run([]string{path}, stdio{out: &out, errOut: &out}); err != nil {
		t.Fatal(err, out.String())
	}
	got, err := os.ReadFile(filepath.Join(dir, "res"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "q\n" {
		t.Fatalf("file %q", got)
	}
}

func TestRunExitStatus(t *testing.T) {
	path := writePascal(t, `program t;
var z: integer;
begin z := 0; z := 1 div z end.
`)
	var out bytes.Buffer
	err := run([]string{path}, stdio{out: &out, errOut: &out})
	var status exitStatus
	if !errors.As(err, &status) || status.code != 2 {
		t.Fatalf("got %v, want exit status 2\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "exit status") {
		t.Fatalf("output of the go command:\n%s", out.String())
	}
}

// TestRunSignal ends gopas while the program loops. The program has to end
// too, and the temporary module has to go.
func TestRunSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no signals between processes")
	}
	path := writePascal(t, `program t(res);
var res: text;
begin rewrite(res); while true do end.
`)
	bin := filepath.Join(t.TempDir(), "gopas")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	dir, tmp := t.TempDir(), t.TempDir()
	cmd := exec.Command(bin, path)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOTMPDIR="+tmp)
	// Wait returns when the program has closed this pipe as well.
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, "res")); err == nil {
			break
		}
		if i == 1200 {
			cmd.Process.Kill()
			t.Fatal("the program did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the program is still running")
	}
	if code := cmd.ProcessState.ExitCode(); code != 128+int(syscall.SIGTERM) {
		t.Errorf("exit status %d\n%s", code, out.String())
	}
	left, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("%s is left", left[0].Name())
	}
}

// writePascal writes src to a file and returns its absolute path.
func writePascal(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.pas")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// The mark is below the character, also after a tab or an umlaut.
func TestCaret(t *testing.T) {
	for _, tc := range []struct {
		line, shown string
		col, mark   int
	}{
		{"abc", "abc", 2, 1}, {"\tab", "        ab", 2, 8}, {"ü\tx", "ü       x", 3, 8},
		{"{ üü } x", "{ üü } x", 8, 7}, {"\xfc x", "\xfc x", 3, 2}, {"ü", "ü", 9, 1}, {"", "", 1, 0},
	} {
		shown, mark := caret(tc.line, tc.col)
		if shown != tc.shown || mark != strings.Repeat(" ", tc.mark)+"^" {
			t.Errorf("caret(%q, %d) = %q, %q", tc.line, tc.col, shown, mark)
		}
	}
}

// gopas itself and the runtime have to build where an int has 32 bits.
func TestVet32Bit(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles the standard library")
	}
	cmd := exec.Command("go", "vet", "./...")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "GOARCH=386")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A label that is too large is one error each time, and nothing else.
func TestLabelOutOfRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.pas")
	src := "program p; label 10000, 1;\nbegin goto 10000; 1: end.\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := translate(path, nil)
	if err == nil || strings.Count(err.Error(), "205: label out of range") != 2 || strings.Contains(err.Error(), "syntax error") {
		t.Fatal(err)
	}
}
