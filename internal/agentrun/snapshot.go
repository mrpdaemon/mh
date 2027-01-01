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

	"github.com/mrpdaemon/mh/internal/gates"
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

// snapshot records every worktree of the task, and a builder's even if it's gone:
// worktreeDirs leaves out an unrecorded one without its .git file.
func snapshot(ctx context.Context, taskDir string, builders ...string) state {
	s := state{}
	f, err := task.Load(taskDir)
	if err == nil && gates.Untrusted(f) {
		ctx = gitx.WithoutHooks(ctx)
	}
	dirs := worktreeDirs(taskDir)
	for _, d := range builders {
		if d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	for _, d := range dirs {
		s[d] = readWorktree(ctx, filepath.Join(taskDir, d))
	}
	return s
}

// worktreeDirs returns the folders of the worktrees that task.toml records and of
// unrecorded linked ones in the task folder, the set `mh task show` lists.
func worktreeDirs(taskDir string) []string {
	var dirs []string
	if f, err := task.Load(taskDir); err == nil {
		for _, w := range f.Worktrees {
			dirs = append(dirs, w.Dir)
		}
	}
	found, _ := task.WorktreeDirs(taskDir)
	for _, d := range found {
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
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

const fileMissing = "missing"

// fileState is a hash of the file at path, fileMissing, or the error reading it.
func fileState(path string) string {
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fileMissing
	case err != nil:
		return "error: " + err.Error()
	}
	return contentState(b)
}

// contentState is the fileState of a file with this content.
func contentState(content []byte) string {
	sum := sha256.Sum256(content)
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
