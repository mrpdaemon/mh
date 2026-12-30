package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestRunService(t *testing.T) {
	e := testutil.Env(t)
	t.Setenv("MH_TEST_AS_MH", "1")
	t.Setenv("MH_TASK", "t")
	dir := filepath.Join(e.StateHome, "llama")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(dir, "start-1")
	if err := os.WriteFile(command, []byte(`echo "$$ $PWD ${MH_TASK-unset}"; exit 7`), 0o600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func() (*exec.Cmd, string, error) {
		cmd := exec.Command(self, "internal", "run-service", command)
		out, err := cmd.CombinedOutput()
		return cmd, string(out), err
	}
	cmd, out, err := run()
	want := strings.Join([]string{strconv.Itoa(cmd.Process.Pid), e.Home, "unset"}, " ") + "\n"
	if out != want || cmd.ProcessState.ExitCode() != 7 {
		t.Errorf("got %q, %v; want %q and exit status 7", out, err, want)
	}
	state, err := os.ReadFile(filepath.Join(dir, "state.toml"))
	if err != nil || !strings.HasPrefix(string(state), "pid = "+strconv.Itoa(cmd.Process.Pid)+"\nstarted = ") {
		t.Errorf("state.toml = %q, %v", state, err)
	}
	if cmd, out, _ := run(); cmd.ProcessState.ExitCode() != ExitFailure || !strings.Contains(out, "use mh service start llama") {
		t.Errorf("second run = %q", out)
	}
}

func TestFakeGh(t *testing.T) {
	testutil.Env(t)
	t.Setenv("MH_TEST_AS_MH", "1")
	state := t.TempDir()
	t.Setenv(fakegh.EnvDir, state)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(self, "internal", "fake-gh", "--version").Output(); err != nil || !strings.HasPrefix(string(out), "gh version ") {
		t.Errorf("--version: %q, %v", out, err)
	}
	fakegh.NewHub(t, state).LoggedOut()
	cmd := exec.Command(self, "internal", "fake-gh", "api", "graphql", "--input", "-")
	cmd.Stdin = strings.NewReader("{}")
	if out, err := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != 4 || !strings.Contains(string(out), "gh auth login") {
		t.Errorf("without a login: %q, %v", out, err)
	}
}
