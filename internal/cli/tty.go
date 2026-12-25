package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"github.com/spf13/cobra"
)

// isTerminal reports whether stream is a terminal. A character-device check alone
// would count /dev/null, so this asks for the terminal attributes.
func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	if !ok {
		return false
	}
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ioctlGetTermios, uintptr(unsafe.Pointer(&t)))
	return errno == 0
}

// confirm asks a yes-or-no question on the terminal. Anything but a yes is a no.
func confirm(cmd *cobra.Command, question string) bool {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "\n%s [y/N] ", question)
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil {
		fmt.Fprintln(out)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}
