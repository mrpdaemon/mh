// Package gates lists the commands that need the user's yes each time, for the
// harnesses' own permission checks (design M2 §8.2). It also has what mh itself
// blocks in the processes of other roles than the coordinator (design M2.5 §6.3), and in
// every agent of a task whose worktrees other people wrote (docs/design/task-types.md §9.5).
// Both catch what an agent normally does. They aren't a security boundary.
package gates

import (
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// AnyWord in a Command stands for one word, whatever it is.
const AnyWord = "*"

// Command is the first words of a gated command line. Any arguments may follow.
type Command []string

// Always are mh's own commands that are gated in every task.
var Always = []Command{
	{"mh", "task", "land"},
	{"mh", "task", "archive"},
	{"mh", "task", "delete"},
	{"mh", "cleanup", "delete"},
}

// Issues change GitHub issues in a way that notifies people or can't be undone.
// They're gated in every task too, but aren't in Always, whose commands mh itself
// refuses to other roles than the coordinator.
var Issues = []Command{
	{"gh", "issue", "close"},
	{"gh", "issue", "comment"},
	{"gh", "issue", "create"},
	{"gh", "issue", "new"}, // gh's alias of create
	{"gh", "issue", "edit"},
	{"gh", "issue", "reopen"},
	{"gh", "issue", "delete"},
	{"gh", "issue", "transfer"},
	{"gh", "issue", "artifact", "delete"},
}

// PRs change pull requests in a way that notifies people or can't be undone.
// They're gated like Issues. Opening drafts and pushing follow-ups isn't, since
// the approval of the PR plan in the conversation covers those.
var PRs = []Command{
	{"gh", "pr", "merge"},
	{"gh", "pr", "ready"},
	{"gh", "pr", "review"},
	{"gh", "pr", "comment"},
	{"gh", "pr", "close"},
	{"gh", "pr", "reopen"},
	{"gh", "stack", "merge"},
}

// Pushes are gated only in tasks for which GatesPushes holds.
var Pushes = []Command{
	{"git", "push"},
	{"git", "-C", AnyWord, "push"},
}

// Untrusted reports whether the task's worktrees have commits that other people wrote. All
// pushes are gated then, and blocked in the session too, and git runs no hooks.
func Untrusted(f *task.File) bool {
	return f.TaskType().Worktrees == tasktype.WorktreesPRHead
}

// GatesPushes reports whether git push is gated in the task f. It isn't if one of the
// task's repos delivers by pull request, since each follow-up push would ask, unless the
// task is Untrusted. A repo that's no longer registered doesn't count as one.
func GatesPushes(cfg *config.Config, f *task.File) bool {
	return Untrusted(f) || !slices.ContainsFunc(f.Worktrees, func(w task.Worktree) bool {
		r := cfg.Repos[w.Repo]
		return r != nil && r.Delivery == repo.DeliveryPR
	})
}
