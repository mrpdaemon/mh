package cli

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

func TestTaskDiff(t *testing.T) {
	_, tasks := taskSetup(t)
	t1 := filepath.Join(tasks, "t1")
	t2 := filepath.Join(tasks, "t2")
	writeTestFile(t, filepath.Join(t1, ".mh", "task.toml"), "schema = 1\nname = \"t1\"\nfull_name = \"t1\"\nissues = [\"ABC-1\"]\n")
	writeTestFile(t, filepath.Join(t2, ".mh", "task.toml"), "schema = 1\nname = \"t2\"\nfull_name = \"t2\"\n")
	// A v2-style folder without .mh/.
	writeTestFile(t, filepath.Join(tasks, "old", "app", ".git"), "gitdir: elsewhere\n")

	// Usage errors exit 2.
	for _, args := range [][]string{
		{"task", "diff", "t1", "--since", ""},
		{"task", "diff", "t1", "--since=-foo"},
		{"task", "diff", "t1", "bogus"},
		{"task", "diff", "design", "bogus"},
		{"task", "diff", "t1", "../task.md"},
		{"task", "diff", "t1", "notes/../secret.md"},
		{"task", "diff", "t1", "/etc/passwd"},
	} {
		if code, _, errOut := run(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d, want %d; stderr %q", args, code, ExitUsage, errOut)
		}
	}

	// Unmanaged and unknown tasks exit 1.
	if code, _, errOut := run(t, "task", "diff", "old"); code != ExitFailure || !strings.Contains(errOut, "isn't managed by mh") {
		t.Errorf("unmanaged task: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := run(t, "task", "diff", "no-such-task"); code != ExitFailure {
		t.Errorf("unknown task: exit %d, stderr %q", code, errOut)
	}

	// Managed task with no history yet: default (--since turn) exits 0 with no output;
	// --since approval and explicit --since <rev> exit 1.
	if code, out, errOut := run(t, "task", "diff", "t1"); code != ExitOK || out != "" || errOut != "" {
		t.Errorf("no history default: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, errOut := run(t, "task", "diff", "t1", "--since", "approval"); code != ExitFailure || !strings.Contains(errOut, "no approval snapshot recorded yet") {
		t.Errorf("no history --since approval: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := run(t, "task", "diff", "t1", "--since", "HEAD"); code != ExitFailure || !strings.Contains(errOut, "no document history yet") {
		t.Errorf("no history --since HEAD: exit %d, stderr %q", code, errOut)
	}

	ctx := context.Background()
	ts := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// Initial snapshot without approval.
	writeTestFile(t, filepath.Join(t1, "task.md"), "# Task v1\n")
	writeTestFile(t, filepath.Join(t1, "design.md"), "# Design v1\n")
	writeTestFile(t, filepath.Join(t1, "progress.md"), "phase: design\n")
	writeTestFile(t, filepath.Join(t1, "notes", "a.md"), "note a v1\n")
	writeTestFile(t, filepath.Join(t1, "notes", "b.md"), "note b v1\n")
	snap1, err := history.Snapshot(ctx, t1, tasktype.Development, "turn s1", history.SnapshotOptions{Now: ts})
	if err != nil || !snap1.Committed {
		t.Fatalf("snap1: %+v, %v", snap1, err)
	}

	// Clean working tree -> empty stdout, exit 0.
	if code, out, errOut := run(t, "task", "diff", "t1"); code != ExitOK || out != "" || errOut != "" {
		t.Errorf("clean diff: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// History exists, but no approval tag yet -> exit 1.
	if code, _, errOut := run(t, "task", "diff", "t1", "--since", "approval"); code != ExitFailure || !strings.Contains(errOut, "no approval snapshot recorded yet") {
		t.Errorf("missing approval: exit %d, stderr %q", code, errOut)
	}
	// Unknown or caret-prefixed revision -> exit 1.
	if code, _, errOut := run(t, "task", "diff", "t1", "--since", "deadbeef"); code != ExitFailure || !strings.Contains(errOut, "unknown revision") {
		t.Errorf("unknown rev: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := run(t, "task", "diff", "t1", "--since", "^HEAD"); code != ExitFailure || !strings.Contains(errOut, "invalid revision") {
		t.Errorf("caret rev: exit %d, stderr %q", code, errOut)
	}

	// Snapshot 2 with approval tag.
	writeTestFile(t, filepath.Join(t1, "design.md"), "# Design v2 approved\n")
	snap2, err := history.Snapshot(ctx, t1, tasktype.Development, "turn s2", history.SnapshotOptions{Now: ts.Add(time.Minute), TagApproval: true})
	if err != nil || snap2.ApprovalTag != "approval-1" {
		t.Fatalf("snap2: %+v, %v", snap2, err)
	}

	// Edit all four locations after approval.
	writeTestFile(t, filepath.Join(t1, "task.md"), "# Task v2\n")
	writeTestFile(t, filepath.Join(t1, "design.md"), "# Design v3 post-approval\n")
	writeTestFile(t, filepath.Join(t1, "progress.md"), "phase: implementing\n")
	writeTestFile(t, filepath.Join(t1, "notes", "a.md"), "note a v2\n")
	writeTestFile(t, filepath.Join(t1, "notes", "b.md"), "note b v2\n")

	// Explicit task name + doc selectors.
	code, out, errOut := run(t, "task", "diff", "t1", "design")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "+# Design v3 post-approval") || strings.Contains(out, "task.md") {
		t.Errorf("diff t1 design: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// Issue reference as <task> hint.
	code, out, errOut = run(t, "task", "diff", "ABC-1", "task")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "+# Task v2") || strings.Contains(out, "design.md") {
		t.Errorf("diff ABC-1 task: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// Specific path under notes/.
	code, out, errOut = run(t, "task", "diff", "t1", "notes/a.md")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "+note a v2") || strings.Contains(out, "notes/b.md") {
		t.Errorf("diff t1 notes/a.md: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// --stat.
	code, out, errOut = run(t, "task", "diff", "t1", "--stat")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "design.md") || !strings.Contains(out, "notes/a.md") || strings.Contains(out, "@@") {
		t.Errorf("diff --stat: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	// Snapshot 3 commits working tree; now --since turn is empty, --since approval still shows changes,
	// and --since <short-sha> shows changes since snap1.
	snap3, err := history.Snapshot(ctx, t1, tasktype.Development, "turn s3", history.SnapshotOptions{Now: ts.Add(2 * time.Minute)})
	if err != nil || !snap3.Committed {
		t.Fatalf("snap3: %+v, %v", snap3, err)
	}
	if code, out, errOut := run(t, "task", "diff", "t1"); code != ExitOK || out != "" || errOut != "" {
		t.Errorf("after snap3 default: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = run(t, "task", "diff", "t1", "design", "--since", "approval")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "-# Design v2 approved") || !strings.Contains(out, "+# Design v3 post-approval") {
		t.Errorf("--since approval: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = run(t, "task", "diff", "t1", "design", "--since", snap1.Commit[:7])
	if code != ExitOK || errOut != "" || !strings.Contains(out, "-# Design v1") || !strings.Contains(out, "+# Design v3 post-approval") {
		t.Errorf("--since <short-sha>: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	// Argument disambiguation from inside t1 (and overriding with t2).
	writeTestFile(t, filepath.Join(t2, "design.md"), "# T2 v1\n")
	if _, err := history.Snapshot(ctx, t2, tasktype.Development, "turn t2", history.SnapshotOptions{Now: ts}); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(t2, "design.md"), "# T2 v2\n")

	t.Chdir(t1)
	code, out, errOut = run(t, "task", "diff", "design", "--since", "approval")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "+# Design v3 post-approval") {
		t.Errorf("from cwd with doc selector: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = run(t, "task", "diff", "task.md", "progress.md", "--since", "approval")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "+# Task v2") || !strings.Contains(out, "+phase: implementing") || strings.Contains(out, "design.md") {
		t.Errorf("from cwd multiple docs: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = run(t, "task", "diff", "t2", "design")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "+# T2 v2") {
		t.Errorf("from t1 cwd targeting t2: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// From a subdirectory (such as a worktree) inside t1.
	wtSub := filepath.Join(t1, "app", "sub")
	writeTestFile(t, filepath.Join(wtSub, "placeholder"), "x\n")
	t.Chdir(wtSub)
	code, out, errOut = run(t, "task", "diff", "design", "--since", "approval")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "+# Design v3 post-approval") {
		t.Errorf("from worktree subdir: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	t.Chdir(t1)

	// Non-fatal notes/ staging warning: diff still prints to stdout, warning goes to stderr, exits 0.
	nested := filepath.Join(t1, "notes", "nested-empty-repo")
	cmd := exec.Command("git", "init", "--quiet", nested)
	if outb, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init nested: %v: %s", err, outb)
	}
	writeTestFile(t, filepath.Join(t1, "design.md"), "# Design v4\n")
	code, out, errOut = run(t, "task", "diff")
	if code != ExitOK || !strings.Contains(out, "+# Design v4") || !strings.Contains(errOut, "mh: warning: ") {
		t.Errorf("notes warning: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	// Shell completions.
	code, out, _ = run(t, "__complete", "task", "diff", "")
	if code != ExitOK || !strings.Contains(out, "t1\n") || !strings.Contains(out, "t2\n") ||
		!strings.Contains(out, "task\n") || !strings.Contains(out, "design\n") ||
		!strings.Contains(out, "progress\n") || !strings.Contains(out, "notes\n") {
		t.Errorf("first-arg completion: exit %d, %q", code, out)
	}
	code, out, _ = run(t, "__complete", "task", "diff", "t1", "")
	if code != ExitOK || strings.Contains(out, "t1\n") || strings.Contains(out, "t2\n") ||
		!strings.Contains(out, "design\n") || !strings.Contains(out, "notes\n") {
		t.Errorf("second-arg completion: exit %d, %q", code, out)
	}
	code, out, _ = run(t, "__complete", "task", "diff", "--since", "")
	if code != ExitOK || !strings.Contains(out, "turn\n") || !strings.Contains(out, "approval\n") {
		t.Errorf("--since completion: exit %d, %q", code, out)
	}
}

func TestTaskDiffByType(t *testing.T) {
	tasks := typeSetup(t)
	survey, _ := tasktype.Get("survey")
	for name, typ := range map[string]*tasktype.Type{"dev": tasktype.Development, "sur": survey} {
		for _, content := range []string{"v1\n", "v2\n"} {
			for _, doc := range []string{"task.md", "survey.md", "notes/a.md", "finds/a.md"} {
				writeTestFile(t, filepath.Join(tasks, name, doc), content)
			}
			if content == "v1\n" {
				if _, err := history.Snapshot(t.Context(), filepath.Join(tasks, name), typ, "turn", history.SnapshotOptions{}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	files := func(want string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"task", "diff"}, args...)...)
		var got []string
		for _, line := range strings.Split(out, "\n") {
			if f, ok := strings.CutPrefix(line, "+++ b/"); ok {
				got = append(got, f)
			}
		}
		if code != ExitOK || strings.Join(got, " ") != want {
			t.Errorf("%q: exit %d, stderr %q, files %q, want %q", args, code, errOut, got, want)
		}
	}
	fails := func(wantCode int, want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task", "diff"}, args...)...); code != wantCode || out != "" || !strings.Contains(errOut, want) {
			t.Errorf("%q: exit %d, stderr %q, want %d, %q; stdout %q", args, code, errOut, wantCode, want, out)
		}
	}
	files("notes/a.md task.md", "dev")
	files("finds/a.md notes/a.md survey.md", "sur")
	files("finds/a.md survey.md", "sur", "survey", "finds/a.md")

	fails(ExitUsage, `unknown document "design" in a task of type survey (expected survey, progress, notes, finds, or a path under notes/ or finds/)`, "sur", "design")
	fails(ExitUsage, `unknown document "finds/a.md" in a task of type development (expected task, design, progress, notes, or a path under notes/)`, "dev", "finds/a.md")
	fails(ExitUsage, `unknown document "bogus" in a task of type survey (expected survey, progress, notes, finds, or a path under notes/ or finds/)`, "sur", "bogus")
	fails(ExitUsage, `unknown document "bogus" (expected task, design, progress, notes, review, prs, survey, finds, or a path under notes/ or prs/ or finds/)`, "no-such-task", "bogus")
	fails(ExitFailure, "tasks of type survey have no approval to compare with", "sur", "--since", "approval")
	fails(ExitFailure, "no approval snapshot recorded yet", "dev", "--since", "approval")
	for _, args := range [][]string{{"next"}, {"next", "task"}, {"next", "review"}, {"next", "--since", "approval"}} {
		fails(ExitFailure, `has the unknown type "audit"`, args...)
	}

	t.Chdir(filepath.Join(tasks, "sur"))
	files("survey.md", "survey")
	fails(ExitUsage, `unknown document "task" in a task of type survey`, "task")

	if _, out, _ := run(t, "task", "diff", "--help"); !strings.Contains(out, "[task|design|progress|notes|review|prs|survey|finds|<path>]") ||
		!strings.Contains(out, "\n  development: task, design, progress, notes\n  review: review, progress, notes, prs\n  survey: survey, progress, notes, finds\n") {
		t.Errorf("help:\n%s", out)
	}
	if _, out, _ := run(t, "__complete", "task", "diff", "sur", ""); !strings.HasPrefix(out, "task\ndesign\nprogress\nnotes\nreview\nprs\nsurvey\nfinds\n") {
		t.Errorf("completions: %q", out)
	}
}
