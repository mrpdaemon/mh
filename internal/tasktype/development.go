package tasktype

// Development is a task that owns branches, and is done once its commits have landed.
var Development = &Type{
	Name:            "development",
	Playbooks:       []string{"coordinated"},
	DefaultPlaybook: "coordinated",

	Documents: []Document{
		{Path: "task.md", Selector: "task", UserEdits: true},
		{Path: "design.md", Selector: "design", UserEdits: true},
		{Path: "progress.md", Selector: "progress"},
		{Path: "notes", Selector: "notes", Dir: true},
	},

	Phases:           []string{"outline", "design", "awaiting-approval", "implementing", "delivering", "rollout", "done"},
	Keys:             []string{KeyApproved, KeySteps, KeyWaiting, KeyNext},
	ApprovedPhases:   []string{"implementing", "delivering", "rollout", "done"},
	WaitingKinds:     []string{"approval", "decision", "question"},
	StepPhases:       []string{"implementing", "delivering"},
	DonePhase:        "done",
	ApprovalSnapshot: true,

	Roles:      []string{"coordinator", "builder", "explorer", "reviewer"},
	Worktrees:  WorktreesBranch,
	Excludes:   []string{"mh review add", "mh review refresh"},
	Ready:      ReadyLanded,
	PRs:        PRsByBranch,
	PRPhases:   []string{"delivering", "rollout"},
	IdlePhases: []string{"done"},

	Prompts: Prompts{
		Phases: map[string]map[string][]string{"coordinator": {
			"locate":   nil,
			"state":    nil,
			"resume":   nil,
			"gates":    nil,
			"agents":   nil,
			"sources":  {"outline"},
			"task-doc": {"outline"},
			"design":   {"design", "awaiting-approval"},
			"approval": {"design", "awaiting-approval"},

			"coordinate":    {"implementing", "delivering", "rollout"},
			"steps":         {"implementing"},
			"reviews":       {"implementing", "delivering", "rollout"},
			"parallelism":   {"implementing"},
			"deliver":       {"delivering", "rollout"},
			"pull-requests": {"delivering", "rollout"},
			"delivered":     {"delivering", "rollout", "done"},
		}},
		// These hold the approval points, or say what mh parses and how a review is
		// recorded (design M2 §7.2, M2.5 §7).
		Protected: map[string][]string{
			"coordinator": {"state", "gates"},
			"reviewer":    {"read-only", "format"},
		},
	},
}
