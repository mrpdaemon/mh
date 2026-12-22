package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/task"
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

func TestConfigShowTask(t *testing.T) {
	_, tasks := taskSetup(t)
	taskFile := task.FilePath(filepath.Join(tasks, "t1"))
	const head = "schema = 2\nname = \"t1\"\nissues = [\"ABC-1\"]\n[roles.coordinator]\nharness = \"claude-code\"\n[roles.reviewer]\n"
	writeTestFile(t, taskFile, head+"harness = \"fake\"\n")

	for _, hint := range []string{"t1", "ABC-1"} {
		code, out, errOut := run(t, "config", "show", "--task", hint, "--set", "roles.reviewer.effort=low")
		if code != ExitOK || !strings.Contains(out, "harness = \"fake\"  # task t1\n") ||
			!strings.Contains(out, "model = \"\"  # default for fake\n") || !strings.Contains(out, "effort = \"low\"  # --set\n") {
			t.Errorf("--task %s: exit %d, stderr %q\n%s", hint, code, errOut, out)
		}
	}
	code, out, _ := run(t, "config", "show", "--task", "t1", "--json")
	var j struct{ Sources map[string]string }
	if code != ExitOK || json.Unmarshal([]byte(out), &j) != nil || j.Sources["roles.reviewer.harness"] != "task t1" {
		t.Errorf("--json: exit %d, %s", code, out)
	}
	if _, out, _ := run(t, "config", "show"); strings.Contains(out, "# task") {
		t.Errorf("without --task:\n%s", out)
	}

	// Only the base config's validation covers profiles.
	code, out, errOut := run(t, "config", "show", "--task", "t1", "--set", "profiles.p.roles.reviewer.harness=gone")
	if code != ExitFailure || !strings.Contains(out, "# task t1\n") || !strings.Contains(errOut, "profiles.p.roles.reviewer.harness") {
		t.Errorf("broken profile: exit %d, stderr %q\n%s", code, errOut, out)
	}

	writeTestFile(t, taskFile, head+"harness = \"gone\"\n")
	code, out, errOut = run(t, "config", "show", "--task", "t1")
	if code != ExitFailure || !strings.Contains(out, "harness = \"gone\"  # task t1\n") || !strings.Contains(errOut, taskFile) {
		t.Errorf("invalid roles: exit %d, stderr %q\n%s", code, errOut, out)
	}
	code, out, errOut = run(t, "config", "show", "--task", "t1", "--set", "tracker.kind=jira")
	if code != ExitFailure || !strings.Contains(out, "harness = \"gone\"  # task t1\n") || strings.Count(errOut, "tracker.kind") != 1 ||
		!strings.Contains(errOut, taskFile) || !strings.Contains(errOut, `no harness named "gone"`) {
		t.Errorf("invalid config: exit %d, stderr %q\n%s", code, errOut, out)
	}
	writeTestFile(t, taskFile, head+"timeout = \"1m\"\n")
	code, out, errOut = run(t, "config", "show", "--task", "t1")
	if code != ExitFailure || out != "" || !strings.Contains(errOut, taskFile+": roles.reviewer.timeout: can't be overridden") {
		t.Errorf("bad key: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	writeTestFile(t, filepath.Join(tasks, "v2", "app", ".git"), "gitdir: /nonexistent\n")
	for hint, want := range map[string]string{"v2": "isn't managed by mh", "nope": `no task matches "nope"`} {
		if code, out, errOut := run(t, "config", "show", "--task", hint); code != ExitFailure || out != "" || !strings.Contains(errOut, want) {
			t.Errorf("--task %s: exit %d, stdout %q, stderr %q", hint, code, out, errOut)
		}
	}
	if code, _, _ := run(t, "config", "show", "--task", ""); code != ExitUsage {
		t.Errorf("empty --task: exit %d", code)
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
