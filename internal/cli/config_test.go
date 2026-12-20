package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestConfigShow(t *testing.T) {
	e := testutil.Env(t)
	if err := os.WriteFile(e.ConfigFile, []byte("[tracker]\nkind = \"linear\"\nbogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MH_SET", "runner.kind=foreground")

	code, out, errOut := run(t, "config", "show", "--set", "runner.session=s1")
	if code != ExitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		"kind = \"linear\"  # " + e.ConfigFile,
		"kind = \"foreground\"  # MH_SET",
		"session = \"s1\"  # --set",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "mh: warning: "+e.ConfigFile+": unknown key tracker.bogus") {
		t.Errorf("stderr %q", errOut)
	}

	code, out, _ = run(t, "config", "show", "--json")
	var j struct {
		Config  map[string]any    `json:"config"`
		Sources map[string]string `json:"sources"`
	}
	if code != ExitOK || json.Unmarshal([]byte(out), &j) != nil || j.Sources["runner.kind"] != "MH_SET" {
		t.Errorf("exit %d, json %s", code, out)
	}
}

func TestConfigShowErrors(t *testing.T) {
	testutil.Env(t)
	code, out, errOut := run(t, "config", "show", "--set", "tracker.kind=jira")
	if code != ExitFailure {
		t.Fatalf("exit %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(errOut, "invalid config:") || !strings.Contains(errOut, `tracker.kind (from --set): "jira"`) {
		t.Errorf("stderr %q", errOut)
	}
	if !strings.Contains(out, `kind = "jira"  # --set`) {
		t.Errorf("config not printed on validation errors: %q", out)
	}

	code, _, errOut = run(t, "config", "show", "--set", "novalue")
	if code != ExitUsage || !strings.Contains(errOut, "want key=value") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "config", "show", "--set", "a..b=1")
	if code != ExitUsage || !strings.Contains(errOut, "invalid key") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "config", "show", "--set", "repos.r.slow_init=maybe")
	if code != ExitFailure || !strings.Contains(errOut, "not a valid boolean") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	code, _, _ = run(t, "config", "show", "extra")
	if code != ExitUsage {
		t.Errorf("extra arg: exit %d", code)
	}
}
