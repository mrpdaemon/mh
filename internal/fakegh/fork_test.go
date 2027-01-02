package fakegh_test

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestFork(t *testing.T) {
	testutil.Env(t)
	hub := testutil.FakeGH(t)
	origin := testutil.OriginFor(t, "acme", "app")
	fork := testutil.Fork(t, origin, "octocat")
	// Cloned first, since a clone of a local repo gets all of its objects, also those at no ref.
	early, late := testutil.Clone(t, origin), testutil.Clone(t, origin)
	clone := testutil.Clone(t, fork)
	first := testutil.Commit(t, clone, "f.txt", "1\n", "First")
	hub.Push(clone, "b")
	n := hub.OpenFork(origin, fork, "b", "main")
	same := hub.Open(origin, "main", "main")

	check := func(when, head string) {
		t.Helper()
		hub.Edit(n, func(pr *fakegh.PR) {
			if pr.Head != head || !pr.Fork || pr.Repo != "acme/app" || pr.Author != "octocat" || pr.Title != "First" {
				t.Errorf("%s: %+v, want head %s", when, pr, head)
			}
		})
		want := fmt.Sprintf("%s refs/pull/%d/head", head, n)
		if refs := testutil.Git(t, origin, "for-each-ref", "--format=%(objectname) %(refname)", "--contains", head); refs != want {
			t.Errorf("%s: the base repo has it at %q, want %q", when, refs, want)
		}
	}
	check("opened", first)
	second := testutil.Commit(t, clone, "f.txt", "2\n", "Second")
	hub.Push(clone, "b")
	check("pushed", second)
	testutil.Git(t, clone, "reset", "--quiet", "--hard", first)
	third := testutil.Commit(t, clone, "f.txt", "3\n", "Third")
	hub.Push(clone, "b")
	check("force-pushed", third)
	hub.Push(clone, "main")
	hub.Edit(same, func(pr *fakegh.PR) {
		if pr.Head == third {
			t.Error("a push to the fork's main moved a PR of the base repo's main")
		}
	})

	// A reader of the base repo can also get a replaced commit as long as GitHub has it.
	fetch := func(reader, what string) (string, error) {
		out, err := exec.Command("git", "-C", reader, "fetch", "--quiet", "origin", what).CombinedOutput()
		return string(out), err
	}
	if out, err := fetch(early, second); err != nil {
		t.Errorf("a replaced commit: %v, %s", err, out)
	}
	hub.Forget(origin, second)
	if out, err := fetch(late, second); err == nil || !strings.Contains(out, "not our ref "+second) {
		t.Errorf("a forgotten commit: %v, %s", err, out)
	}
	if out, err := fetch(late, fmt.Sprintf("refs/pull/%d/head", n)); err != nil || testutil.Git(t, late, "rev-parse", "FETCH_HEAD") != third {
		t.Errorf("the head: %v, %s", err, out)
	}
}
