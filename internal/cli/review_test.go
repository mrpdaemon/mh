package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/review"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// refreshFixture has the review rev of octocat's pull requests one and two for acme/app.
type refreshFixture struct {
	t                        *testing.T
	hub                      *fakegh.Hub
	dir, origin, app, author string
	one, two                 int
	config                   *config.Config
}

func newRefreshFixture(t *testing.T) *refreshFixture {
	t.Helper()
	e := testutil.Env(t)
	f := &refreshFixture{t: t, hub: testutil.FakeGH(t), dir: filepath.Join(e.Root, "tasks", "rev"), origin: testutil.OriginFor(t, "acme", "app")}
	f.app = testutil.Clone(t, f.origin) // before the pull requests, whose commits it would copy
	fork := testutil.Fork(t, f.origin, "octocat")
	f.author = testutil.Clone(t, fork)
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+filepath.Dir(f.dir)+"\"\n[identity]\nreview_marker = \"[mh]\"\n"+
		"[repos.app]\npath = \""+f.app+"\"\nkind = \"github\"\n")
	t.Chdir(e.Root)
	newReview(t, "rev")
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.config = l.Config
	for branch, n := range map[string]*int{"one": &f.one, "two": &f.two} {
		testutil.Git(t, f.author, "switch", "--quiet", "-c", branch, "origin/main")
		head := f.push(branch)
		*n = f.hub.OpenFork(f.origin, fork, branch, "main")
		if err := github.FetchHead(context.Background(), f.app, *n, head); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{f.one, f.two} {
		err := task.Update(f.dir, func(file *task.File) error {
			_, err := task.AddPRWorktree(context.Background(), f.config, f.dir, file, "app", n, testutil.Git(t, f.origin, "rev-parse", fmt.Sprintf("refs/pull/%d/head", n)))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// push commits to a branch of the author's and pushes it. The main checkout doesn't have that yet.
func (f *refreshFixture) push(branch string) (head string) {
	f.t.Helper()
	testutil.Git(f.t, f.author, "switch", "--quiet", branch)
	head = testutil.Commit(f.t, f.author, branch+".txt", time.Now().String()+"\n", "Change")
	f.hub.Push(f.author, branch)
	if has, err := gitx.CommitExists(context.Background(), f.app, head); err != nil || has {
		f.t.Fatalf("the main checkout has the new commit: %v, %v", has, err)
	}
	return head
}

func TestReviewRefresh(t *testing.T) {
	f := newRefreshFixture(t)
	check := func(wantCode int, want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"review", "refresh"}, args...)...); code != wantCode || out != want || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q, stdout:\n%s\nwant:\n%s", args, code, errOut, out, want)
		}
	}
	at := func(n int) string {
		return testutil.Git(t, filepath.Join(f.dir, fmt.Sprintf("app-pr-%d", n)), "rev-parse", "HEAD")[:12]
	}
	one, two := fmt.Sprintf("app#%d: ", f.one), fmt.Sprintf("app#%d: ", f.two)
	check(ExitOK, one+"unchanged at "+at(f.one)+"\n"+two+"unchanged at "+at(f.two)+"\n", "rev")

	// In the task's folder, or that of a worktree.
	before := at(f.one)
	f.hub.RequestReview(f.one, fakegh.DefaultLogin)
	f.hub.Comment(f.one, "octocat", "Ping.")
	next := f.push("one")[:12]
	f.hub.Close(f.two)
	writeTestFile(t, filepath.Join(f.dir, "app-pr-"+fmt.Sprint(f.two), "mine.txt"), "")
	t.Chdir(filepath.Join(f.dir, "app-pr-"+fmt.Sprint(f.one)))
	check(ExitOK, one+"moved from "+before+" to "+next+"; 1 new answer; your review is requested\n"+
		two+"unchanged at "+at(f.two)+", but its worktree isn't as mh left it: uncommitted changes; closed\n")

	f.hub.Submit(f.one, fakegh.DefaultLogin, "COMMENTED", "[mh]")
	testutil.Git(t, f.author, "switch", "--quiet", "one")
	testutil.Git(t, f.author, "reset", "--quiet", "--hard", "HEAD~1")
	replaced := f.push("one")[:12]
	f.hub.Comment(f.two, "octocat", "One.")
	f.hub.Comment(f.two, "octocat", "Two.")
	f.hub.Edit(f.two, func(pr *fakegh.PR) { pr.State = "OPEN" })
	old, newer := at(f.two), f.push("two")[:12]
	check(ExitOK, one+"moved from "+next+" to "+replaced+"\n  note: no since.diff: the commit of round 1 was replaced by a force-push\n"+
		two+"not moved from "+old+" to "+newer+": uncommitted changes; 2 new answers\n")

	// One fails, and the other is done.
	f.hub.Edit(f.one, func(pr *fakegh.PR) { pr.Repo = "acme/other" })
	check(ExitFailure, one+"not looked up: GitHub has no pull request acme/app#"+fmt.Sprint(f.one)+"\n"+
		two+"not moved from "+old+" to "+newer+": uncommitted changes\n")
	code, out, errOut := run(t, "review", "refresh", "--json")
	var rep review.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != ExitFailure || errOut != "" || rep.Task != "rev" || len(rep.PRs) != 2 {
		t.Fatalf("exit %d, %v, stderr %q\n%s", code, err, errOut, out)
	}
	if got := rep.PRs[0]; got.Result != review.Failed || got.Seen != nil || got.Notes == nil {
		t.Errorf("%+v", got)
	}
	if got := rep.PRs[1]; got.Result != review.NotMoved || got.Worktree != fmt.Sprintf("app-pr-%d", f.two) || got.Seen == nil || got.To[:12] != newer || got.State != github.Open {
		t.Errorf("%+v", got)
	}
	for _, key := range []string{`"new_answers": 0`, `"requested": false`, `"seen": null`, `"warnings": []`} {
		if !strings.Contains(out, key) {
			t.Errorf("no %s in\n%s", key, out)
		}
	}

	code, out, errOut = run(t, "review", "refresh", "--set", "identity.review_marker=")
	if code != ExitFailure || !strings.HasPrefix(errOut, "mh: warning: identity.review_marker isn't set") || strings.Count(errOut, "\n") != 1 || strings.Count(out, "\n") != 2 {
		t.Errorf("without a marker: exit %d, stderr %q\n%s", code, errOut, out)
	}
}

func TestReviewRefreshUsage(t *testing.T) {
	taskSetup(t)
	newReview(t, "rev")
	if code, out, errOut := run(t, "review", "refresh", "rev"); code != ExitOK || out != "rev has no pull requests\n" || errOut != "" {
		t.Errorf("without pull requests: exit %d, stderr %q, stdout %q", code, errOut, out)
	}
	for _, args := range [][]string{{"review", "refresh", "rev", "x"}, {"review", "nope"}} {
		if code, _, errOut := run(t, args...); code != ExitUsage {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
	if code, out, _ := run(t, "review"); code != ExitOK || !strings.Contains(out, "\n  refresh ") {
		t.Errorf("mh review: exit %d\n%s", code, out)
	}
}

// Under the push block of the session, where git itself can't fetch if the pushurl is the URL.
func TestReviewRefreshInSession(t *testing.T) {
	for name, pushURL := range map[string]bool{"without a pushurl": false, "with the URL as the pushurl": true} {
		t.Run(name, func(t *testing.T) {
			f := newRefreshFixture(t)
			if pushURL {
				testutil.Git(t, f.app, "config", "remote.origin.pushurl", testutil.Git(t, f.app, "config", "remote.origin.url"))
			}
			env, err := gates.TreeEnv(context.Background(), f.config, f.dir, os.Environ())
			if err != nil {
				t.Fatal(err)
			}
			for _, kv := range env {
				if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_CONFIG_") {
					t.Setenv(k, v)
				}
			}
			t.Setenv("MH_ROLE", "coordinator")
			t.Setenv("MH_TASK", "rev")
			out, err := exec.Command("git", "-C", f.app, "push", "origin", "main:pushed").CombinedOutput()
			if err == nil || !strings.Contains(string(out), "mh blocks pushes") {
				t.Errorf("control: git push: %v, %s", err, out)
			}
			if out, err := exec.Command("git", "-C", f.app, "fetch", "origin").CombinedOutput(); pushURL != (err != nil) {
				t.Errorf("control: git fetch: %v, %s", err, out)
			}

			f.hub.Submit(f.one, fakegh.DefaultLogin, "COMMENTED", "[mh]")
			head := f.push("one")
			code, stdout, errOut := run(t, "review", "refresh")
			if code != ExitOK || !strings.Contains(stdout, fmt.Sprintf("app#%d: moved from ", f.one)) || errOut != "" {
				t.Errorf("exit %d, stderr %q\n%s", code, errOut, stdout)
			}
			if got := testutil.Git(t, filepath.Join(f.dir, fmt.Sprintf("app-pr-%d", f.one)), "rev-parse", "HEAD"); got != head {
				t.Errorf("at %s, want %s", got, head)
			}
			if _, err := os.Stat(filepath.Join(f.dir, "prs", fmt.Sprintf("app-pr-%d", f.one), "since.diff")); err != nil {
				t.Error(err)
			}
		})
	}
}

// What's printed can have text from the pull request in it.
func TestPrintRefresh(t *testing.T) {
	var out bytes.Buffer
	printRefresh(&out, &review.Report{Task: "rev", PRs: []*review.PR{
		{Repo: "app", Number: 1, Result: review.Failed, Reasons: []string{"a\x1b[2J\nb"}, Notes: []string{"c\x1b]0;\x07d\u009b"}},
	}})
	if want := "app#1: a [2J b\n  note: c ]0; d \n"; out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
}
