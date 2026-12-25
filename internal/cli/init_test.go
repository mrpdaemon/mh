package cli

import (
	"os"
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
