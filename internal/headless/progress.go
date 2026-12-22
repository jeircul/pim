package headless

import (
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/x/term"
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
	return ok && term.IsTerminal(f.Fd())
}
