package gates

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/task"
)

// Refused returns an error if mh runs in the process of a role that may not use
// command, such as "mh task land". Commands that only the coordinator may run
// call it before they do anything else.
func Refused(command string) error {
	switch role := os.Getenv("MH_ROLE"); role {
	case prompt.RoleBuilder, prompt.RoleExplorer, prompt.RoleReviewer:
		return fmt.Errorf("%s is refused for the %s (MH_ROLE=%s); only the coordinator does this", command, role, role)
	}
	return nil
}

// pushBlock replaces the start of a blocked URL. git takes it for the path of a
// local repo and shows it in the error, so it says why the push failed.
const pushBlock = "/mh blocks pushes to this repo; only the coordinator pushes: "

// PushBlock returns the variables that make git refuse to push to the repos of
// the task in taskDir, by remote name or URL. env is the rest of the process's
// environment, whose GIT_CONFIG_* entries stay in effect.
func PushBlock(ctx context.Context, c *config.Config, taskDir string, env []string) ([]string, error) {
	n, err := configCount(env)
	if err != nil {
		return nil, err
	}
	dirs, err := repoDirs(c, taskDir)
	if err != nil {
		return nil, err
	}
	var urls, pushURLs []string
	for _, dir := range dirs {
		u, p, err := gitx.RemoteURLs(ctx, dir)
		if err != nil {
			return nil, fmt.Errorf("can't block pushes, since the remotes of %s can't be read: %w", dir, err)
		}
		urls, pushURLs = append(urls, u...), append(pushURLs, p...)
	}

	var block []string
	add := func(key string, values []string) {
		slices.Sort(values)
		for _, v := range slices.Compact(values) {
			block = append(block, fmt.Sprintf("GIT_CONFIG_KEY_%d=url.%s.%s", n, pushBlock, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, v))
			n++
		}
	}
	add("pushInsteadOf", urls)
	// git ignores pushInsteadOf for a remote with a pushurl. If that's also a
	// remote's url, this blocks fetching from it too.
	add("insteadOf", pushURLs)
	if block == nil {
		return nil, nil
	}
	return append(block, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n)), nil
}

// configCount returns how many GIT_CONFIG_KEY_<n> entries env has.
func configCount(env []string) (int, error) {
	count := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			count = v // the last one wins, as in os/exec
		}
	}
	if count == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(count)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("can't block pushes, since GIT_CONFIG_COUNT is %q, not a number", count)
	}
	return n, nil
}

// repoDirs returns a checkout of each of the task's repos: its worktrees,
// unrecorded ones included, or the main checkout for a worktree that's missing.
func repoDirs(c *config.Config, taskDir string) ([]string, error) {
	f, err := task.Load(taskDir)
	if err != nil {
		return nil, err
	}
	found, err := task.WorktreeDirs(taskDir)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, w := range f.Worktrees {
		dir := filepath.Join(taskDir, w.Dir)
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			r := c.Repos[w.Repo]
			if r == nil {
				return nil, fmt.Errorf("can't block pushes to %s: its worktree %s is missing, and the repo isn't registered", w.Repo, dir)
			}
			dir = r.Path
		}
		dirs = append(dirs, dir)
	}
	for _, d := range found {
		if dir := filepath.Join(taskDir, d); !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}
