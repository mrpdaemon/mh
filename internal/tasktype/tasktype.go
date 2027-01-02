// Package tasktype describes the types of tasks (docs/design/task-types.md §4). Code asks a
// type's description, or branches on one of its values, and never compares its name.
package tasktype

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// Type describes one type of task. It's read-only once it's in the table.
type Type struct {
	Name            string
	Playbooks       []string
	DefaultPlaybook string

	Documents []Document // what the history keeps, in display order, progress.md included

	Phases           []string // in order; the first is that of a task without a progress.md
	Keys             []string // the front matter keys besides phase: the Key constants
	ApprovedPhases   []string // the phases that need KeyApproved
	WaitingKinds     []string
	StepPhases       []string // the phases in which a step may be active
	DonePhase        string   // the phase in which nothing is left to do, or "" without one
	ApprovalSnapshot bool     // the history takes a snapshot when KeyApproved is set or changes

	Roles      []string
	Worktrees  WorktreePolicy
	Excludes   []string // paths of the commands that refuse, such as "mh task land"
	Ready      ReadyRule
	PRs        PRRule
	PRPhases   []string // the phases in which a pull request can need the user, by the author's rules
	IdlePhases []string // the phases in which mh up opens an idle window

	Prompts Prompts
}

// Document is a file or folder that the history keeps.
type Document struct {
	Path      string // relative to the task folder
	Selector  string // its name in mh task diff
	Dir       bool
	UserEdits bool // the user's edits are shown to the session; not for a folder
}

// Prompts describes the prompts of a type's own roles.
type Prompts struct {
	Phases    map[string]map[string][]string // by role and section name, for the session's role; nil phases are the core
	Protected map[string][]string            // by role: the sections that can't be replaced
	Files     fs.FS                          // laid over prompts.FS, for a type that tests register; nil for mh's own
}

// Front matter keys that a type can have.
const (
	KeyApproved = "approved"
	KeySteps    = "steps"
	KeyWaiting  = "waiting"
	KeyNext     = "next"
)

// WorktreePolicy says what a task's worktrees are.
type WorktreePolicy int

const (
	WorktreesBranch WorktreePolicy = iota + 1 // on branches that the task owns
	WorktreesNone                             // the task has none
	WorktreesPRHead                           // detached at the heads of pull requests, whose content isn't trusted
)

// ReadyRule says when a task is ready to archive.
type ReadyRule int

const (
	ReadyLanded ReadyRule = iota + 1 // in DonePhase, once everything has landed
	ReadyNever
	ReadyClosed // in DonePhase, or once every pull request is merged or closed; and nothing would be lost
)

// PRRule says how a task's pull requests are found.
type PRRule int

const (
	PRsByBranch PRRule = iota + 1
	PRsNone
	PRsByNumber // those that the worktrees are for
)

// types is every type, in display order.
var types = []*Type{Development, Review}

// Get returns the type with that name.
func Get(name string) (*Type, bool) {
	for _, t := range types {
		if t.Name == name {
			return t, true
		}
	}
	return nil, false
}

// All returns the types in display order.
func All() []*Type { return slices.Clone(types) }

// Names returns the types' names in display order.
func Names() []string {
	names := make([]string, 0, len(types))
	for _, t := range types {
		names = append(names, t.Name)
	}
	return names
}

// Register adds t and returns a function that removes it again. It panics if the
// description is wrong. Only tests call it, and none that runs in parallel with others.
func Register(t *Type) (remove func()) {
	if err := t.check(); err != nil {
		panic(fmt.Sprintf("tasktype: %s: %v", t.Name, err))
	}
	if _, ok := Get(t.Name); ok {
		panic(fmt.Sprintf("tasktype: %s is already registered", t.Name))
	}
	types = append(types, t)
	return func() { types = slices.DeleteFunc(types, func(o *Type) bool { return o == t }) }
}

func (t *Type) HasKey(key string) bool     { return slices.Contains(t.Keys, key) }
func (t *Type) HasRole(role string) bool   { return slices.Contains(t.Roles, role) }
func (t *Type) HasPhase(phase string) bool { return slices.Contains(t.Phases, phase) }

// FirstPhase is the phase of a task without a progress.md.
func (t *Type) FirstPhase() string { return t.Phases[0] }

// Document returns the document that a selector of mh task diff names.
func (t *Type) Document(selector string) (Document, bool) {
	i := slices.IndexFunc(t.Documents, func(d Document) bool { return d.Selector == selector })
	if i < 0 {
		return Document{}, false
	}
	return t.Documents[i], true
}

// Selectors returns the selectors of mh task diff, in display order.
func (t *Type) Selectors() []string {
	out := make([]string, 0, len(t.Documents))
	for _, d := range t.Documents {
		out = append(out, d.Selector)
	}
	return out
}

// Allows reports whether a task of this type takes the command, given by its path, such
// as "mh task land".
func (t *Type) Allows(command string) bool { return !slices.Contains(t.Excludes, command) }

// check finds mistakes in the description.
func (t *Type) check() error {
	paths := make([]string, 0, len(t.Documents))
	for _, d := range t.Documents {
		if d.Dir && d.UserEdits {
			return fmt.Errorf("the user's edits of %q can't be shown, since it's a folder", d.Path)
		}
		paths = append(paths, d.Path)
	}
	for _, l := range []struct {
		what     string
		names    []string
		required bool
	}{
		{"name", []string{t.Name}, true},
		{"playbooks", t.Playbooks, true},
		{"document paths", paths, true},
		{"document selectors", t.Selectors(), true},
		{"phases", t.Phases, true},
		{"keys", t.Keys, false},
		{"kinds of waiting", t.WaitingKinds, false},
		{"roles", t.Roles, true},
		{"excluded commands", t.Excludes, false},
	} {
		if l.required && len(l.names) == 0 {
			return fmt.Errorf("no %s", l.what)
		}
		for i, n := range l.names {
			if n == "" {
				return fmt.Errorf("an empty name in the %s", l.what)
			}
			if slices.Contains(l.names[:i], n) {
				return fmt.Errorf("%q is twice in the %s", n, l.what)
			}
		}
	}

	if !slices.Contains(t.Playbooks, t.DefaultPlaybook) {
		return fmt.Errorf("the default playbook %q isn't one of the playbooks", t.DefaultPlaybook)
	}
	if !slices.Contains(paths, "progress.md") {
		return fmt.Errorf("progress.md isn't one of the documents")
	}
	if !t.HasRole("coordinator") {
		return fmt.Errorf("no coordinator, which is the role of every task's session")
	}
	for _, k := range t.Keys {
		if !slices.Contains([]string{KeyApproved, KeySteps, KeyWaiting, KeyNext}, k) {
			return fmt.Errorf("unknown front matter key %q", k)
		}
	}
	for _, c := range t.Excludes {
		if !strings.HasPrefix(c, "mh ") {
			return fmt.Errorf("the excluded command %q isn't a path that begins with mh", c)
		}
	}

	switch {
	case t.Worktrees < WorktreesBranch || t.Worktrees > WorktreesPRHead:
		return fmt.Errorf("unknown worktree policy %d", t.Worktrees)
	case t.Ready < ReadyLanded || t.Ready > ReadyClosed:
		return fmt.Errorf("unknown ready rule %d", t.Ready)
	case t.PRs < PRsByBranch || t.PRs > PRsByNumber:
		return fmt.Errorf("unknown pull request rule %d", t.PRs)
	case (t.Worktrees == WorktreesPRHead) != (t.PRs == PRsByNumber):
		return fmt.Errorf("worktrees at the heads of pull requests and pull requests by number need each other")
	case t.Ready == ReadyClosed && t.PRs == PRsNone:
		return fmt.Errorf("ready to archive needs pull requests")
	case t.Ready != ReadyNever && t.DonePhase == "":
		return fmt.Errorf("ready to archive needs a done phase")
	case t.PRs == PRsNone && len(t.PRPhases) > 0:
		return fmt.Errorf("phases for pull requests, but no pull requests")
	case !t.HasKey(KeyApproved) && (len(t.ApprovedPhases) > 0 || t.ApprovalSnapshot):
		return fmt.Errorf("rules for the key %s, which it doesn't have", KeyApproved)
	case !t.HasKey(KeySteps) && len(t.StepPhases) > 0:
		return fmt.Errorf("rules for the key %s, which it doesn't have", KeySteps)
	case t.HasKey(KeyWaiting) != (len(t.WaitingKinds) > 0):
		return fmt.Errorf("the key %s and the kinds of waiting need each other", KeyWaiting)
	}
	return t.checkPhases()
}

// checkPhases finds phases that the description names without having them.
func (t *Type) checkPhases() error {
	named := map[string][]string{
		"the phases that need approval":  t.ApprovedPhases,
		"the phases with active steps":   t.StepPhases,
		"the phases for pull requests":   t.PRPhases,
		"the phases with an idle window": t.IdlePhases,
	}
	if t.DonePhase != "" {
		named["the done phase"] = []string{t.DonePhase}
	}
	for role, sections := range t.Prompts.Phases {
		for section, phases := range sections {
			named["the "+role+"'s section "+section] = phases
		}
	}
	for what, phases := range named {
		for _, p := range phases {
			if !t.HasPhase(p) {
				return fmt.Errorf("%s: unknown phase %q", what, p)
			}
		}
	}
	return nil
}
