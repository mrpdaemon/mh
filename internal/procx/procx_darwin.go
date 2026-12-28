package procx

import (
	"bytes"
	"syscall"
	"unsafe"
)

func get(pid int) (Proc, error) { return psGet(pid) }

// sameExe reports whether two processes run the same executable.
func sameExe(a, b int) bool {
	path := exePath(a)
	return path != "" && path == exePath(b)
}

// exePath returns the path of a process's executable, or "" if it's unknown. ps
// can't tell: its comm is what the process was started as. This is the system
// call behind libproc's proc_pidpath, which itself would need cgo.
func exePath(pid int) string {
	const (
		callPIDInfo = 2  // PROC_INFO_CALL_PIDINFO
		pidPathInfo = 11 // PROC_PIDPATHINFO
	)
	var buf [4096]byte // PROC_PIDPATHINFO_MAXSIZE
	_, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, callPIDInfo, uintptr(pid), pidPathInfo, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if errno != 0 {
		return ""
	}
	path, _, _ := bytes.Cut(buf[:], []byte{0})
	return string(path)
}
