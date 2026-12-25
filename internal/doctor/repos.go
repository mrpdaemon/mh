package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/xdg"
)

func repoPathKey(name string) string { return config.KeyPath("repos", name, "path") }

// isRepoPath reports whether key is a repo's path, whose problems are left to checkRepos.
func (c *checker) isRepoPath(key string) bool {
	return slices.ContainsFunc(c.repoNames(), func(name string) bool { return repoPathKey(name) == key })
}

func (c *checker) repoNames() []string { return sortedKeys(c.l.Config.Repos) }

func (c *checker) checkRepos(ctx context.Context) {
	names := c.repoNames()
	if len(names) == 0 {
		c.ok("repos", "none registered; mh repo add <path|url> adds one")
		return
	}
	skipped := false
	for _, name := range names {
		if !c.checkRepo(ctx, name) {
			skipped = true
		}
	}
	if skipped {
		c.warn("repos", "fix git first", "not checked, since git doesn't work")
	}
}

// checkRepo reports false if it needs git, and git doesn't work.
func (c *checker) checkRepo(ctx context.Context, name string) bool {
	r := c.l.Config.Repos[name]
	label, key := "repo "+name, repoPathKey(name)
	setPath := fmt.Sprintf("correct %s, or run mh repo rm %s", key, name)

	// Load leaves a path as written if it can't expand it.
	if ke := c.keyError(key); ke != nil && (!filepath.IsAbs(r.Path) || strings.ContainsAny(r.Path, "{}")) {
		c.fail(label, setPath, "%s: %s (from %s)", key, ke.Message, ke.Source)
		return true
	}
	path := xdg.ShortenHome(r.Path)
	if _, err := os.Stat(r.Path); errors.Is(err, fs.ErrNotExist) {
		c.fail(label, "clone it there, or "+setPath, "%s doesn't exist", path)
		return true
	} else if err != nil {
		c.fail(label, setPath, "%v", err)
		return true
	}
	if !c.gitWorks() {
		return false
	}

	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	f := checkCheckout(ctx, r, name)
	if ctx.Err() != nil {
		f = Finding{Status: Fail, Message: fmt.Sprintf("git didn't answer within %s in %s", gitTimeout, path), Fix: "find out why " + gitx.CommandLine(r.Path, []string{"status"}) + " hangs"}
	}
	f.Name = label
	c.add(f)
	return true
}

// checkCheckout checks the checkout at r.Path, and what mh needs to know about its remote.
func checkCheckout(ctx context.Context, r *config.Repo, name string) Finding {
	path := xdg.ShortenHome(r.Path)
	if _, err := repo.MainCheckout(ctx, r.Path); err != nil {
		return Finding{Status: Fail, Message: err.Error(), Fix: "set " + repoPathKey(name) + " to a main checkout"}
	}
	if _, err := gitx.RemoteURL(ctx, r.Path, "origin"); err != nil {
		return Finding{
			Status: Fail, Message: path + " has no remote named origin",
			Fix: gitx.CommandLine(r.Path, []string{"remote", "add", "origin"}) + " <url>",
		}
	}
	branch := gitx.DefaultBranch(ctx, r.Path, r.DefaultBranch)
	branchKey := config.KeyPath("repos", name, "default_branch")
	_, known, err := gitx.BranchExists(ctx, r.Path, branch)
	if err != nil {
		return Finding{Status: Fail, Message: err.Error(), Fix: "repair the checkout"}
	}
	if _, ok := gitx.OriginHead(ctx, r.Path); !ok && r.DefaultBranch == "" {
		message := fmt.Sprintf("the default branch isn't known, so mh guesses %s: %s isn't set, and there's no origin/HEAD", branch, branchKey)
		if !known {
			message += fmt.Sprintf(" and no origin/%s", branch)
		}
		return Finding{
			Status: Warn, Message: message,
			Fix: gitx.CommandLine(r.Path, []string{"remote", "set-head", "origin", "--auto"}) + ", or set " + branchKey,
		}
	}
	if !known {
		return Finding{
			Status: Warn, Message: fmt.Sprintf("the default branch is %s, but there's no origin/%s in %s", branch, branch, path),
			Fix: gitx.CommandLine(r.Path, []string{"fetch", "origin"}) + ", or correct " + branchKey,
		}
	}
	return Finding{Status: OK, Message: fmt.Sprintf("%s, default branch %s", path, branch)}
}
