package headless

import (
	"fmt"
	"io"
	"os"
)

// progressf writes one status line to w when w is a terminal, so that logs and
// pipes stay free of it.
func progressf(w io.Writer, format string, args ...any) {
	if !isTerminal(w) {
		return
	}
	fmt.Fprintf(w, format+"\n", args...)
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
