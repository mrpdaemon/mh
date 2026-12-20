package e2e

import (
	"errors"
	"os/exec"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestVersion(t *testing.T) {
	testutil.Env(t)
	out, err := exec.Command(mhBin, "version").Output()
	if err != nil {
		t.Fatalf("mh version: %v", err)
	}
	if got, want := string(out), "mh "+testVersion+"\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestUsageExitCode(t *testing.T) {
	testutil.Env(t)
	err := exec.Command(mhBin, "no-such-command").Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Errorf("got %v, want exit status 2", err)
	}
}
