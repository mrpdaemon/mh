package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// newAbsorbRepo is a landRepo whose t1 is the survivor, plus task small, with
// one unlanded commit and issue ABC-12.
func newAbsorbRepo(t *testing.T, branch string) (l *landRepo, small string) {
	t.Helper()
	l = newLandRepo(t, branch)
	mustMH(t, l.root, "task", "new", "small", "--repos", "app", "--issue", "ABC-12", "--no-run")
	small = filepath.Join(l.root, "tasks", "small")
	testutil.Commit(t, filepath.Join(small, "app"), "small.txt", "small\n", "Small work")
	return l, small
}

func (l *landRepo) absorb(args ...string) result {
	l.Helper()
	return mh(l.T, l.root, nil, append([]string{"task", "archive", "--absorbed-by"}, args...)...)
}

// absorbed checks that small was archived, and returns its archive.toml and archived event.
func (l *landRepo) absorbed(r result) (file, event string) {
	l.Helper()
	dir := filepath.Join(l.root, "tasks", ".archived-tasks", "small")
	if r.code != 0 || !strings.Contains(r.stdout, "archived to "+dir+"\n") || branchExists(l.T, l.app, "small") {
		l.Fatalf("archive: %+v", r)
	}
	b, err := os.ReadFile(filepath.Join(dir, ".mh", "archive.toml"))
	if err != nil {
		l.Fatal(err)
	}
	evs := readEvents(l.T, dir)
	return string(b), string(evs[len(evs)-1].Data)
}

const smallUnsafe = "app: branch small has commits that aren't in origin/main, pushed to origin/small, or in task t1\n"

// TestAbsorb follows the README's recipe for combining tasks.
func TestAbsorb(t *testing.T) {
	for _, branch := range []string{"main", "master"} {
		t.Run(branch, func(t *testing.T) {
			l, small := newAbsorbRepo(t, branch)
			before := testutil.Git(t, l.app, "for-each-ref")
			r := l.absorb("t1", "small")
			if r.code != 1 || !strings.Contains(r.stderr, strings.Replace(smallUnsafe, "main", branch, 1)) || !strings.Contains(r.stderr, "nothing was changed") ||
				!exists(filepath.Join(small, "app", "small.txt")) || testutil.Git(t, l.app, "for-each-ref") != before {
				t.Fatalf("without its commits: %+v", r)
			}

			mustMH(t, l.root, "task", "add-worktree", "t1", "app", "--name", "small", "--base", "small")
			mustMH(t, l.root, "task", "stop", "small")
			remote := l.remote()
			r = l.absorb("t1", "small")
			file, event := l.absorbed(r)
			if !strings.Contains(file, "absorbed_by = \"t1\"\n") || !strings.Contains(event, `"absorbed_by":"t1"`) || r.stderr != "" || l.remote() != remote {
				t.Errorf("%+v\n%s\n%s", r, file, event)
			}
			if !exists(filepath.Join(l.taskDir, "app-small", "small.txt")) {
				t.Error("the survivor lost the work")
			}

			_, hint, _ := strings.Cut(r.stdout, "absorbed by task t1, which doesn't have these issues yet: ABC-12\n")
			if hint != "  mh task add-issue t1 ABC-12\n" {
				t.Fatalf("stdout %q", r.stdout)
			}
			cmd := exec.Command("sh", "-c", hint)
			cmd.Dir, cmd.Env = l.root, append(os.Environ(), "PATH="+filepath.Dir(mhBin)+":"+os.Getenv("PATH"))
			if out, err := cmd.CombinedOutput(); err != nil || string(out) != "ABC-12: added to t1\n" {
				t.Errorf("printed command: %v, %s", err, out)
			}
		})
	}
}

func TestAbsorbForce(t *testing.T) {
	l, _ := newAbsorbRepo(t, "main")
	r := l.absorb("t1", "--force", "small")
	file, _ := l.absorbed(r)
	if !strings.Contains(r.stderr, "going ahead because of --force") || !strings.Contains(r.stderr, smallUnsafe) || !strings.Contains(file, "absorbed_by") {
		t.Errorf("%+v\n%s", r, file)
	}
}

func TestAbsorbWithout(t *testing.T) {
	l, _ := newAbsorbRepo(t, "main")
	r := mh(t, l.root, nil, "task", "archive", "--force", "small")
	if file, event := l.absorbed(r); strings.Contains(r.stdout+file+event, "absorbed") {
		t.Errorf("%+v\n%s\n%s", r, file, event)
	}
}

// The survivor squashed and landed, and then the same lines changed again, so
// only its landing record shows that it had the work.
func TestAbsorbLanded(t *testing.T) {
	l, _ := newAbsorbRepo(t, "main")
	l.git("merge", "--quiet", "--no-ff", "-m", "Merge small", "small")
	l.review("final-review.md")
	head := l.squash("Add small work")
	if r := l.absorb("t1", "small"); r.code != 1 || !strings.Contains(r.stderr, smallUnsafe) {
		t.Fatalf("between the squash and the landing: %+v", r)
	}
	if r := l.land(head); r.code != 0 {
		t.Fatalf("land: %+v", r)
	}
	l.upstream("small.txt", "changed\n")
	if r := mh(t, l.root, nil, "task", "archive", "small"); r.code != 1 {
		t.Fatalf("without --absorbed-by: %+v", r)
	}
	l.absorbed(l.absorb("t1", "small"))
}

// The survivor's folder has the absorbed branch itself checked out.
func TestAbsorbBranchInSurvivor(t *testing.T) {
	l, small := newAbsorbRepo(t, "main")
	testutil.Git(t, filepath.Join(small, "app"), "switch", "--quiet", "--detach")
	testutil.Git(t, l.app, "worktree", "add", "--quiet", filepath.Join(l.taskDir, "app-small"), "small")
	r := l.absorb("t1", "small")
	if r.code != 0 || !strings.Contains(r.stdout, "app: keeping branch small, checked out in "+filepath.Join(l.taskDir, "app-small")) ||
		!branchExists(t, l.app, "small") {
		t.Errorf("%+v", r)
	}
}

func TestAbsorbRefusals(t *testing.T) {
	l, small := newAbsorbRepo(t, "main")
	mustMH(t, l.root, "task", "new", "old", "--repos", "app", "--no-run")
	mustMH(t, l.root, "task", "archive", "old")
	l.upstream("new.txt", "not fetched yet\n")
	before := testutil.Git(t, l.app, "for-each-ref")
	for _, tt := range []struct {
		survivor string
		code     int
		want     string
	}{
		{"small", 1, "a task can't be absorbed by itself (nothing was changed)\n"},
		{"ABC-12", 1, "a task can't be absorbed by itself (nothing was changed)\n"},
		{"old", 1, "no task matches \"old\" (nothing was changed)\n"},
		{"nope", 1, "no task matches \"nope\" (nothing was changed)\n"},
		{"", 2, "--absorbed-by must not be empty"},
	} {
		if r := l.absorb(tt.survivor, "--force", "small"); r.code != tt.code || !strings.Contains(r.stderr, tt.want) {
			t.Errorf("%q: %+v", tt.survivor, r)
		}
	}
	if !exists(filepath.Join(small, "app", "small.txt")) || testutil.Git(t, l.app, "for-each-ref") != before {
		t.Error("a refused archive changed something")
	}
}
