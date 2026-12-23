package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestRole(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	for _, name := range []string{"one", "two"} {
		writeTestFile(t, task.FilePath(filepath.Join(tasks, name)), "schema = 1\nname = \""+name+"\"\nissues = [\"ABC-1\"]\n")
	}
	inOne := filepath.Join(tasks, "one")

	for _, args := range [][]string{
		{"role"},
		{"role", "boss"},
		{"role", "coordinator", "--step", "1"},
		{"role", "builder", "--step", "0"},
		{"role", "builder", "--task", ""},
	} {
		if code, _, errOut := run(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}

	t.Chdir(e.Root)
	code, out, errOut := run(t, "role", "coordinator")
	if code != ExitOK || !strings.HasPrefix(out, "<!-- mh role coordinator, mh 1.2.3-test -->") ||
		!strings.Contains(out, "mh found no task") || !strings.Contains(out, "## Facts") {
		t.Errorf("no task: exit %d, stderr %q\n%s", code, errOut, out)
	}

	t.Chdir(inOne)
	code, out, _ = run(t, "role", "coordinator")
	if code != ExitOK || !strings.Contains(out, "This session belongs to task `one`") {
		t.Errorf("cwd task: exit %d\n%s", code, out)
	}

	// --task wins over the working directory, without a conflict.
	code, out, _ = run(t, "role", "builder", "--task", "two", "--step", "3")
	if code != ExitOK || !strings.Contains(out, "`two` in") || !strings.Contains(out, "notes/step-3-impl.md") {
		t.Errorf("--task: exit %d\n%s", code, out)
	}
	t.Setenv("MH_TASK", "two")
	code, out, _ = run(t, "role", "explorer")
	if code != ExitOK || !strings.Contains(out, "(`two` in") {
		t.Errorf("MH_TASK: exit %d\n%s", code, out)
	}

	t.Setenv("MH_TASK", "nope")
	code, out, errOut = run(t, "role", "coordinator")
	if code != ExitFailure || !strings.Contains(errOut, `MH_TASK "nope" matches no task; if a sandbox hides mh's config`) || out != "" {
		t.Errorf("unknown MH_TASK: exit %d, stderr %q\n%s", code, errOut, out)
	}
	code, out, _ = run(t, "role", "coordinator", "--task", "one")
	if code != ExitOK || !strings.Contains(out, "This session belongs to task `one`") {
		t.Errorf("--task with an unknown MH_TASK: exit %d\n%s", code, out)
	}
	t.Setenv("MH_TASK", "ABC-1")
	code, out, errOut = run(t, "role", "coordinator")
	if code != ExitOK || !strings.Contains(errOut, `warning: MH_TASK "ABC-1" matches several tasks: one, two`) || !strings.Contains(out, "Candidates: `one`, `two`") {
		t.Errorf("ambiguous MH_TASK: exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "role", "reviewer", "--task", "nope")
	if code != ExitFailure || !strings.Contains(errOut, `--task "nope" matches no task`) {
		t.Errorf("unknown --task: exit %d, stderr %q", code, errOut)
	}
	writeTestFile(t, task.FilePath(filepath.Join(tasks, "broken")), "schema = [\n")
	code, _, errOut = run(t, "role", "reviewer", "--task", "broken")
	if code != ExitFailure || !strings.Contains(errOut, "broken/.mh/task.toml") {
		t.Errorf("broken task.toml: exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "role", "reviewer", "--task", "ABC-1")
	if code != ExitFailure || !strings.Contains(errOut, "matches several tasks: one, two") {
		t.Errorf("ambiguous --task: exit %d, stderr %q", code, errOut)
	}
}
