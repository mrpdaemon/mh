// Package sessiontest gives tests of other packages sessions to work with. A
// child process stands in for the harness.
package sessiontest

import (
	"bufio"
	"os/exec"
	"syscall"
	"testing"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
)

// Sleep is a script for Start that ends on SIGTERM.
const Sleep = `echo ready; exec sleep 60`

// Start runs a sh script, with args as $1…, in its own process group, and
// returns its PID once it prints a line. The group is killed on cleanup.
func Start(t testing.TB, script string, args ...string) int {
	t.Helper()
	cmd := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // not reaped yet, so still ours
		_ = cmd.Wait()
	})
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatalf("the script printed no line: %v", err)
	}
	return cmd.Process.Pid
}

// Put records a running session of process pid, or of an unknown one if pid is 0.
func Put(t testing.TB, taskDir, id, role string, pid int) {
	t.Helper()
	var p procx.Proc
	if pid != 0 {
		var err error
		if p, err = procx.Get(pid); err != nil {
			t.Fatal(err)
		}
	}
	err := session.Update(taskDir, id, func(r *session.Record, _ bool) (bool, error) {
		r.Role, r.PID, r.PIDStart = role, p.PID, p.Start
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
