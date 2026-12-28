package cli

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// terminalWidth returns the width in columns to fit output to, or 0 if
// unknown. It asks the terminal when stream is one; otherwise it uses COLUMNS
// from the environment when that is a positive number. `watch mh task list`
// gives the command a pipe and sets COLUMNS, so both cases work.
func terminalWidth(stream any) int {
	if f, ok := stream.(*os.File); ok {
		// The same raw-ioctl pattern as isTerminal. TIOCGWINSZ and SYS_IOCTL
		// exist on both Linux and Darwin, so this needs no per-OS files.
		var ws struct{ rows, cols, xpixel, ypixel uint16 }
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws)))
		if errno == 0 && ws.cols > 0 {
			return int(ws.cols)
		}
	}
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n > 0 {
		return n
	}
	return 0
}

// truncateToWidth shortens s to at most n runes, marking the cut with "…".
// It returns s unchanged when it already fits or n < 1. Rune-based, like
// tabwriter's cell measurement and listAttention's cap; wide characters such
// as CJK count as one, the same limitation that cap has.
func truncateToWidth(s string, n int) string {
	r := []rune(s)
	if n < 1 || len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
