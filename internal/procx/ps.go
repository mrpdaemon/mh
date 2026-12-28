package procx

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// psGet is macOS's Get. It has no build tag so that Linux can test it.
func psGet(pid int) (Proc, error) {
	// Apple's ps rejects PIDs above 99999 with an error instead of finding nothing.
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return Proc{}, gone(pid)
	}
	// One -o per column: BSD ps reads everything after a "=" as the header.
	cmd := exec.Command("/bin/ps", "-o", "ppid=", "-o", "stat=", "-o", "tty=", "-o", "lstart=", "-o", "comm=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.ExitCode() == 1 && len(out) == 0 && len(ee.Stderr) == 0 {
		return Proc{}, gone(pid)
	} else if err != nil {
		return Proc{}, fmt.Errorf("ps for process %d: %w", pid, err)
	}
	return parsePS(pid, string(out))
}

// parsePS parses "<ppid> <stat> <tty> Tue Dec 22 21:44:01 2026 <comm>", with lstart
// in UTC. comm comes last because it can contain spaces.
func parsePS(pid int, out string) (Proc, error) {
	// A zombie's other columns can be empty or "-".
	if f := strings.Fields(out); len(f) > 1 && strings.HasPrefix(f[1], "Z") {
		return Proc{}, gone(pid)
	}
	rest := strings.TrimSpace(out)
	var f [8]string
	for i := range f {
		j := strings.IndexAny(rest, " \t")
		if j < 0 {
			return Proc{}, fmt.Errorf("ps for process %d: unexpected output %q", pid, out)
		}
		f[i], rest = rest[:j], strings.TrimLeft(rest[j:], " \t")
	}
	ppid, err := strconv.Atoi(f[0])
	if err != nil {
		return Proc{}, fmt.Errorf("ps for process %d: %w", pid, err)
	}
	start, err := time.Parse("Jan 2 15:04:05 2006", strings.Join(f[4:], " "))
	if err != nil {
		return Proc{}, fmt.Errorf("ps for process %d: %w", pid, err)
	}
	detached := strings.Contains(f[1], "s") && strings.Trim(f[2], "?-") == "" // "s" is a session's leader
	return Proc{PID: pid, PPID: ppid, Start: start, Name: filepath.Base(rest), detached: detached}, nil
}
