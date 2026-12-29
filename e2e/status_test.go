package e2e

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestStatusNotReady has a done task whose work landed, except for a step branch.
func TestStatusNotReady(t *testing.T) {
	for _, branch := range []string{"main", "master"} {
		t.Run(branch, func(t *testing.T) {
			l := newLandRepo(t, branch)
			l.configure("final_review = false\n")
			mustMH(t, l.taskDir, "task", "add-worktree", "app", "--name", "step")
			step := filepath.Join(l.taskDir, "app-step")
			testutil.Commit(t, step, "step.txt", "one\n", "Step 1")
			l.landed(l.remote(), l.land(l.work()), l.git("rev-parse", "HEAD"))

			status := func() (ready bool, blockers []string, text string) {
				t.Helper()
				var s struct {
					Ready    bool     `json:"ready_to_archive"`
					Blockers []string `json:"archive_blockers"`
				}
				if err := json.Unmarshal([]byte(mustMH(t, l.taskDir, "task", "status", "--json").stdout), &s); err != nil {
					t.Fatal(err)
				}
				return s.Ready, s.Blockers, mustMH(t, l.taskDir, "task", "status").stdout
			}
			phase := func(p string) {
				t.Helper()
				writeFile(t, filepath.Join(l.taskDir, "progress.md"), "---\nphase: "+p+"\napproved: 2026-01-15\n---\n")
			}

			phase("rollout")
			if ready, blockers, text := status(); ready || blockers == nil || len(blockers) > 0 || strings.Contains(text, "not ready") {
				t.Errorf("rollout: ready %v, blockers %q\n%s", ready, blockers, text)
			}

			phase("done")
			want := "app-step: branch t1-step has commits that haven't landed on origin/" + branch
			const hint = "              mh task rm-worktree t1 app-step takes a step worktree out of the task\n"
			if ready, blockers, text := status(); ready || !slices.Equal(blockers, []string{want}) || !strings.Contains(text, "\nnot ready:    "+want+"\n"+hint) {
				t.Errorf("done: ready %v, blockers %q\n%s", ready, blockers, text)
			}

			testutil.Git(t, step, "reset", "--quiet", "--hard", "origin/"+branch)
			if ready, blockers, text := status(); !ready || len(blockers) > 0 || !strings.Contains(text, "\nattention:    ready to archive\n") {
				t.Errorf("without the step's commit: ready %v, blockers %q\n%s", ready, blockers, text)
			}
		})
	}
}

// TestStatusAfterSync has a done task whose work was squashed on the remote, as
// by merging a PR.
func TestStatusAfterSync(t *testing.T) {
	for _, checkedOut := range []string{"main", "other"} {
		t.Run(checkedOut+" checked out", func(t *testing.T) {
			l := newLandRepo(t, "main")
			if checkedOut != "main" {
				testutil.Git(t, l.app, "switch", "--quiet", "-c", checkedOut)
			}
			l.work()
			l.upstream("work.txt", "one\ntwo\n")
			writeFile(t, filepath.Join(l.taskDir, "progress.md"), "---\nphase: done\napproved: 2026-01-15\n---\n")

			if out := mustMH(t, l.taskDir, "task", "status").stdout; !strings.Contains(out, "\nnot ready:    app: branch t1 has commits") {
				t.Errorf("before the sync:\n%s", out)
			}
			mustMH(t, l.root, "repo", "sync", "app")
			if out := mustMH(t, l.taskDir, "task", "status").stdout; !strings.Contains(out, "\nattention:    ready to archive\n") {
				t.Errorf("after the sync:\n%s", out)
			}
		})
	}
}

// TestStatusOutOfUsage runs reviews in a stub agy, first out of usage and then not.
func TestStatusOutOfUsage(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")
	testutil.StubAgent(t, "agy")
	answer := filepath.Join(e.Root, "answer.json")
	review := func(stdout, exit, out string) int {
		t.Helper()
		writeFile(t, answer, stdout)
		return mh(t, taskDir, []string{"STUB_RESULT=" + answer, "STUB_EXIT=" + exit}, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", out).code
	}
	const until = `agy until ([A-Z][a-z]{2} \d+ )?\d\d:\d\d`
	check := func(state, summary string) {
		t.Helper()
		text := regexp.QuoteMeta(strings.ReplaceAll(state, "-", " ")) + ": " + summary + "\n"
		if out := mustMH(t, taskDir, "task", "status").stdout; !regexp.MustCompile(`\nattention:    ` + text).MatchString(out) {
			t.Errorf("status, want %s:\n%s", text, out)
		}
		if out := mustMH(t, taskDir, "task", "list").stdout; !regexp.MustCompile(`\nt1 .*  ` + text).MatchString(out) {
			t.Errorf("list, want %s:\n%s", text, out)
		}
		var list []struct {
			Attention struct{ State, Summary string }
		}
		out := mustMH(t, taskDir, "task", "list", "--json").stdout
		if err := json.Unmarshal([]byte(out), &list); err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 || list[0].Attention.State != state || !regexp.MustCompile("^"+summary+"$").MatchString(list[0].Attention.Summary) {
			t.Errorf("list --json, want %s %s:\n%s", state, summary, out)
		}
	}

	if code := review(`{"status":"ERROR","response":"","error":"Individual quota reached. Resets in 36m46s."}`, "3", "notes/r1.md"); code != 1 {
		t.Fatalf("out of usage: exit %d", code)
	}
	check("out-of-usage", until)
	if code := review(`{"status":"SUCCESS","response":"Fine."}`, "0", "notes/r2.md"); code != 0 {
		t.Fatalf("a successful review: exit %d", code)
	}
	check("stopped", "never started")
}
