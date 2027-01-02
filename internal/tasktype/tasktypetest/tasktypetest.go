// Package tasktypetest gives tests a type of task that differs from mh's own in everything
// that a description has.
package tasktypetest

import (
	"testing"
	"testing/fstest"

	"github.com/mrpdaemon/mh/internal/tasktype"
)

// EnvName is set while a type from Register is there. A test binary that acts as mh
// registers New's type if it's set.
const EnvName = "MH_TEST_TYPE"

// New returns the description, which isn't registered.
func New() *tasktype.Type {
	return &tasktype.Type{
		Name:            "survey",
		Playbooks:       []string{"solo"},
		DefaultPlaybook: "solo",

		Documents: []tasktype.Document{
			{Path: "survey.md", Selector: "survey", UserEdits: true},
			{Path: "progress.md", Selector: "progress"},
			{Path: "notes", Selector: "notes", Dir: true},
			{Path: "finds", Selector: "finds", Dir: true},
		},

		Phases:         []string{"collect", "sort", "shelved"},
		Keys:           []string{tasktype.KeyApproved, tasktype.KeyWaiting},
		ApprovedPhases: []string{"sort", "shelved"},
		WaitingKinds:   []string{"question"},

		Roles:     []string{"coordinator", "explorer"},
		Worktrees: tasktype.WorktreesNone,
		Excludes: []string{"mh task land", "mh task preview", "mh task add-worktree", "mh task add-repo",
			"mh task rm-worktree", "mh task add-branch", "mh task sync", "mh task new", "mh repo init",
			"mh review add", "mh review refresh"},
		Ready:      tasktype.ReadyNever,
		PRs:        tasktype.PRsNone,
		IdlePhases: []string{"shelved"},

		// The section state isn't protected here, as it is in development, and design has another phase.
		Prompts: tasktype.Prompts{
			Phases: map[string]map[string][]string{"coordinator": {
				"state": nil, "rules": nil, "design": {"collect"}, "order": {"sort"}, "shelve": {"sort", "shelved"},
			}},
			Protected: map[string][]string{"coordinator": {"rules"}},
			Files: promptFiles(map[string]string{
				"roles/coordinator/10-state.md":      "# Survey `{{.Task.Name}}`\n\n{{template \"shared/principles.md\" .}}",
				"roles/coordinator/20-rules.md":      "## Survey rules\n\nAsk before you leave something out.",
				"roles/coordinator/30-design.md":     "## Collect\n\nWrite each find to `finds/`.",
				"playbooks/solo/10-order.md":         "## Sort\n\nOrder the finds in `survey.md`.",
				"playbooks/solo/20-shelve.md":        "## Shelve\n\nNote in `progress.md` why the survey rests.",
				"harness/claude-code/coordinator.md": "## Survey notes for Claude Code\n\nWork in this session.",
				"facts/coordinator.md.tmpl":          "## Survey facts\n\n- **Folder:** `{{.Task.Dir}}`, playbook `{{.Task.Playbook}}`.",
			}),
		},
	}
}

// promptFiles puts the files into the type's folder.
func promptFiles(texts map[string]string) fstest.MapFS {
	files := fstest.MapFS{}
	for name, text := range texts {
		files["types/survey/"+name] = &fstest.MapFile{Data: []byte(text + "\n")}
	}
	return files
}

// Register adds the type for the test, which can't be parallel then.
func Register(t testing.TB) *tasktype.Type {
	t.Helper()
	t.Setenv(EnvName, "1")
	typ := New()
	t.Cleanup(tasktype.Register(typ))
	return typ
}
