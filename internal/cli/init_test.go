package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestInit(t *testing.T) {
	e := testutil.Env(t)
	if err := os.Remove(e.ConfigFile); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(t, "init", "extra"); code != ExitUsage {
		t.Errorf("extra argument: exit %d", code)
	}
	if code, _, errOut := run(t, "init"); code != ExitFailure || !strings.Contains(errOut, "nothing was written") {
		t.Errorf("without input: exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(e.ConfigFile); err == nil {
		t.Error("wrote a config without input")
	}
	if code, out, errOut := run(t, "init", "--yes"); code != ExitOK || !strings.Contains(out, "wrote "+e.ConfigFile) {
		t.Errorf("--yes: exit %d, stderr %q\n%s", code, errOut, out)
	}
	if code, _, errOut := run(t, "config", "show"); code != ExitOK || errOut != "" {
		t.Errorf("the new config: exit %d, stderr %q", code, errOut)
	}
}
