package prompt

import (
	"fmt"
	"slices"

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
	"roles/coordinator/30-sources.md":  outlinePhase,
	"roles/coordinator/40-task-doc.md": outlinePhase,
	"roles/coordinator/50-design.md":   designPhases,
	"roles/coordinator/60-approval.md": designPhases,

	"playbooks/coordinated/10-coordinate.md":  workPhases,
	"playbooks/coordinated/20-steps.md":       stepPhase,
	"playbooks/coordinated/25-reviews.md":     workPhases,
	"playbooks/coordinated/30-parallelism.md": stepPhase,
	"playbooks/coordinated/40-deliver.md":     deliverPhases,
	"playbooks/coordinated/50-delivered.md":   append(slices.Clone(deliverPhases), frontmatter.PhaseDone),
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
// core plus the phase in the task's front matter.
func setPhase(d *Data, requested string) {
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
