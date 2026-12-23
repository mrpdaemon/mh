package cli

import (
	"os"
	"syscall"
	"unsafe"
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
