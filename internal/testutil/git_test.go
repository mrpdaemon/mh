package testutil

import (
	"bytes"
	"testing"
)

func TestOriginOn(t *testing.T) {
	Env(t)
	for _, branch := range []string{"main", "master"} {
		t.Run(branch, func(t *testing.T) {
			first, second := OriginOn(t, branch), OriginOn(t, branch)
			for _, origin := range []string{first, second} {
				Git(t, origin, "fsck", "--strict")
				if got := Git(t, origin, "symbolic-ref", "HEAD"); got != "refs/heads/"+branch {
					t.Errorf("HEAD = %s", got)
				}
				if got := Git(t, origin, "log", "--format=%s", branch); got != "Add file.txt\nInitial commit" {
					t.Errorf("log = %q", got)
				}
			}

			base := Git(t, second, "rev-parse", branch)
			clone := Clone(t, first)
			pushed := Commit(t, clone, "new.txt", "x\n", "Add new.txt")
			Git(t, clone, "push", "--quiet", "origin", branch)
			if got := Git(t, first, "rev-parse", branch); got != pushed {
				t.Errorf("the first origin is at %s after a push of %s", got, pushed)
			}
			for name, origin := range map[string]string{"second": second, "later": OriginOn(t, branch)} {
				if got := Git(t, origin, "rev-parse", branch); got != base {
					t.Errorf("the %s origin is at %s after a push to the first, want %s", name, got, base)
				}
			}
		})
	}
}

func TestOriginOnCopiesAll(t *testing.T) {
	Env(t)
	// Fixed dates and a branch of its own, so that both have the same commit IDs.
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-02T03:04:05Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-02T03:04:05Z")
	built := byPath(readTree(t, buildOrigin(t, "copies-all")))
	copied := byPath(readTree(t, OriginOn(t, "copies-all")))
	for path, want := range built {
		got, ok := copied[path]
		switch {
		case !ok:
			t.Errorf("%s (%v) is missing in the copy", path, want.mode)
		case got.mode != want.mode:
			t.Errorf("%s: mode %v in the copy, want %v", path, got.mode, want.mode)
		case !bytes.Equal(got.data, want.data):
			t.Errorf("%s: the copy has other content", path)
		}
	}
	for path, e := range copied {
		if _, ok := built[path]; !ok {
			t.Errorf("%s (%v) is only in the copy", path, e.mode)
		}
	}
}

func byPath(tree []treeEntry) map[string]treeEntry {
	m := map[string]treeEntry{}
	for _, e := range tree {
		m[e.path] = e
	}
	return m
}
