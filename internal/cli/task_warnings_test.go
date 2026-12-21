package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An event log that can't be written warns, and the command still succeeds.
func TestTaskEventLogWarnings(t *testing.T) {
	_, tasks := taskSetup(t)
	if err := os.MkdirAll(filepath.Join(tasks, "t1", ".mh", "events.lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run")
	if code != ExitOK || !strings.Contains(errOut, "mh: warning: couldn't log task.created: ") ||
		!strings.Contains(errOut, "mh: warning: app: couldn't log worktree.added: ") {
		t.Errorf("new: exit %d, stderr %q", code, errOut)
	}
	code, out, errOut := run(t, "task", "add-issue", "t1", "ABC-1", "--json")
	var res struct{ Added, Warnings []string }
	if code != ExitOK || json.Unmarshal([]byte(out), &res) != nil || len(res.Added) != 1 || len(res.Warnings) != 1 ||
		!strings.HasPrefix(res.Warnings[0], "couldn't log issues.added: ") || !strings.Contains(errOut, "mh: warning: couldn't log issues.added: ") {
		t.Errorf("add-issue: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
