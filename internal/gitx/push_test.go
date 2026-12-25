package gitx_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestPushCommit(t *testing.T) {
	origin, clone := setup(t)
	refs := func() string { return testutil.Git(t, origin, "for-each-ref") }
	first := testutil.Commit(t, clone, "a.txt", "a\n", "A")
	second := testutil.Commit(t, clone, "b.txt", "b\n", "B")
	hook := func(script string) {
		t.Helper()
		path := filepath.Join(clone, ".git", "hooks", "pre-push")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fails := func(what, sha, branch string, rejected bool, reason string) {
		t.Helper()
		before := refs()
		err := gitx.PushCommit(ctx, clone, sha, branch)
		var pe *gitx.PushError
		if !errors.As(err, &pe) || pe.Rejected != rejected || !strings.HasPrefix(pe.Reason, reason) || (reason == "") != (pe.Reason == "") {
			t.Errorf("%s: %#v", what, err)
		}
		if after := refs(); after != before {
			t.Errorf("%s: refs before:\n%s\nafter:\n%s", what, before, after)
		}
	}

	// An empty ID would delete the branch.
	for _, sha := range []string{"", "HEAD", "main", first[:12], "+" + first} {
		fails("sha "+sha, sha, "main", true, "")
	}
	fails("no branch", first, "", true, "")
	fails("refspec as branch", first, "main:refs/heads/other", true, "")
	fails("unknown commit", strings.Repeat("ab", 20), "main", false, "")

	hook("exit 1")
	fails("pre-push hook", first, "main", true, "")
	// Through a remote helper, that looks like a lost connection.
	testutil.Git(t, clone, "config", "protocol.ext.allow", "always")
	testutil.Git(t, clone, "remote", "set-url", "--push", "origin", "ext::git %s "+origin)
	fails("pre-push hook with a remote helper", first, "main", false, "")
	testutil.Git(t, clone, "remote", "set-url", "--push", "origin", origin+"-gone")
	fails("no remote", first, "main", false, "")
	testutil.Git(t, clone, "config", "--unset", "remote.origin.pushurl")
	hook("exit 0")

	if err := gitx.PushCommit(ctx, clone, first, "main"); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, origin, "rev-parse", "main"); got != first {
		t.Errorf("main is at %s, want %s, not HEAD (%s)", got, first, second)
	}

	testutil.Git(t, clone, "reset", "--quiet", "--hard", first+"~1")
	other := testutil.Commit(t, clone, "c.txt", "c\n", "C")
	testutil.Git(t, clone, "config", "remote.origin.push", "+refs/heads/main:refs/heads/main")
	fails("not a fast-forward", other, "main", true, "[rejected]")
}

// A user's config can make git push the submodules' commits too.
func TestPushCommitLeavesSubmodules(t *testing.T) {
	origin, clone := setup(t)
	subOrigin := testutil.Origin(t)
	testutil.Git(t, clone, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", subOrigin, "sub")
	testutil.Commit(t, filepath.Join(clone, "sub"), "s.txt", "s\n", "Unpushed")
	testutil.Git(t, clone, "add", "sub")
	testutil.Git(t, clone, "commit", "--quiet", "-m", "Add sub")
	testutil.Git(t, clone, "config", "push.recurseSubmodules", "on-demand")
	refs := func() string {
		return testutil.Git(t, origin, "for-each-ref") + "\n" + testutil.Git(t, subOrigin, "for-each-ref")
	}
	before := refs()
	err := gitx.PushCommit(ctx, clone, testutil.Git(t, clone, "rev-parse", "HEAD"), "main")
	if after := refs(); err == nil || after != before {
		t.Errorf("%v; refs before:\n%s\nafter:\n%s", err, before, after)
	}
}
