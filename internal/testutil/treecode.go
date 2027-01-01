package testutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TreeInit is a script that TreeCode has in its commits, for a repo's init commands.
const TreeInit = "./init.sh"

const treeHooks = ".hooks"

// treeHookNames are the hooks that a git command of mh's could run.
var treeHookNames = []string{
	"post-checkout", "post-index-change", "reference-transaction", "pre-commit", "prepare-commit-msg", "commit-msg",
	"post-commit", "pre-merge-commit", "post-merge", "pre-rebase", "post-rewrite", "pre-push", "pre-auto-gc",
}

// TreeCode is a repo that runs code from its own tree, as some hook managers set it up:
// core.hooksPath and core.fsmonitor are relative paths to scripts that are in git. So in a
// worktree with somebody else's commit, git runs the scripts of that commit. Each script
// logs that it ran.
type TreeCode struct {
	log string
}

// NewTreeCode commits the scripts to the checked-out branch of the main checkout clone, as
// those of "user", pushes that, and then sets the two paths in clone's config.
func NewTreeCode(t testing.TB, clone string) *TreeCode {
	t.Helper()
	c := &TreeCode{log: filepath.Join(tempDir(t), "ran.log")}
	c.Commit(t, clone, "user")
	Git(t, clone, "push", "--quiet", "origin", "HEAD")
	Git(t, clone, "config", "core.hooksPath", treeHooks)
	Git(t, clone, "config", "core.fsmonitor", treeHooks+"/fsmonitor")
	return c
}

// Commit commits by's version of all the scripts in the checkout at dir, and returns the
// commit ID. None of them run for that.
func (c *TreeCode) Commit(t testing.TB, dir, by string) string {
	t.Helper()
	script := func(file, more string) {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, "#!/bin/sh\necho '"+by+"' \"${0##*/}\" >>'"+c.log+"'\n"+more)
		// git ignores a hook that isn't executable.
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range treeHookNames {
		script(filepath.Join(treeHooks, name), "")
	}
	script(filepath.Join(treeHooks, "fsmonitor"), `printf 'token\0/\0'`+"\n") // anything may have changed
	script(TreeInit, "")
	off := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false"}
	Git(t, dir, append(off, "add", "--", treeHooks, TreeInit)...)
	Git(t, dir, append(off, "commit", "--quiet", "-m", "Scripts of "+by)...)
	return Git(t, dir, append(off, "rev-parse", "HEAD")...)
}

// Ran returns what has run since the last call, such as "user post-checkout", sorted and
// each once.
func (c *TreeCode) Ran(t testing.TB) []string {
	t.Helper()
	b, err := os.ReadFile(c.log)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(c.log); err != nil {
		t.Fatal(err)
	}
	ran := strings.Split(strings.TrimSpace(string(b)), "\n")
	slices.Sort(ran)
	return slices.Compact(ran)
}
