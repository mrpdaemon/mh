package agentrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
)

// state is the task's worktrees, keyed by folder name.
type state map[string]worktreeState

type worktreeState struct {
	head       string
	statusHash string
	dirty      bool
	unreadable string // why the rest couldn't be read
}

// snapshot records every worktree of the task: those task.toml records and
// unrecorded linked worktrees in the folder, the set `mh task show` lists.
func snapshot(ctx context.Context, taskDir string) state {
	var dirs []string
	if f, err := task.Load(taskDir); err == nil {
		for _, w := range f.Worktrees {
			dirs = append(dirs, w.Dir)
		}
	}
	found, _ := task.WorktreeDirs(taskDir)
	dirs = append(dirs, found...)

	s := state{}
	for _, d := range dirs {
		if _, ok := s[d]; !ok {
			s[d] = readWorktree(ctx, filepath.Join(taskDir, d))
		}
	}
	return s
}

func readWorktree(ctx context.Context, dir string) worktreeState {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return worktreeState{unreadable: "missing"}
	}
	head, err := gitx.Head(ctx, dir)
	if err != nil {
		return worktreeState{unreadable: err.Error()}
	}
	status, err := gitx.StatusPorcelain(ctx, dir)
	if err != nil {
		return worktreeState{unreadable: err.Error()}
	}
	sum := sha256.Sum256([]byte(status))
	return worktreeState{head: head, statusHash: hex.EncodeToString(sum[:]), dirty: status != ""}
}

// heads returns the worktrees that could be read.
func (s state) heads() map[string]WorktreeHead {
	out := map[string]WorktreeHead{}
	for d, w := range s {
		if w.unreadable == "" {
			out[d] = WorktreeHead{Head: w.head, Dirty: w.dirty}
		}
	}
	return out
}

// fileState is a hash of the file at path, "missing", or the error reading it.
func fileState(path string) string {
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "missing"
	case err != nil:
		return "error: " + err.Error()
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// changed lists the folders whose state differs, including ones that appeared or went away.
func (s state) changed(after state) []string {
	var out []string
	for d, v := range s {
		if after[d] != v {
			out = append(out, d)
		}
	}
	for d := range after {
		if _, ok := s[d]; !ok {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out
}
