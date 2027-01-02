package testutil

import (
	"errors"
	"fmt"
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
// core.hooksPath, core.fsmonitor and hook.tree.command are relative paths to scripts that
// are in git. So in a worktree with somebody else's commit, git runs the scripts of that
// commit. Each script logs that it ran.
type TreeCode struct {
	// Named is whether hook.tree.command is set, for a script "named". That needs git 2.55:
	// older versions have no such hooks, or can't turn them off by event.
	Named bool

	log string
}

// NewTreeCode commits the scripts to the checked-out branch of the main checkout clone, as
// those of "user", pushes that, and then sets the paths in clone's config.
func NewTreeCode(t testing.TB, clone string) *TreeCode {
	t.Helper()
	c := &TreeCode{log: filepath.Join(tempDir(t), "ran.log")}
	c.Commit(t, clone, "user")
	Git(t, clone, "push", "--quiet", "origin", "HEAD")
	Git(t, clone, "config", "core.hooksPath", treeHooks)
	Git(t, clone, "config", "core.fsmonitor", treeHooks+"/fsmonitor")
	if c.Named = gitAtLeast(t, 2, 55); c.Named {
		Git(t, clone, "config", "hook.tree.command", treeHooks+"/named")
		for _, event := range treeHookNames {
			Git(t, clone, "config", "--add", "hook.tree.event", event)
		}
	}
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
	script(filepath.Join(treeHooks, "named"), "")
	script(TreeInit, "")
	off := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "hook.tree.enabled=false"}
	Git(t, dir, append(off, "add", "--", treeHooks, TreeInit)...)
	Git(t, dir, append(off, "commit", "--quiet", "-m", "Scripts of "+by)...)
	return Git(t, dir, append(off, "rev-parse", "HEAD")...)
}

func gitAtLeast(t testing.TB, major, minor int) bool {
	t.Helper()
	var gotMajor, gotMinor int
	version := Git(t, tempDir(t), "version")
	if _, err := fmt.Sscanf(version, "git version %d.%d", &gotMajor, &gotMinor); err != nil {
		t.Fatalf("%q: %v", version, err)
	}
	return gotMajor > major || gotMajor == major && gotMinor >= minor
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
