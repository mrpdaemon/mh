package testutil

import (
	"os/exec"
	"sync"
	"testing"
)

// Sleeper starts a child process that stands in for a harness. stop kills and
// reaps it, and runs on cleanup too.
func Sleeper(t testing.TB) (pid int, stop func()) {
	t.Helper()
	cmd := exec.Command("sleep", "1000")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop = sync.OnceFunc(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	t.Cleanup(stop)
	return cmd.Process.Pid, stop
}
