package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestInit(t *testing.T) {
	e := testutil.Env(t)
	noManagedSettings(t)
	if err := os.Remove(e.ConfigFile); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(t, "init", "extra"); code != ExitUsage {
		t.Errorf("extra argument: exit %d", code)
	}
	if code, out, errOut := run(t, "init"); code != ExitFailure || !strings.Contains(errOut, "nothing was written") || strings.Contains(out, "Checking the setup") {
		t.Errorf("without input: exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(e.ConfigFile); err == nil {
		t.Error("wrote a config without input")
	}
	// checkReport looks for doctor's report after the wizard's own output, which contains first.
	checkReport := func(what, first string) {
		t.Helper()
		t.Setenv("MH_SET", "tracker.kind=jira") // neither the wizard nor the report uses it
		code, out, errOut := run(t, "init", "--yes")
		wizard, report, ok := strings.Cut(out, "\nChecking the setup:\n\n")
		if code != ExitOK || errOut != "" || !ok || !strings.Contains(wizard, first) || strings.Contains(report, first) {
			t.Errorf("%s: exit %d, stderr %q\n%s", what, code, errOut, out)
		}
		// It fails, since testutil's claude and agy don't work.
		if !strings.HasPrefix(report, "config\n  ok    files ") || !strings.Contains(report, "\n  fail  claude ") || !strings.HasSuffix(report, " ok\n") {
			t.Errorf("%s: report:\n%s", what, report)
		}
		testutil.Unsetenv(t, "MH_SET")
	}
	checkReport("--yes", "wrote "+e.ConfigFile)
	checkReport("an existing config", e.ConfigFile+" already exists")
	if code, _, errOut := run(t, "config", "show"); code != ExitOK || errOut != "" {
		t.Errorf("the new config: exit %d, stderr %q", code, errOut)
	}
}

func TestInitWithoutTmux(t *testing.T) {
	e := testutil.Env(t)
	noManagedSettings(t)
	if err := os.Remove(e.ConfigFile); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	code, out, errOut := run(t, "init", "--yes")
	if code != ExitFailure || !strings.Contains(out, "Please install tmux first") || !strings.Contains(errOut, "--without-tmux; nothing was written") || strings.Contains(out, "Checking the setup") {
		t.Errorf("--yes: exit %d, stderr %q\n%s", code, errOut, out)
	}
	if _, err := os.Stat(e.ConfigFile); err == nil {
		t.Error("--yes wrote a config")
	}
	code, out, errOut = run(t, "init", "--yes", "--without-tmux")
	_, report, ok := strings.Cut(out, "\nChecking the setup:\n\n")
	if code != ExitOK || errOut != "" || !ok || strings.Contains(report, "tmux") {
		t.Errorf("--without-tmux: exit %d, stderr %q\n%s", code, errOut, out)
	}
	if code, out, _ := run(t, "config", "get", "runner.kind"); code != ExitOK || out != "terminal\n" {
		t.Errorf("runner.kind: exit %d, %q", code, out)
	}
}

// An existing config without a default profile gets one, which mh init reads
// models for. Without a harness for the coordinator, nothing changes.
func TestInitAddsProfile(t *testing.T) {
	e := testutil.Env(t)
	testutil.NoProfile(t, e)
	noManagedSettings(t)
	const old = "[roles.reviewer]\nharness = \"agy\"\n"
	writeTestFile(t, e.ConfigFile, old)
	unchanged := func() {
		t.Helper()
		if b, err := os.ReadFile(e.ConfigFile); err != nil || string(b) != old {
			t.Errorf("config.toml: %v\n%s", err, b)
		}
	}

	// testutil's agy fails, and that's what the config names.
	code, out, errOut := run(t, "init", "--yes")
	if code != ExitFailure || !strings.Contains(errOut, `roles.reviewer.harness = "agy" in `+e.ConfigFile+" can't move into the default profile: agy models failed") ||
		!strings.Contains(errOut, "nothing was written") || strings.Contains(out, "Checking the setup") {
		t.Errorf("broken agy: exit %d, stderr %q\n%s", code, errOut, out)
	}
	unchanged()

	testutil.StubAgent(t, "agy")
	code, out, errOut = run(t, "init", "--yes")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "wrote "+e.ConfigFile) || !strings.Contains(out, "Checking the setup") {
		t.Errorf("--yes: exit %d, stderr %q\n%s", code, errOut, out)
	}
	if code, out, errOut := run(t, "profile", "default"); code != ExitOK || out != "default\n" || errOut != "" {
		t.Errorf("default profile: exit %d, %q, stderr %q", code, out, errOut)
	}
}
