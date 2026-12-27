package cli

import (
	"bufio"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
)

// atTerminal reports whether a coordinator can take over mh's terminal. An
// agent's tool call may have one too, but it isn't the user's. Tests swap it.
var atTerminal = func(cmd *cobra.Command) bool {
	return isTerminal(cmd.InOrStdin()) && isTerminal(cmd.OutOrStdout()) && !isHarness(procx.Harness(os.Getpid()))
}

// isHarness takes what procx.Harness returns, and goes by the process's name.
func isHarness(p procx.Proc, err error) bool {
	return err == nil && p.Name != "" && slices.ContainsFunc(config.InteractiveHarnesses(), func(name string) bool {
		return config.InteractiveCommand(name) == p.Name
	})
}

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
