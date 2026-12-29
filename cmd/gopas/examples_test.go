package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExamples runs each program in examples. x.in is the input of x.pas, if
// it has one, and x.out is the output.
func TestExamples(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "examples", "*.pas"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no examples: %v", err)
	}
	for _, path := range paths {
		base := strings.TrimSuffix(path, ".pas")
		t.Run(filepath.Base(base), func(t *testing.T) {
			in, err := os.ReadFile(base + ".in")
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			want, err := os.ReadFile(base + ".out")
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := run([]string{path}, stdio{in: bytes.NewReader(in), out: &out, errOut: &out}); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			if out.String() != string(want) {
				t.Errorf("got\n%s\nwant\n%s", out.String(), want)
			}
		})
	}
}
