package headless

import (
	"bytes"
	"io"
	"os"
	"testing"
)

func TestProgressIsSilentWhenTheWriterIsNotATerminal(t *testing.T) {
	var buf bytes.Buffer
	progressf(&buf, "loading %s", "roles")
	if buf.Len() != 0 {
		t.Errorf("buffer = %q, want no output", buf.String())
	}

	out, err := captureOutput(t, func(w io.Writer) error {
		progressf(w, "loading %s", "roles")
		return nil
	})
	if err != nil || out != "" {
		t.Errorf("pipe = %q, %v; want no output", out, err)
	}
}

func TestIsTerminalRejectsANonTerminalCharacterDevice(t *testing.T) {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Errorf("isTerminal(%s) = true, want false", os.DevNull)
	}
}
