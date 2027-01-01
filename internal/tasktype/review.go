package tasktype

// Review is a task that reviews other people's pull requests. It owns no branch, and what's
// in its worktrees isn't trusted (docs/design/task-types.md §9, §11).
var Review = &Type{
	Name:            "review",
	Playbooks:       []string{"guided"},
	DefaultPlaybook: "guided",

	Documents: []Document{
		{Path: "review.md", Selector: "review", UserEdits: true},
		{Path: "progress.md", Selector: "progress"},
		{Path: "notes", Selector: "notes", Dir: true},
		{Path: "prs", Selector: "prs", Dir: true},
	},

	Phases:       []string{"summary", "reviewing", "choosing", "posted", "done"},
	Keys:         []string{KeyWaiting, KeyNext},
	WaitingKinds: []string{"approval", "decision", "question"},
	DonePhase:    "done",

	Roles:     []string{"coordinator", "explorer", "reviewer"},
	Worktrees: WorktreesPRHead,
	Excludes: []string{"mh task land", "mh task preview", "mh task add-worktree", "mh task add-repo",
		"mh task rm-worktree", "mh task add-branch", "mh task sync", "mh task new", "mh task tracker",
		"mh task add-issue", "mh repo init"},
	Ready:      ReadyClosed,
	PRs:        PRsByNumber,
	IdlePhases: []string{"posted", "done"},

	Prompts: Prompts{
		Phases: map[string]map[string][]string{"coordinator": {
			"role":      nil,
			"state":     nil,
			"untrusted": nil,
			"gates":     nil,
			"agents":    nil,

			"summary":     {"summary"},
			"full-review": {"reviewing"},
			"choices":     {"choosing"},
			"posted":      {"posted"},
			"finish":      {"done"},
		}},
		// Those of the explorer and task-summary are added to their common prompts (§11.2).
		Protected: map[string][]string{
			"coordinator":  {"state", "untrusted", "gates"},
			"explorer":     {"untrusted"},
			"reviewer":     {"untrusted", "read-only", "format"},
			"task-summary": {"untrusted"},
		},
	},
}
