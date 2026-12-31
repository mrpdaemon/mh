package prompt

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/frontmatter"
)

// PhaseAll stands for every phase.
const PhaseAll = "all"

var (
	outlinePhase  = []string{frontmatter.PhaseOutline}
	designPhases  = []string{frontmatter.PhaseDesign, frontmatter.PhaseAwaitingApproval}
	stepPhase     = []string{frontmatter.PhaseImplementing}
	deliverPhases = []string{frontmatter.PhaseDelivering, frontmatter.PhaseRollout}
	workPhases    = slices.Concat(stepPhase, deliverPhases)
)

// sectionPhases maps each coordinator and playbook section to its phases; nil
// means the core, which the harness notes and the facts also belong to.
var sectionPhases = map[string][]string{
	"roles/coordinator/10-locate.md":   nil,
	"roles/coordinator/15-state.md":    nil,
	"roles/coordinator/20-resume.md":   nil,
	"roles/coordinator/25-gates.md":    nil,
	"roles/coordinator/27-agents.md":   nil,
	"roles/coordinator/30-sources.md":  outlinePhase,
	"roles/coordinator/40-task-doc.md": outlinePhase,
	"roles/coordinator/50-design.md":   designPhases,
	"roles/coordinator/60-approval.md": designPhases,

	"playbooks/coordinated/10-coordinate.md":  workPhases,
	"playbooks/coordinated/20-steps.md":       stepPhase,
	"playbooks/coordinated/25-reviews.md":     workPhases,
	"playbooks/coordinated/30-parallelism.md": stepPhase,
	"playbooks/coordinated/40-deliver.md":     deliverPhases,
	pullRequests:                              deliverPhases,
	"playbooks/coordinated/50-delivered.md":   append(slices.Clone(deliverPhases), frontmatter.PhaseDone),
}

// pullRequests is only printed for a task with a repo that's delivered by pull request.
const pullRequests = "playbooks/coordinated/45-pull-requests.md"

// protectedSections can't be replaced: they hold the approval points, or say what
// mh parses and how a review is recorded (design M2 §7.2, M2.5 §7).
var protectedSections = map[string][]string{
	RoleCoordinator: {"state", "gates"},
	RoleReviewer:    {"read-only", "format"},
}

// sharedTexts are the replaceable files of prompts/shared/.
var sharedTexts = []string{"principles", "commit-message"}

func sharedTemplate(name string) string { return "shared/" + name + ".md" }

func isProtected(role, section string) bool {
	return slices.Contains(protectedSections[role], section)
}

// sectionName is the file name without its number and extension.
func sectionName(file string) string {
	_, name, _ := strings.Cut(strings.TrimSuffix(path.Base(file), ".md"), "-")
	return name
}

// sectionNames returns the names of the role's sections, in prompt order. The
// coordinator has those of every playbook.
func sectionNames(role string) []string {
	_, files, _ := templates() // Sections and Render report the error
	var own, playbook []string
	for _, f := range files {
		switch dir := path.Dir(f); {
		case dir == "roles/"+role:
			own = append(own, sectionName(f))
		case role == RoleCoordinator && path.Dir(dir) == "playbooks":
			playbook = append(playbook, sectionName(f))
		}
	}
	return append(own, playbook...)
}

func replaceable(role string) []string {
	return slices.DeleteFunc(sectionNames(role), func(name string) bool { return isProtected(role, name) })
}

// Phases returns the phases with instructions of their own, in order.
func Phases() []string { return frontmatter.Phases() }

func validPhase(phase string) bool {
	return phase == PhaseAll || slices.Contains(Phases(), phase)
}

// Covers reports whether the sections of loaded include all those of phase.
// Either may be PhaseAll; an unknown phase covers nothing and isn't covered.
func Covers(loaded, phase string) bool {
	if !validPhase(loaded) || !validPhase(phase) {
		return false
	}
	for _, phases := range sectionPhases {
		if phases != nil && inPhase(phases, phase) && !inPhase(phases, loaded) {
			return false
		}
	}
	return true
}

func inPhase(phases []string, phase string) bool {
	return phase == PhaseAll || slices.Contains(phases, phase)
}

// included reports whether a coordinator or playbook section is part of d.
func included(d *Data, section string) bool {
	phases := sectionPhases[section]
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
		d.Phase = frontmatter.PhaseOutline
		return
	}
	d.Phase = PhaseAll
	r, err := frontmatter.Load(d.Task.Dir)
	switch {
	case err != nil:
		d.PhaseWarning = fmt.Sprintf("`%s` can't be read (%v)", frontmatter.FileName, err)
	case r.State == frontmatter.None:
		d.Phase = frontmatter.PhaseOutline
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
