package runtime

import (
	"os"
	"strings"
)

// Stop reports a run-time error in one line and ends the program with the
// exit status of a Go panic. main defers it before anything else, so the
// output and the files are complete by then.
func Stop() {
	v := recover()
	if v == nil {
		return
	}
	msg := "unknown"
	switch v := v.(type) {
	case string:
		msg = v
	case error:
		msg = strings.TrimPrefix(v.Error(), "runtime error: ")
	}
	// Go counts an index from 0, so its numbers are not those of the program.
	if strings.HasPrefix(msg, "index out of range [") {
		msg = "index out of range"
	}
	switch {
	case strings.Contains(msg, "nil pointer"):
		msg = "the pointer is nil or undefined"
	case msg == "integer divide by zero":
		msg = "division by zero"
	}
	os.Stderr.WriteString("runtime error: " + msg + "\n")
	os.Exit(2)
}
