package cli

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func TestTerminalWidth(t *testing.T) {
	// Not an *os.File, so only the environment path is exercised; TestTerminalWidthPipe
	// covers the *os.File path with a pipe and TestTerminalWidthTerminal with a pty.
	var stream any = &strings.Builder{}
	for _, c := range []struct {
		columns string
		want    int
	}{
		{"120", 120},
		{"1", 1},
		{"0", 0},
		{"-5", 0},
		{"garbage", 0},
		{"", 0},
		{" 80", 0}, // Atoi refuses the space
	} {
		t.Setenv("COLUMNS", c.columns)
		if got := terminalWidth(stream); got != c.want {
			t.Errorf("terminalWidth with COLUMNS=%q = %d, want %d", c.columns, got, c.want)
		}
	}
}

// A pipe is an *os.File that is not a terminal, as `watch mh task list` gives
// the command. The ioctl fails there, and the COLUMNS the watcher sets has to
// win over the 0 that failure would otherwise give.
func TestTerminalWidthPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	for _, c := range []struct {
		columns string
		want    int
	}{{"120", 120}, {"80", 80}, {"", 0}} {
		t.Setenv("COLUMNS", c.columns)
		if got := terminalWidth(w); got != c.want {
			t.Errorf("terminalWidth on a pipe with COLUMNS=%q = %d, want %d", c.columns, got, c.want)
		}
	}
}

// A real terminal's own width wins over an exported COLUMNS. /dev/ptmx is a
// pseudoterminal, so TIOCGWINSZ answers it; the same pattern as
// internal/cli/agent_test.go. Skipped where it is unavailable.
func TestTerminalWidthTerminal(t *testing.T) {
	tty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no /dev/ptmx: %v", err)
	}
	defer tty.Close()
	var ws struct{ rows, cols, xpixel, ypixel uint16 }
	ws.rows, ws.cols = 24, 77
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws))); errno != 0 {
		t.Skipf("TIOCSWINSZ on /dev/ptmx: %v", errno)
	}
	if !isTerminal(tty) {
		t.Skipf("/dev/ptmx is not a terminal here")
	}
	t.Setenv("COLUMNS", "40")
	if got := terminalWidth(tty); got != 77 {
		t.Errorf("terminalWidth on a 77-column terminal with COLUMNS=40 = %d, want 77", got)
	}
}
