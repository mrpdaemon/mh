package setup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/modellist"
	"github.com/mrpdaemon/mh/internal/table"
)

const (
	coordinator = "coordinator"
	reviewer    = "reviewer"
)

// What the coordinator and the reviewer default to, best first.
var (
	coordinatorOrder = []string{config.HarnessClaudeCode, config.HarnessAgy, config.HarnessPi, config.HarnessFx}
	reviewerOrder    = []string{config.HarnessAgy, config.HarnessClaudeCode, config.HarnessFx, config.HarnessPi}
)

// caveats are for harnesses that nobody chose as the coordinator's.
var caveats = map[string]string{
	config.HarnessPi: "pi never asks before it acts",
	config.HarnessFx: "fx is experimental as a coordinator",
}

// Roles asks what each role of a profile runs on: it proposes a whole profile, and
// then changes one role at a time. Find comes first. It doesn't know which profile
// it's for, nor what else its caller asks.
type Roles struct {
	Prompter
	LookPath func(string) (string, error)
	Loaded   *config.Loaded // the config that the profile is for
	Width    int            // of the terminal; 0 if unknown
	Accept   string         // what Enter does when Ask shows the roles; empty for "Enter to accept"
	// Check returns what would be wrong with the config files if the profile had
	// roles. The roles after role may still change.
	Check func(ctx context.Context, role string, roles config.RoleOverrides) error
	// Existing returns what the config files set for a role outside of profiles, and
	// which file does, for Propose to move into the profile. It may be nil.
	Existing func(role, key string) (value, file string, ok bool)

	harnesses   map[string]*harness
	reviewerSet bool // the config files or the user chose the reviewer, so it isn't proposed again
}

// harness is what Find found out about a harness.
type harness struct {
	interactive, headless bool // the command that runs a coordinator, or a process, is on PATH
	models                []modellist.Model
	err                   error // why the models can't be read
}

// Find reads the models of the harnesses on PATH. It fails if none of them can run
// the coordinator.
func (r *Roles) Find(ctx context.Context) error {
	r.harnesses = map[string]*harness{}
	names := append(slices.Collect(maps.Keys(r.Loaded.Config.Harnesses)), config.InteractiveHarnesses()...)
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		c, h := r.config(name), &harness{}
		r.harnesses[name] = h
		if command := config.InteractiveCommand(name); command != "" {
			h.interactive = r.onPath(command)
		}
		// A command that starts with a placeholder, as the fake harness's, isn't an agent CLI.
		if c.IsHeadless() && !strings.HasPrefix(c.Headless.Argv[0], "{") {
			h.headless = r.onPath(c.Headless.Argv[0])
		}
		if !h.interactive && !h.headless || c == nil || c.Models == nil {
			continue
		}
		if len(c.Models.Argv) > 0 {
			r.printf("reading %s's models…\n", name)
		}
		h.models, h.err = modellist.Read(ctx, c, modellist.Options{LookPath: r.LookPath})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if h.err != nil {
			hint := ""
			if len(c.Models.Argv) > 0 && !errors.Is(h.err, exec.ErrNotFound) {
				hint = fmt.Sprintf("\n%s may need a login; to see all that it says, run: %s", name, strings.Join(c.Models.Argv, " "))
			}
			r.notef("left out %s: %v%s", name, h.err, hint)
			continue
		}
		h.models = modellist.Split(c.Models, h.models)
	}

	var faults []string
	for _, name := range config.InteractiveHarnesses() {
		err := r.usable(name, false)
		if err == nil {
			return nil
		}
		faults = append(faults, err.Error())
	}
	return fmt.Errorf("no harness that can run the coordinator is usable: %s. Install one of them or correct what's wrong", strings.Join(faults, "; "))
}

func (r *Roles) onPath(command string) bool {
	_, err := r.LookPath(command)
	return err == nil
}

// config returns a harness's table, or nil.
func (r *Roles) config(name string) *config.Harness { return r.Loaded.Config.Harnesses[name] }

// usable returns why a harness can't run a process, or else a coordinator.
func (r *Roles) usable(name string, process bool) error {
	h := r.harnesses[name]
	if h == nil {
		return fmt.Errorf("there's no harness named %q", name)
	}
	found, command := h.interactive, config.InteractiveCommand(name)
	if process {
		if !r.config(name).IsHeadless() {
			return fmt.Errorf("%s isn't headless", name)
		}
		found, command = h.headless, r.config(name).Headless.Argv[0]
	}
	switch {
	case command == "":
		return fmt.Errorf("%s can't run the coordinator", name)
	case !found:
		return fmt.Errorf("%s isn't on PATH", command)
	}
	return h.err
}

// coordinatorOf returns the coordinator's harness in roles.
func coordinatorOf(roles config.RoleOverrides) string { return roles[coordinator]["harness"] }

// follows reports whether a role without a harness of its own is one that nobody
// has to choose. The reviewer's is always written.
func follows(role string) bool { return role != coordinator && role != reviewer }

// runsIn returns the harness that a role runs in, and whether it's a subagent there.
func runsIn(roles config.RoleOverrides, role string) (name string, subagent bool) {
	name = cmp.Or(roles[role]["harness"], coordinatorOf(roles))
	return name, role != coordinator && config.RunModeOf(roles[role]["run_as"], name, coordinatorOf(roles)).As != config.RunProcess
}

// with returns roles with one key changed, or removed if value is empty.
func with(roles config.RoleOverrides, role, key, value string) config.RoleOverrides {
	changed := config.RoleOverrides{}
	for r, keys := range roles {
		changed[r] = maps.Clone(keys)
	}
	if value != "" {
		changed.Set(role, key, value)
	} else if delete(changed[role], key); len(changed[role]) == 0 {
		delete(changed, role)
	}
	return changed
}

// inHarness returns roles with one in the harness. A builder or explorer in the
// coordinator's gets none of its own, so that it keeps following it.
func inHarness(roles config.RoleOverrides, role, name string) config.RoleOverrides {
	if follows(role) && name == coordinatorOf(roles) {
		name = ""
	}
	return with(roles, role, "harness", name)
}

// fits returns why a role can't run in the harness that it has in roles.
func (r *Roles) fits(ctx context.Context, roles config.RoleOverrides, role string) error {
	if err := r.runnable(roles, role); err != nil {
		return err
	}
	return r.Check(ctx, role, roles)
}

// runnable returns why mh can't start a role in its harness. A subagent isn't started.
func (r *Roles) runnable(roles config.RoleOverrides, role string) error {
	name, subagent := runsIn(roles, role)
	if subagent {
		return nil
	}
	return r.usable(name, role != coordinator)
}

// harnessesFor returns the harnesses that a role can run in, where try returns why it
// can't in one, and what try said about the others.
func (r *Roles) harnessesFor(roles config.RoleOverrides, role string, try func(name string) error) (names, faults []string) {
	for _, name := range slices.Sorted(maps.Keys(r.harnesses)) {
		if name != coordinatorOf(roles) && r.usable(name, role != coordinator) != nil {
			continue
		}
		if err := try(name); err != nil {
			faults = append(faults, name+": "+strings.ReplaceAll(err.Error(), "\n", "; "))
			if role == coordinator || name == coordinatorOf(roles) {
				r.notef("left out %s for the %s: %v", name, role, err)
			}
			continue
		}
		names = append(names, name)
	}
	return names, faults
}

// Propose returns a profile to start from: what Existing says, and defaults for the
// rest, which leave out the models and efforts. What doesn't work of the former is
// left out with a note, or is an error with Yes.
func (r *Roles) Propose(ctx context.Context) (config.RoleOverrides, error) {
	roles := config.RoleOverrides{}
	r.reviewerSet = false
	for _, role := range config.RoleNames { // they limit which harness the coordinator can have
		roles = r.move(roles, role, "run_as")
	}
	for _, role := range config.RoleNames {
		roles = r.move(roles, role, "permissions")
		for _, propose := range []func(context.Context, config.RoleOverrides, string) (config.RoleOverrides, error){
			r.proposeHarness, r.proposeModel, r.proposeEffort,
		} {
			next, err := propose(ctx, roles, role)
			if err != nil {
				return nil, err
			}
			roles = next
		}
	}
	return roles, nil
}

func (r *Roles) existing(role, key string) (value, file string, ok bool) {
	if r.Existing == nil {
		return "", "", false
	}
	return r.Existing(role, key)
}

// move takes over what the config files set for a key that has no question.
func (r *Roles) move(roles config.RoleOverrides, role, key string) config.RoleOverrides {
	value, file, ok := r.existing(role, key)
	if !ok || value == "" {
		return roles
	}
	r.noteMove(role, key, value, file)
	return with(roles, role, key, value)
}

func (r *Roles) noteMove(role, key, value, file string) {
	to := "moves into the profile"
	if value == "" {
		to = fmt.Sprintf("decides the %s's %s", role, key)
	}
	r.notef("%s = %q in %s %s", config.KeyPath("roles", role, key), value, file, to)
}

// keep returns the roles that use makes of what the config files set for a key. They're
// nil if the files don't set it, or if use refuses the value, which is an error with Yes.
func (r *Roles) keep(role, key string, use func(value string) (config.RoleOverrides, error)) (config.RoleOverrides, error) {
	value, file, ok := r.existing(role, key)
	if !ok {
		return nil, nil
	}
	roles, err := use(value)
	if config.CutShort(err) { // which says nothing about the value
		return nil, err
	}
	if err != nil {
		err = fmt.Errorf("%s = %q in %s can't move into the default profile: %w", config.KeyPath("roles", role, key), value, file, err)
		if r.Yes {
			return nil, fmt.Errorf("%w. Correct or remove it, or run mh init without --yes", err)
		}
		r.notef("%v", err)
		return nil, nil
	}
	r.noteMove(role, key, value, file)
	return roles, nil
}

func (r *Roles) proposeHarness(ctx context.Context, roles config.RoleOverrides, role string) (config.RoleOverrides, error) {
	kept, err := r.keep(role, "harness", func(value string) (config.RoleOverrides, error) {
		if value == "" && !follows(role) {
			value = coordinatorOf(roles)
		}
		next := with(roles, role, "harness", value)
		return next, r.fits(ctx, next, role)
	})
	if kept != nil || err != nil {
		r.reviewerSet = role == reviewer && kept != nil
		return kept, err
	}
	names, faults := r.harnessesFor(roles, role, func(name string) error { return r.fits(ctx, inHarness(roles, role, name), role) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no usable harness can run the %s with these config files: %s", role, strings.Join(faults, "; "))
	}
	def := names[0]
	switch {
	case role == coordinator:
		def = inOrder(names, coordinatorOrder)[0]
		if caveat := caveats[def]; caveat != "" {
			r.notef("neither claude-code nor agy can be the coordinator's harness here, so it defaults to %s. %s", def, caveat)
		}
	case role == reviewer:
		def = r.reviewerDefault(roles, names)
	case slices.Contains(names, coordinatorOf(roles)):
		def = coordinatorOf(roles)
	}
	return inHarness(roles, role, def), nil
}

// inOrder returns names with those in order first.
func inOrder(names, order []string) []string {
	first := slices.DeleteFunc(slices.Clone(order), func(name string) bool { return !slices.Contains(names, name) })
	rest := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return slices.Contains(first, name) })
	return append(first, rest...)
}

// reviewerDefault picks another harness than the coordinator's, for independent
// reviews, but only if it offers the reviewer's usual permissions. Otherwise it's
// the coordinator's, if it's one of names.
func (r *Roles) reviewerDefault(roles config.RoleOverrides, names []string) string {
	usual := cmp.Or(roles[reviewer]["permissions"], config.UsualPermissions(reviewer))
	names = inOrder(names, reviewerOrder)
	for _, name := range names {
		if name != coordinatorOf(roles) && r.config(name).Headless.Offers(usual) {
			return name
		}
	}
	if slices.Contains(names, coordinatorOf(roles)) {
		return coordinatorOf(roles)
	}
	r.notef("no usable harness can run the reviewer with %s permissions; it defaults to %s", usual, names[0])
	return names[0]
}

func (r *Roles) proposeModel(ctx context.Context, roles config.RoleOverrides, role string) (config.RoleOverrides, error) {
	name, subagent := runsIn(roles, role)
	kept, err := r.keep(role, "model", func(model string) (config.RoleOverrides, error) {
		if err := r.checkModel(name, subagent, model); err != nil {
			return nil, err
		}
		effort, _, _ := r.existing(role, "effort")
		if r.effortOfAnother(role, name) != "" {
			effort = ""
		}
		if err := r.checkNeeded(name, subagent, model, effort); err != nil {
			return nil, err
		}
		next := with(roles, role, "model", model)
		return next, r.Check(ctx, role, next)
	})
	if kept == nil {
		kept = roles
	}
	return kept, err
}

func (r *Roles) proposeEffort(ctx context.Context, roles config.RoleOverrides, role string) (config.RoleOverrides, error) {
	name, subagent := runsIn(roles, role)
	if old := r.effortOfAnother(role, name); old != "" {
		value, file, _ := r.existing(role, "effort")
		r.notef("%s = %q in %s doesn't move into the profile: it was set for %s, and the %s runs in %s now",
			config.KeyPath("roles", role, "effort"), value, file, old, role, name)
		return roles, nil
	}
	kept, err := r.keep(role, "effort", func(effort string) (config.RoleOverrides, error) {
		model := r.Loaded.Config.ResolveModel(roles[role]["model"])
		efforts, known := r.efforts(name, subagent, model)
		switch {
		case effort == "" || !known || slices.Contains(efforts, effort):
		case len(efforts) == 0:
			return nil, fmt.Errorf("%s has no efforts to choose in %s", model, name)
		default:
			return nil, fmt.Errorf("it isn't one of %s", strings.Join(efforts, ", "))
		}
		next := with(roles, role, "effort", effort)
		return next, r.Check(ctx, role, next)
	})
	if kept == nil {
		kept = roles
	}
	return kept, err
}

// effortOfAnother returns the harness that the config files' effort for a role was set
// for, if that isn't the one that it runs in now. The reviewer only follows the
// coordinator's if it's set to.
func (r *Roles) effortOfAnother(role, name string) string {
	if effort, _, _ := r.existing(role, "effort"); effort == "" {
		return ""
	}
	old, _, ok := r.existing(role, "harness")
	if old == "" && (ok || role != reviewer) {
		old, _, _ = r.existing(coordinator, "harness")
	}
	if old == name {
		return ""
	}
	return old
}

// Ask shows the roles, and changes one at a time until the user accepts them. With
// Yes, it returns them as they are. It can be called again with what it returned.
func (r *Roles) Ask(ctx context.Context, roles config.RoleOverrides) (config.RoleOverrides, error) {
	if r.Yes {
		return roles, nil
	}
	for {
		r.Show(roles)
		role := ""
		err := r.ask(cmp.Or(r.Accept, "Enter to accept")+", or a role to change", "", func(answer string) (err error) {
			if answer != "" {
				role, err = pickRole(answer)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		if role == "" {
			return roles, nil
		}
		if roles, err = r.change(ctx, roles, role); err != nil {
			return nil, err
		}
	}
}

// pickRole finds the role by its name, the start of it, or its number in the table.
func pickRole(answer string) (string, error) {
	var found []string
	for i, role := range config.RoleNames {
		if strings.HasPrefix(role, strings.ToLower(answer)) || answer == strconv.Itoa(i+1) {
			found = append(found, role)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%q isn't a role; answer with one of %s", answer, strings.Join(config.RoleNames, ", "))
	}
	return found[0], nil
}

// Show prints what each role runs on.
func (r *Roles) Show(roles config.RoleOverrides) {
	width := r.Width
	if width > 0 {
		width = max(width-2, 1) // the indent
	}
	r.printf("\n%s\n", indent(r.table(roles, width)))
	// A subagent's definition denies the tools.
	name, subagent := runsIn(roles, reviewer)
	if c := r.config(name); !subagent && c.IsHeadless() && !slices.Contains(c.Headless.Argv, "@"+config.ArgReadOnly) {
		r.notef("mh has no read-only arguments for %s, so reviews being read-only rests on the reviewer's prompt and on mh's check of the worktrees\n", name)
	}
}

func (r *Roles) table(roles config.RoleOverrides, width int) string {
	// Next to "coordinator's" twice, 80 columns leave 22 for these.
	notes := map[string]string{
		coordinator: "leads and talks to you",
		"builder":   "writes the code",
		"explorer":  "reads code for others",
		reviewer:    "independent check",
	}
	if name, _ := runsIn(roles, reviewer); name == coordinatorOf(roles) {
		notes[reviewer] = "check, not independent"
	}
	var b strings.Builder
	t := table.Roles{
		Loaded: r.Loaded.WithDefaultProfile("", roles),
		Notes:  notes,
		Empty: func(role, key string) string {
			name, subagent := runsIn(roles, role)
			if key == "effort" && r.withoutEffort(name, subagent, roles[role]["model"]) {
				return ""
			}
			if subagent {
				return "coordinator's"
			}
			return "default"
		},
	}
	t.Write(&b, width)
	return b.String()
}

// change asks for a role's harness, model and effort. If the config files would be
// invalid with the answers, it says why and returns roles as they were.
func (r *Roles) change(ctx context.Context, roles config.RoleOverrides, role string) (config.RoleOverrides, error) {
	next, dropped, err := r.askHarness(ctx, roles, role)
	if err != nil {
		return nil, err
	}
	next, more, err := r.askModel(next, role)
	if err != nil {
		return nil, err
	}
	if next, err = r.askEffort(next, role); err != nil {
		return nil, err
	}
	if err := r.checkAll(ctx, next); err != nil {
		r.notef("the %s stays as it was: %v", role, err)
		return roles, nil
	}
	if next[role]["effort"] != "" { // a new one took the place of the dropped one
		more = nil
	}
	if role == reviewer && !maps.Equal(next[role], roles[role]) {
		r.reviewerSet = true
	}
	for _, line := range append(dropped, more...) {
		r.notef("%s", line)
	}
	return next, nil
}

// checkAll is Check for roles that don't change any more.
func (r *Roles) checkAll(ctx context.Context, roles config.RoleOverrides) error {
	return r.Check(ctx, config.RoleNames[len(config.RoleNames)-1], roles)
}

func (r *Roles) askHarness(ctx context.Context, roles config.RoleOverrides, role string) (next config.RoleOverrides, dropped []string, err error) {
	current, _ := runsIn(roles, role)
	names, _ := r.harnessesFor(roles, role, func(name string) error {
		if name == current {
			return nil
		}
		next, _ := r.moveTo(ctx, roles, role, name)
		return r.fitsAll(ctx, roles, next, role)
	})
	if !slices.Contains(names, current) {
		names = append(names, current)
		slices.Sort(names)
	}
	if len(names) == 1 {
		r.notef("only %s can run the %s here", current, role)
		return roles, nil, nil
	}
	lines := slices.Clone(names)
	if i := slices.Index(names, config.HarnessFx); i >= 0 && role == coordinator {
		lines[i] += " (experimental)"
	}
	i, err := r.choose(title(role)+"'s harness", lines, names, current)
	if err != nil || i < 0 || names[i] == current {
		return roles, nil, err
	}
	next, dropped = r.moveTo(ctx, roles, role, names[i])
	return next, dropped, nil
}

// moveTo returns roles with one in another harness, without its model and effort. If
// that's the coordinator, the reviewer's harness is proposed again, and the roles that
// then run elsewhere or in another way keep only what works there. changes says what
// that did to the other roles.
func (r *Roles) moveTo(ctx context.Context, roles config.RoleOverrides, role, name string) (next config.RoleOverrides, changes []string) {
	next = inNewHarness(roles, role, name)
	for _, other := range movedAlong(roles, next, role) {
		if other != reviewer {
			next, changes = r.dropUnfit(next, other, changes)
		}
	}
	old := next[reviewer]
	if role == coordinator && !r.reviewerSet {
		if name := r.reviewerAgain(ctx, next); name != "" && name != old["harness"] {
			line := fmt.Sprintf("the reviewer moves to %s", name)
			if old["model"] != "" || old["effort"] != "" {
				line += ", without its model and effort"
			}
			return inNewHarness(next, reviewer, name), append(changes, line)
		}
	}
	if slices.Contains(movedAlong(roles, next, role), reviewer) {
		next, changes = r.dropUnfit(next, reviewer, changes)
	}
	return next, changes
}

func inNewHarness(roles config.RoleOverrides, role, name string) config.RoleOverrides {
	return with(with(inHarness(roles, role, name), role, "model", ""), role, "effort", "")
}

// reviewerAgain returns the harness that Propose would choose for the reviewer next to
// the other roles, or "" if it fits in none.
func (r *Roles) reviewerAgain(ctx context.Context, roles config.RoleOverrides) string {
	try := func(name string) config.RoleOverrides { return inNewHarness(roles, reviewer, name) }
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(r.harnesses)), func(name string) bool {
		return r.runnable(try(name), reviewer) != nil
	})
	quiet := *r
	quiet.Out = io.Discard // this runs for each harness in the coordinator's menu
	for len(names) > 0 {
		name := quiet.reviewerDefault(roles, names)
		if r.fits(ctx, try(name), reviewer) == nil {
			return name
		}
		names = slices.DeleteFunc(names, func(n string) bool { return n == name })
	}
	return ""
}

// dropUnfit returns roles without the model and effort of one that don't work where it
// runs, and lines with one for each that it dropped.
func (r *Roles) dropUnfit(roles config.RoleOverrides, role string, lines []string) (config.RoleOverrides, []string) {
	name, subagent := runsIn(roles, role)
	model, effort := roles[role]["model"], roles[role]["effort"]
	if r.checkModel(name, subagent, model) != nil || r.checkNeeded(name, subagent, model, effort) != nil {
		roles = with(roles, role, "model", "")
		lines = append(lines, fmt.Sprintf("the %s's model %q is dropped: it doesn't work %s", role, model, where(name, subagent)))
	}
	roles, line := r.dropEffort(roles, role)
	if line != "" {
		lines = append(lines, line)
	}
	return roles, lines
}

// movedAlong returns the roles other than role whose harness, or whether they're a
// subagent in it, isn't the same in next as in roles.
func movedAlong(roles, next config.RoleOverrides, role string) (moved []string) {
	for _, other := range config.RoleNames {
		name, subagent := runsIn(roles, other)
		nextName, nextSubagent := runsIn(next, other)
		if other != role && (name != nextName || subagent != nextSubagent) {
			moved = append(moved, other)
		}
	}
	return moved
}

// dropEffort returns roles without a role's effort, and a line that says so, unless
// it's known to work with what the role runs on.
func (r *Roles) dropEffort(roles config.RoleOverrides, role string) (next config.RoleOverrides, line string) {
	effort := roles[role]["effort"]
	name, subagent := runsIn(roles, role)
	efforts, _ := r.efforts(name, subagent, r.Loaded.Config.ResolveModel(roles[role]["model"]))
	if effort == "" || slices.Contains(efforts, effort) {
		return roles, ""
	}
	at := where(name, subagent)
	if model := roles[role]["model"]; model != "" {
		at = "with " + model
	}
	return with(roles, role, "effort", ""), fmt.Sprintf("the %s's effort %q is dropped: it isn't known to work %s", role, effort, at)
}

func where(name string, subagent bool) string {
	if subagent {
		return "for a subagent in " + name
	}
	return "in " + name
}

// fitsAll is fits for the role that changes from roles to next, and the ones that it
// moves along. The rest stays as it is, so every error counts.
func (r *Roles) fitsAll(ctx context.Context, roles, next config.RoleOverrides, role string) error {
	if err := r.runnable(next, role); err != nil {
		return err
	}
	for _, other := range movedAlong(roles, next, role) {
		if err := r.runnable(next, other); err != nil {
			return fmt.Errorf("the %s can't run there too: %w", other, err)
		}
	}
	return r.checkAll(ctx, next)
}

func title(role string) string { return strings.ToUpper(role[:1]) + role[1:] }
