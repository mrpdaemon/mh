// Package claudecode is the built-in Claude Code harness (design §12): the
// coordinator's launch command, the generated plugin that provides
// /mh:new-task, /mh:task-summary, /mh:find-task-repos, /mh:cleanup-branches and
// mh's hooks, and the transcript reader.
package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/xdg"
)

const (
	PluginName      = "mh"
	MarketplaceName = "mh"
	// NewTaskCommand is how --plugin-dir sessions invoke the command: plugin
	// commands are namespaced, and the bare /new-task is unknown (§18).
	NewTaskCommand = "/" + PluginName + ":new-task"
)

const newTaskMD = `---
description: Start or resume the mh coordinator for the current task
argument-hint: "[source…]"
allowed-tools: Bash(mh role:*)
disable-model-invocation: true
---
!` + "`mh role coordinator`" + `

## Arguments
$ARGUMENTS
`

const taskSummaryMD = `---
description: Summarize an mh task, by default the current one
argument-hint: "[task]"
allowed-tools: Bash(mh role:*)
disable-model-invocation: true
---
!` + "`mh role task-summary`" + `

## Arguments
$ARGUMENTS
`

const findTaskReposMD = `---
description: Find which repos an issue touches before creating an mh task
argument-hint: "[issue]"
allowed-tools: Bash(mh role:*)
disable-model-invocation: true
---
!` + "`mh role find-task-repos`" + `

## Arguments
$ARGUMENTS
`

const cleanupBranchesMD = `---
description: Explain leftover branches and delete the ones you name
argument-hint: "[repo...]"
allowed-tools: Bash(mh role:*)
disable-model-invocation: true
---
!` + "`mh role cleanup-branches`" + `

## Arguments
$ARGUMENTS
`

// hooksJSON runs mh without a shell. Claude Code cancels SessionEnd hooks after
// 1.5 s, whatever their timeout says.
const hooksJSON = `{
  "hooks": {
    "SessionStart": [{"hooks": [{"type": "command", "command": "mh", "args": ["hook", "session-start"], "timeout": 10}]}],
    "SessionEnd": [{"hooks": [{"type": "command", "command": "mh", "args": ["hook", "session-end"], "timeout": 10}]}],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "mh", "args": ["hook", "prompt-submit"], "timeout": 10}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "mh", "args": ["hook", "stop"], "timeout": 30}]}],
    "StopFailure": [{"hooks": [{"type": "command", "command": "mh", "args": ["hook", "turn-aborted"], "timeout": 10}]}],
    "Interrupt": [{"hooks": [{"type": "command", "command": "mh", "args": ["hook", "turn-aborted"], "timeout": 10}]}],
    "Notification": [{"matcher": "permission_prompt", "hooks": [{"type": "command", "command": "mh", "args": ["hook", "notification"], "timeout": 10}]}],
    "PermissionRequest": [{"matcher": "*", "hooks": [{"type": "command", "command": "mh", "args": ["hook", "permission-request"], "timeout": 10}]}],
    "PostToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "mh", "args": ["hook", "post-tool"], "timeout": 10}]}],
    "PostToolUseFailure": [{"matcher": "*", "hooks": [{"type": "command", "command": "mh", "args": ["hook", "post-tool"], "timeout": 10}]}]
  }
}
`

const description = "Start or resume the mh coordinator with /mh:new-task, summarize a task with /mh:task-summary, scope repos with /mh:find-task-repos, and clean up leftover branches with /mh:cleanup-branches"

// Dir is the generated plugin's parent folder, which doubles as the local
// marketplace for --global installs.
func Dir() (string, error) {
	d, err := xdg.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "claude-code"), nil
}

// PluginDir is the generated plugin, passed to claude with --plugin-dir.
func PluginDir() (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "plugin"), nil
}

// Files returns the plugin's files by path relative to the plugin folder.
func Files(version string) (map[string][]byte, error) {
	manifest, err := json.MarshalIndent(map[string]string{
		"name": PluginName, "version": version, "description": description,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		filepath.Join(".claude-plugin", "plugin.json"):   append(manifest, '\n'),
		filepath.Join("commands", "new-task.md"):         []byte(newTaskMD),
		filepath.Join("commands", "task-summary.md"):     []byte(taskSummaryMD),
		filepath.Join("commands", "find-task-repos.md"):  []byte(findTaskReposMD),
		filepath.Join("commands", "cleanup-branches.md"): []byte(cleanupBranchesMD),
		filepath.Join("hooks", "hooks.json"):             []byte(hooksJSON),
	}, nil
}

// EnsurePlugin regenerates the plugin in dir when its content differs from
// what's on disk, and reports whether it did.
func EnsurePlugin(dir, version string) (bool, error) {
	want, err := Files(version)
	if err != nil {
		return false, err
	}
	if upToDate(dir, want) {
		return false, nil
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return false, err
	}
	changed := false
	// The lock serializes concurrent launches; the loser finds the plugin up to date.
	err = fsx.WithLock(filepath.Join(parent, ".lock"), func() error {
		if upToDate(dir, want) {
			return nil
		}
		// Leftovers from an interrupted regeneration; only the lock holder makes these.
		stale, _ := filepath.Glob(filepath.Join(parent, ".plugin-*"))
		for _, p := range stale {
			_ = os.RemoveAll(p)
		}
		tmp, err := os.MkdirTemp(parent, ".plugin-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		for _, rel := range slices.Sorted(maps.Keys(want)) {
			p := filepath.Join(tmp, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, want[rel], 0o644); err != nil {
				return err
			}
		}
		if err := os.Chmod(tmp, 0o755); err != nil {
			return err
		}
		// dir is missing only between these two renames.
		old := tmp + ".old"
		if err := os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.Rename(tmp, dir); err != nil {
			_ = os.Rename(old, dir)
			return err
		}
		changed = true
		return os.RemoveAll(old)
	})
	return changed, err
}

func upToDate(dir string, want map[string][]byte) bool {
	have, err := readTree(dir, nil)
	return err == nil && maps.EqualFunc(have, want, bytes.Equal)
}

// readTree reads every regular file under dir, keyed by relative path, except
// the files and folders for which skip, if any, is true.
func readTree(dir string, skip func(rel string) bool) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		skipped := skip != nil && skip(rel)
		switch {
		case skipped && d.IsDir():
			return fs.SkipDir
		case skipped, d.IsDir():
			return nil
		}
		if files[rel], err = os.ReadFile(p); err != nil {
			return err
		}
		return nil
	})
	return files, err
}

// LaunchCommand is the coordinator's argv (§12.1).
func LaunchCommand(c *config.Config, pluginDir, source string) []string {
	return append(baseCommand(c, pluginDir), harness.InitialPrompt(NewTaskCommand, source))
}

// baseCommand ends with --plugin-dir, which takes one value. --allowedTools, or
// launch_args that end in a flag like it, would swallow a prompt right after them.
func baseCommand(c *config.Config, pluginDir string) []string {
	argv := []string{"claude"}
	role := c.Roles.Coordinator
	if m := c.ResolveModel(role.Model); m != "" {
		argv = append(argv, "--model", m)
	}
	if role.Effort != "" {
		argv = append(argv, "--effort", role.Effort)
	}
	if h := c.Harnesses[config.HarnessClaudeCode]; h != nil {
		argv = append(argv, h.LaunchArgs...)
	}
	argv = append(append(argv, "--allowedTools"), rules(allowed)...)
	return append(argv, "--plugin-dir", pluginDir)
}

// Install regenerates the plugin and validates it with `claude plugin
// validate`. With global, it also registers the plugin's folder as a local
// marketplace and installs the plugin from it for the user.
// errOut receives MH_DEBUG command lines.
func Install(ctx context.Context, version string, global bool, out, errOut io.Writer) error {
	claude, err := exec.LookPath("claude")
	if err != nil {
		return errors.New("claude not found on PATH; install Claude Code first")
	}
	dir, err := PluginDir()
	if err != nil {
		return err
	}
	changed, err := EnsurePlugin(dir, version)
	if err != nil {
		return err
	}
	state := "up to date"
	if changed {
		state = "generated"
	}
	fmt.Fprintf(out, "plugin: %s (%s)\n", dir, state)
	if _, err := runClaude(ctx, errOut, claude, "plugin", "validate", dir); err != nil {
		return err
	}
	fmt.Fprintln(out, "plugin: valid")
	if !global {
		return nil
	}
	mkt, err := writeMarketplace()
	if err != nil {
		return err
	}
	if _, err := runClaude(ctx, errOut, claude, "plugin", "validate", mkt); err != nil {
		return err
	}
	var marketplaces []struct{ Name string }
	if err := claudeJSON(ctx, errOut, claude, &marketplaces, "plugin", "marketplace", "list", "--json"); err != nil {
		return err
	}
	verb, args := "added", []string{"plugin", "marketplace", "add", mkt}
	if slices.ContainsFunc(marketplaces, func(m struct{ Name string }) bool { return m.Name == MarketplaceName }) {
		verb, args = "updated", []string{"plugin", "marketplace", "update", MarketplaceName}
	}
	if _, err := runClaude(ctx, errOut, claude, args...); err != nil {
		return err
	}
	fmt.Fprintf(out, "marketplace %s: %s (%s)\n", MarketplaceName, verb, mkt)
	var plugins []struct{ ID string }
	if err := claudeJSON(ctx, errOut, claude, &plugins, "plugin", "list", "--json"); err != nil {
		return err
	}
	id := PluginName + "@" + MarketplaceName
	verb, args = "installed", []string{"plugin", "install", id}
	if slices.ContainsFunc(plugins, func(p struct{ ID string }) bool { return p.ID == id }) {
		verb, args = "updated", []string{"plugin", "update", id}
	}
	if _, err := runClaude(ctx, errOut, claude, args...); err != nil {
		return err
	}
	fmt.Fprintf(out, "plugin %s: %s for your user; restart running Claude Code sessions to pick it up\n", id, verb)
	return nil
}

// writeMarketplace writes the local marketplace manifest next to the plugin.
func writeMarketplace() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(map[string]any{
		"name":  MarketplaceName,
		"owner": map[string]string{"name": "mh"},
		"plugins": []map[string]string{{
			"name": PluginName, "source": "./plugin", "description": description,
		}},
	}, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o755); err != nil {
		return "", err
	}
	return dir, fsx.WriteFileAtomic(filepath.Join(dir, ".claude-plugin", "marketplace.json"), append(data, '\n'), 0o644)
}

func runClaude(ctx context.Context, debug io.Writer, claude string, args ...string) ([]byte, error) {
	if os.Getenv("MH_DEBUG") == "1" {
		fmt.Fprintln(debug, "+ "+runner.Quote(append([]string{claude}, args...)))
	}
	cmd := exec.CommandContext(ctx, claude, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String() + "\n" + stdout.String())
		return nil, fmt.Errorf("claude %s: %w\n%s", strings.Join(args, " "), err, msg)
	}
	return stdout.Bytes(), nil
}

func claudeJSON(ctx context.Context, debug io.Writer, claude string, v any, args ...string) error {
	out, err := runClaude(ctx, debug, claude, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("claude %s: unexpected output: %w", strings.Join(args, " "), err)
	}
	return nil
}
