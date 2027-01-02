package prompt

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// PhaseAll stands for every phase.
const PhaseAll = "all"

// pullRequests is only printed for a task with a repo that's delivered by pull request.
const pullRequests = "types/development/playbooks/coordinated/45-pull-requests.md"

// sharedTexts are the replaceable files of prompts/shared/.
var sharedTexts = []string{"principles", "commit-message"}

func sharedTemplate(name string) string { return "shared/" + name + ".md" }

func isProtected(t *tasktype.Type, role, section string) bool {
	return slices.Contains(t.Prompts.Protected[role], section)
}

// untrusted is the section about worktrees whose content isn't trusted.
const untrusted = "shared/untrusted.md"

// sectionName is the file name without its number and extension.
func sectionName(file string) string {
	if file == untrusted {
		return strings.TrimSuffix(path.Base(file), ".md")
	}
	_, name, _ := strings.Cut(strings.TrimSuffix(path.Base(file), ".md"), "-")
	return name
}

// roleFiles returns the files of a role's own sections, in prompt order. A prompt that's the
// same in every type knows nothing of worktrees that aren't trusted, so in a type that has
// such ones, it gets the section about them at the end if the role is about a task.
func roleFiles(all []string, t *tasktype.Type, role string) []string {
	files := filesIn(all, t, "roles/"+role)
	if len(files) > 0 && t.Worktrees == tasktype.WorktreesPRHead && !TaskIndependent(role) && !strings.HasPrefix(files[0], typeDir(t)) {
		files = append(files, untrusted)
	}
	return files
}

// sectionNames returns the names of the role's sections, in prompt order. The
// coordinator has those of every playbook of the type.
func sectionNames(t *tasktype.Type, role string) []string {
	_, all, _ := templates(t) // Sections and Render report the error
	files := roleFiles(all, t, role)
	if role == RoleCoordinator {
		for _, pb := range t.Playbooks {
			files = append(files, filesIn(all, t, "playbooks/"+pb)...)
		}
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, sectionName(f))
	}
	return names
}

func replaceable(t *tasktype.Type, role string) []string {
	return slices.DeleteFunc(sectionNames(t, role), func(name string) bool { return isProtected(t, role, name) })
}

func validPhase(t *tasktype.Type, phase string) bool { return phase == PhaseAll || t.HasPhase(phase) }

// Covers reports whether the coordinator's sections of loaded include all those of
// phase, in a task of type t. Either may be PhaseAll; an unknown phase covers nothing
// and isn't covered.
func Covers(t *tasktype.Type, loaded, phase string) bool {
	if !validPhase(t, loaded) || !validPhase(t, phase) {
		return false
	}
	for _, phases := range t.Prompts.Phases[RoleCoordinator] {
		if phases != nil && inPhase(phases, phase) && !inPhase(phases, loaded) {
			return false
		}
	}
	return true
}

func inPhase(phases []string, phase string) bool {
	return phase == PhaseAll || slices.Contains(phases, phase)
}

// included reports whether a section with these phases is part of d.
func included(d *Data, phases []string) bool {
	if phases == nil {
		return !d.PhaseOnly
	}
	return inPhase(phases, d.Phase)
}

// setPhase picks the coordinator's phase: the requested one alone, or else the
// core plus the phase in the task's front matter. A full replacement has no phases.
func setPhase(d *Data, requested string) {
	if d.Layers != nil && d.Layers.Replacement != nil {
		d.Phase, d.PhaseOnly = PhaseAll, requested != "" && requested != PhaseAll
		return
	}
	if requested != "" {
		d.Phase, d.PhaseOnly = requested, requested != PhaseAll
		return
	}
	if d.Task == nil {
		d.Phase = d.TaskType().FirstPhase()
		return
	}
	d.Phase = PhaseAll
	switch r, err := frontmatter.Load(d.Task.Dir, d.TaskType()); {
	case err != nil:
		d.PhaseWarning = fmt.Sprintf("`%s` can't be read (%v)", frontmatter.FileName, err)
	case r.State == frontmatter.None:
		d.Phase = d.TaskType().FirstPhase()
	case r.State == frontmatter.Missing:
		d.PhaseWarning = fmt.Sprintf("`%s` has no front matter", frontmatter.FileName)
	case r.State == frontmatter.Invalid:
		d.PhaseWarning = "the front matter is invalid (" + r.Errors[0].String()
		if more := len(r.Errors) - 1; more > 0 {
			d.PhaseWarning += fmt.Sprintf("; %d more", more)
		}
		d.PhaseWarning += ")"
	default:
		d.Phase = r.FrontMatter.Phase
	}
}
