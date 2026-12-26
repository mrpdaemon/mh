package e2e

import (
	"encoding/json"
	"path/filepath"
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
			if ready, blockers, text := status(); ready || !slices.Equal(blockers, []string{want}) || !strings.Contains(text, "\nnot ready:    "+want+"\n") {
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
