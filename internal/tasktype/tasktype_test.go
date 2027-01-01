package tasktype

import (
	"slices"
	"strings"
	"testing"
)

func valid() *Type {
	t := *Development
	t.Name = "other"
	return &t
}

func TestTable(t *testing.T) {
	for _, typ := range All() {
		if err := typ.check(); err != nil {
			t.Errorf("%s: %v", typ.Name, err)
		}
		if got, ok := Get(typ.Name); !ok || got != typ {
			t.Errorf("Get(%q) = %v, %v", typ.Name, got, ok)
		}
	}
	if got := Names(); !slices.Equal(got, []string{"development", "review"}) {
		t.Errorf("names %q", got)
	}
	for _, name := range []string{"audit", ""} {
		if got, ok := Get(name); ok || got != nil {
			t.Errorf("Get(%q) = %v, %v", name, got, ok)
		}
	}
}

func TestRegister(t *testing.T) {
	other := valid()
	remove := Register(other)
	if got, ok := Get("other"); !ok || got != other || !slices.Equal(Names(), []string{"development", "review", "other"}) {
		t.Errorf("registered: %v, %v, names %q", got, ok, Names())
	}
	panics(t, "already registered", valid())
	remove()
	if _, ok := Get("other"); ok || len(All()) != 2 {
		t.Errorf("still there after its removal: %q", Names())
	}
	remove()
}

func panics(t *testing.T, want string, typ *Type) {
	t.Helper()
	defer func() {
		t.Helper()
		if got, _ := recover().(string); !strings.Contains(got, want) {
			t.Errorf("panic %q, want %q", got, want)
		}
	}()
	defer Register(typ)()
	t.Errorf("registered, want %q", want)
}

func TestRegisterChecks(t *testing.T) {
	for want, change := range map[string]func(*Type){
		"an empty name in the name":              func(t *Type) { t.Name = "" },
		"no playbooks":                           func(t *Type) { t.Playbooks = nil },
		`default playbook ""`:                    func(t *Type) { t.DefaultPlaybook = "" },
		`default playbook "solo"`:                func(t *Type) { t.DefaultPlaybook = "solo" },
		"progress.md isn't one":                  func(t *Type) { t.Documents = t.Documents[:1] },
		`"task" is twice in the document sel`:    func(t *Type) { t.Documents = append(slices.Clone(t.Documents), Document{Path: "x", Selector: "task"}) },
		`"notes" is twice in the document paths`: func(t *Type) { t.Documents = append(slices.Clone(t.Documents), Document{Path: "notes", Selector: "x"}) },
		`edits of "prs" can't be shown`:          func(t *Type) { t.Documents = []Document{{Path: "prs", Dir: true, UserEdits: true}} },
		"no phases":                              func(t *Type) { t.Phases = nil },
		`"design" is twice in the phases`:        func(t *Type) { t.Phases = append(slices.Clone(t.Phases), "design") },
		`unknown front matter key "owner"`:       func(t *Type) { t.Keys = append(slices.Clone(t.Keys), "owner") },
		"no coordinator":                         func(t *Type) { t.Roles = []string{"builder"} },
		`excluded command "land"`:                func(t *Type) { t.Excludes = []string{"land"} },
		"unknown worktree policy 0":              func(t *Type) { t.Worktrees = 0 },
		"unknown ready rule 0":                   func(t *Type) { t.Ready = 0 },
		"unknown pull request rule 9":            func(t *Type) { t.PRs = 9 },
		"by number need each other":              func(t *Type) { t.PRs = PRsByNumber },
		"need each other":                        func(t *Type) { t.Worktrees = WorktreesPRHead },
		"ready to archive needs pull requests":   func(t *Type) { t.Ready, t.PRs, t.PRPhases = ReadyClosed, PRsNone, nil },
		"unknown ready rule 4":                   func(t *Type) { t.Ready = 4 },
		"needs a done phase":                     func(t *Type) { t.DonePhase = "" },
		"but no pull requests":                   func(t *Type) { t.PRs = PRsNone },
		"rules for the key approved":             func(t *Type) { t.Keys = []string{KeySteps, KeyWaiting} },
		"rules for the key steps":                func(t *Type) { t.Keys = []string{KeyApproved, KeyWaiting} },
		"kinds of waiting need each other":       func(t *Type) { t.WaitingKinds = nil },
		`need approval: unknown phase "x"`:       func(t *Type) { t.ApprovedPhases = []string{"x"} },
		`active steps: unknown phase "x"`:        func(t *Type) { t.StepPhases = []string{"x"} },
		`the done phase: unknown phase "x"`:      func(t *Type) { t.DonePhase = "x" },
		`pull requests: unknown phase "x"`:       func(t *Type) { t.PRPhases = []string{"x"} },
		`idle window: unknown phase "x"`:         func(t *Type) { t.IdlePhases = []string{"x"} },
		`section design: unknown phase "x"`: func(t *Type) {
			t.Prompts.Phases = map[string]map[string][]string{"coordinator": {"principles": nil, "design": {"x"}}}
		},
	} {
		typ := valid()
		change(typ)
		panics(t, want, typ)
	}
}

func TestMethods(t *testing.T) {
	d := valid()
	d.Excludes = []string{"mh task land"}
	if !d.HasKey(KeySteps) || d.HasKey("phase") || !d.HasRole("builder") || d.HasRole("designer") || !d.HasPhase("rollout") || d.HasPhase("") {
		t.Error("HasKey, HasRole or HasPhase")
	}
	if d.FirstPhase() != "outline" || d.Allows("mh task land") || !d.Allows("mh task preview") {
		t.Error("FirstPhase or Allows")
	}
	if got := d.Selectors(); !slices.Equal(got, []string{"task", "design", "progress", "notes"}) {
		t.Errorf("selectors %q", got)
	}
	if doc, ok := d.Document("design"); !ok || doc.Path != "design.md" {
		t.Errorf("design is %+v, %v", doc, ok)
	}
	if doc, ok := d.Document("design.md"); ok {
		t.Errorf("a path as a selector: %+v", doc)
	}
}
