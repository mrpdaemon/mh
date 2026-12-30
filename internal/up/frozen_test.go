package up

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestRunFrozen(t *testing.T) {
	f := newFixture(t)
	f.managed("active", "01", config.HarnessClaudeCode)
	f.managed("frozen", "02", config.HarnessClaudeCode)
	f.managed("unreadable", "03", config.HarnessClaudeCode)
	dir := filepath.Join(f.tasks, "frozen")
	if _, err := task.Freeze(dir, "frozen", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.write("tasks/unreadable/.mh/"+task.FrozenName, "broken")
	f.windDown("active", "frozen", "unreadable") // the frozen ones as a crash leaves them
	before := testutil.Tree(t, dir)
	l := f.load("")
	check := func(what string, res *Result) {
		t.Helper()
		if len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0], "unreadable counts as frozen: reading ") {
			t.Errorf("%s: warnings %q", what, res.Warnings)
		}
		f.equal(what+": lifted", res.Lifted, []string{"active"})
		if len(res.Kept)+len(res.Notes) > 0 {
			t.Errorf("%s: kept %q, notes %q", what, res.Kept, res.Notes)
		}
		if !maps.Equal(before, testutil.Tree(t, dir)) {
			t.Errorf("%s changed the frozen task", what)
		}
	}
	res, got := f.up(l, Options{DryRun: true})
	f.equal("dry run", got, []string{"active home would create"})
	check("dry run", res)
	res, got = f.up(l, Options{Resume: true})
	f.equal("resume", got, []string{"active home created"})
	check("resume", res)
	f.wantMarked("resume", "frozen", "unreadable")
	f.ran("active", 1)
	if log := f.read(f.log); strings.Contains(log, "frozen") || strings.Contains(log, "unreadable") {
		t.Errorf("claude ran:\n%s", log)
	}
	f.equal("windows", strings.Fields(f.tmux("list-windows", "-a", "-F", "#{window_name}")), []string{"active"})

	_, err := Run(context.Background(), f.load("", "runner.kind=terminal"), f.r, Options{})
	if err == nil || !strings.HasSuffix(err.Error(), ":\n  mh task run active") {
		t.Errorf("the terminal runner: %v", err)
	}
}
