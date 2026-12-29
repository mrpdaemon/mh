package setup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/modellist"
)

const (
	defaultName = "default" // of the profile
	coordinator = "coordinator"
	reviewer    = "reviewer"

	maxModels = 30 // how many models are listed without being asked for

	harnessDefault = "the harness's default" // no model or effort, for a coordinator or a process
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

// harness is what the wizard found out about a harness.
type harness struct {
	interactive, headless bool // the command that runs a coordinator, or a process, is on PATH
	models                []modellist.Model
	err                   error // why the models can't be read
}

func (w *wizard) coordinator() string { return w.roles[coordinator]["harness"] }

// config returns a harness's table, or nil.
func (w *wizard) config(name string) *config.Harness { return w.base.Config.Harnesses[name] }

// findHarnesses reads the models of the harnesses on PATH, unless there's a
// default profile already. It fails if none of them can run the coordinator.
func (w *wizard) findHarnesses(ctx context.Context) error {
	if name, _ := w.base.DefaultProfile(); name != "" {
		return nil
	}
	w.harnesses = map[string]*harness{}
	names := append(slices.Collect(maps.Keys(w.base.Config.Harnesses)), config.InteractiveHarnesses()...)
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		c, h := w.config(name), &harness{}
		w.harnesses[name] = h
		if command := config.InteractiveCommand(name); command != "" {
			h.interactive = w.onPath(command)
		}
		// A command that starts with a placeholder, as the fake harness's, isn't an agent CLI.
		if c.IsHeadless() && !strings.HasPrefix(c.Headless.Argv[0], "{") {
			h.headless = w.onPath(c.Headless.Argv[0])
		}
		if !h.interactive && !h.headless || c == nil || c.Models == nil {
			continue
		}
		if len(c.Models.Argv) > 0 {
			w.printf("reading %s's models…\n", name)
		}
		h.models, h.err = modellist.Read(ctx, c, modellist.Options{LookPath: w.LookPath})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if h.err != nil {
			hint := ""
			if len(c.Models.Argv) > 0 && !errors.Is(h.err, exec.ErrNotFound) {
				hint = fmt.Sprintf("\n%s may need a login; to see all that it says, run: %s", name, strings.Join(c.Models.Argv, " "))
			}
			w.notef("left out %s: %v%s", name, h.err, hint)
		}
	}

	var faults []string
	for _, name := range config.InteractiveHarnesses() {
		err := w.usable(name, false)
		if err == nil {
			return nil
		}
		faults = append(faults, err.Error())
	}
	return fmt.Errorf("no harness that can run the coordinator is usable: %s. Install one of them or correct what's wrong, then run mh init again", strings.Join(faults, "; "))
}

// usable returns why a harness can't run a process, or else a coordinator.
func (w *wizard) usable(name string, process bool) error {
	h := w.harnesses[name]
	if h == nil {
		return fmt.Errorf("there's no harness named %q", name)
	}
	found, command := h.interactive, config.InteractiveCommand(name)
	if process {
		if !w.config(name).IsHeadless() {
			return fmt.Errorf("%s isn't headless", name)
		}
		found, command = h.headless, w.config(name).Headless.Argv[0]
	}
	switch {
	case command == "":
		return fmt.Errorf("%s can't run the coordinator", name)
	case !found:
		return fmt.Errorf("%s isn't on PATH", command)
	}
	return h.err
}

// askRoles asks what goes into the default profile, unless a config file names one.
func (w *wizard) askRoles(ctx context.Context) error {
	if name, _ := w.base.DefaultProfile(); name != "" {
		w.notef("the default profile %q decides the roles' harnesses (roles.profile in %s)", name, w.source("roles", "profile"))
		return nil
	}
	if err := w.askProfileName(); err != nil {
		return err
	}
	w.noteAliases()
	for _, role := range config.RoleNames { // they limit which harness the coordinator can have
		w.move(role, "run_as")
	}
	for _, role := range config.RoleNames {
		w.move(role, "permissions")
		for _, ask := range []func(context.Context, string) error{w.askHarness, w.askModel, w.askEffort} {
			if err := ask(ctx, role); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *wizard) askProfileName() error {
	files := strings.Join(w.base.ProfileFiles(defaultName), ", ")
	if files == "" {
		w.profile = defaultName
		return nil
	}
	const command = "mh profile default " + defaultName
	if w.Yes {
		return fmt.Errorf("a profile named %s exists already, in %s, but isn't the default one; to make it that, run %s", defaultName, files, command)
	}
	w.notef("a profile named %s exists already, in %s; to make that one the default, stop here and run %s", defaultName, files, command)
	free := ""
	for i := 2; free == "" || len(w.base.ProfileFiles(free)) > 0; i++ {
		free = fmt.Sprintf("%s-%d", defaultName, i)
	}
	return w.ask("Name of the new default profile", free, func(name string) error {
		if err := w.base.CheckNewProfileName(name); err != nil {
			return err
		}
		w.profile = name
		return nil
	})
}

// noteAliases says which of the config files' aliases counted without a role that
// names them, when mh had roles of its own. An alias of no model only counted if it
// has needs.
func (w *wizard) noteAliases() {
	choose := func(model string) string {
		if w.Yes {
			return fmt.Sprintf("use mh profile set %s --role <role>.model=%s", w.profile, model)
		}
		if model == "<model>" {
			return "choose it below"
		}
		return fmt.Sprintf("answer %s below", model)
	}
	c := w.base.Config
	for _, alias := range []struct {
		name  string
		roles []string // that it was the model of
	}{{"strongest", []string{coordinator, "builder", "explorer"}}, {reviewer, []string{reviewer}}} {
		m, key := c.Models[alias.name], c.AliasKey(alias.name)
		services := strings.Join(m.Needs, ", ")
		roles := slices.DeleteFunc(alias.roles, func(role string) bool {
			_, _, named := w.existing(role, "model")
			return named
		})
		switch {
		case m.ID != "" && services != "": // only the alias has the needs
			w.notef("%s = %q in %s no longer sets any role's model by itself; to run a role on that model, with the services it needs (%s), %s",
				key, m.ID, w.base.Sources[key], services, choose(alias.name))
		case m.ID != "":
			w.notef("%s = %q in %s no longer sets any role's model by itself; to run a role on that model, %s", key, m.ID, w.base.Sources[key], choose("<model>"))
		case services != "" && len(roles) > 0:
			w.notef("%s = %q in %s no longer applies to a role by itself, so mh doesn't start the services it needs (%s) for the %s; to keep them for a role, %s",
				key, m.ID, w.base.Sources[key], services, strings.Join(roles, ", "), choose(alias.name))
		}
	}
}

// existing returns what the config files set in [roles.<role>], and which file does.
func (w *wizard) existing(role, key string) (value, file string, ok bool) {
	file = w.base.Sources[config.KeyPath("roles", role, key)]
	if file == "" || config.IsDefault(file) {
		return "", "", false
	}
	r := w.base.Config.Role(role)
	value = map[string]string{
		"harness": r.Harness, "model": r.Model, "effort": r.Effort, "run_as": r.RunAs, "permissions": r.Permissions,
	}[key]
	if role == coordinator && key == "harness" && value == "" {
		return "", "", false // it says nothing, as the coordinator follows no other role
	}
	return value, file, true
}

// move takes over what the config files set for a key that has no question.
func (w *wizard) move(role, key string) {
	if value, file, ok := w.existing(role, key); ok && value != "" {
		w.noteMove(role, key, value, file)
		w.roles.Set(role, key, value)
	}
}

func (w *wizard) noteMove(role, key, value, file string) {
	to := "moves into the profile"
	if value == "" {
		to = "decides, so that isn't asked"
	}
	w.notef("%s = %q in %s %s", config.KeyPath("roles", role, key), value, file, to)
}

// keep makes what the config files set the answer, if use takes it. Otherwise it
// says why, or fails with w.Yes. refused means that a question has to be asked.
func (w *wizard) keep(role, key string, use func(string) error) (kept, refused bool, err error) {
	value, file, ok := w.existing(role, key)
	if !ok {
		return false, false, nil
	}
	if err := use(value); err != nil {
		err = fmt.Errorf("%s = %q in %s can't move into the default profile: %w", config.KeyPath("roles", role, key), value, file, err)
		if w.Yes {
			return false, true, fmt.Errorf("%w. Correct or remove it, or run mh init without --yes", err)
		}
		w.notef("%v", err)
		return false, true, nil
	}
	w.noteMove(role, key, value, file)
	return true, false, nil
}

// edit returns what adding the default profile with roles would change.
func (w *wizard) edit(ctx context.Context, roles config.RoleOverrides) (config.ProfileResult, error) {
	return config.EditProfile(ctx, config.ProfileEdit{
		Name: w.profile, Create: true, Set: roles, Default: true, MoveRoleKeys: true,
		DryRun: true, Replace: w.replace(w.settings, w.repos),
	})
}

// answer sets a role's key in the profile, or leaves it out if value is empty, if
// the config files would be valid.
func (w *wizard) answer(ctx context.Context, role, key, value string) error {
	roles := w.with(role, key, value)
	if err := w.check(ctx, role, roles); err != nil {
		return err
	}
	w.roles = roles
	return nil
}

// with returns the roles with one key changed.
func (w *wizard) with(role, key, value string) config.RoleOverrides {
	roles := config.RoleOverrides{}
	for r, keys := range w.roles {
		roles[r] = maps.Clone(keys)
	}
	if value != "" {
		roles.Set(role, key, value)
	} else if delete(roles[role], key); len(roles[role]) == 0 {
		delete(roles, role)
	}
	return roles
}

// check returns what would be wrong with the config files once the profile has
// roles. Another profile can need an answer that comes after role's, so errors
// about the later roles in one don't count yet.
func (w *wizard) check(ctx context.Context, role string, roles config.RoleOverrides) error {
	_, err := w.edit(ctx, roles)
	if err == nil {
		return nil
	}
	later := config.RoleNames[slices.Index(config.RoleNames, role)+1:]
	if inner := errors.Unwrap(err); inner != nil { // without EditProfile's note that nothing was changed
		err = inner
	}
	return dropErrors(err, func(ke *config.KeyError) bool { return slices.Contains(later, ke.ProfileRole) })
}

// fits returns why a role can't run in a harness, which is value in the profile.
func (w *wizard) fits(ctx context.Context, role, name, value string) error {
	if role == coordinator || w.isProcess(role, name) {
		if err := w.usable(name, role != coordinator); err != nil {
			return err
		}
	}
	return w.check(ctx, role, w.with(role, "harness", value))
}

// isProcess reports whether a role is a process in the harness, by what's
// answered so far.
func (w *wizard) isProcess(role, name string) bool {
	return config.RunModeOf(w.roles[role]["run_as"], name, w.coordinator()).As == config.RunProcess
}

func (w *wizard) askHarness(ctx context.Context, role string) error {
	follows := role != coordinator && role != reviewer
	kept, refused, err := w.keep(role, "harness", func(value string) error {
		name := cmp.Or(value, w.coordinator())
		if !follows {
			value = name // the reviewer's is always written
		}
		if err := w.fits(ctx, role, name, value); err != nil {
			return err
		}
		w.roles = w.with(role, "harness", value)
		return nil
	})
	if err != nil {
		return err
	}
	if !kept {
		if err := w.chooseHarness(ctx, role, follows, refused); err != nil {
			return err
		}
	}
	if role == reviewer {
		w.noteReviewer()
	}
	return nil
}

func (w *wizard) chooseHarness(ctx context.Context, role string, follows, refused bool) error {
	// Without a harness of its own, the role keeps following the coordinator's.
	value := func(name string) string {
		if follows && name == w.coordinator() {
			return ""
		}
		return name
	}
	var names, faults []string
	for _, name := range slices.Sorted(maps.Keys(w.harnesses)) {
		if name != w.coordinator() && w.usable(name, role != coordinator) != nil {
			continue
		}
		if err := w.fits(ctx, role, name, value(name)); err != nil {
			faults = append(faults, name+": "+strings.ReplaceAll(err.Error(), "\n", "; "))
			if role == coordinator || name == w.coordinator() {
				w.notef("left out %s for the %s: %v", name, role, err)
			}
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return fmt.Errorf("no usable harness can run the %s with these config files: %s", role, strings.Join(faults, "; "))
	}
	use := func(name string) error {
		w.roles = w.with(role, "harness", value(name))
		return nil
	}

	lines, def := slices.Clone(names), ""
	switch role {
	case coordinator:
		def = inOrder(names, coordinatorOrder)[0]
		if caveat := caveats[def]; caveat != "" {
			w.notef("neither claude-code nor agy can be the coordinator's harness here, so it defaults to %s. %s", def, caveat)
		}
		if i := slices.Index(names, config.HarnessFx); i >= 0 {
			lines[i] += " (experimental)"
		}
	case reviewer:
		def = w.reviewerDefault(names)
	default:
		if def = names[0]; slices.Contains(names, w.coordinator()) {
			def = w.coordinator()
		}
		if len(names) == 1 && !refused {
			return use(def)
		}
	}
	return w.chooseFrom(title(role)+"'s harness", lines, names, def, use)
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
func (w *wizard) reviewerDefault(names []string) string {
	usual := cmp.Or(w.roles[reviewer]["permissions"], config.UsualPermissions(reviewer))
	names = inOrder(names, reviewerOrder)
	for _, name := range names {
		if name != w.coordinator() && w.config(name).Headless.Offers(usual) {
			return name
		}
	}
	if slices.Contains(names, w.coordinator()) {
		return w.coordinator()
	}
	w.notef("no usable harness can run the reviewer with %s permissions; it defaults to %s", usual, names[0])
	return names[0]
}

func (w *wizard) noteReviewer() {
	name := w.roles[reviewer]["harness"]
	if name == w.coordinator() {
		w.notef("the coordinator runs in %s too, so reviews won't be independent", name)
	}
	// A subagent's definition denies the tools.
	if w.isProcess(reviewer, name) && !slices.Contains(w.config(name).Headless.Argv, "@"+config.ArgReadOnly) {
		w.notef("mh has no read-only arguments for %s, so reviews being read-only rests on the reviewer's prompt and on mh's check of the worktrees", name)
	}
}

// runsIn returns the harness that a role is going to run in, and whether it's a
// subagent there.
func (w *wizard) runsIn(role string) (name string, subagent bool) {
	name = cmp.Or(w.roles[role]["harness"], w.coordinator())
	return name, role != coordinator && !w.isProcess(role, name)
}

// offered returns the models to choose from for a role in the harness.
func (w *wizard) offered(name string, subagent bool) []modellist.Model {
	models := w.harnesses[name].models
	if !subagent {
		return models
	}
	if own := config.SubagentChoices(name); own != nil {
		models = nil
		for _, id := range own {
			models = append(models, modellist.Model{ID: id})
		}
		return models
	}
	return slices.DeleteFunc(slices.Clone(models), func(m modellist.Model) bool { return config.CheckSubagentModel(name, m.ID) != nil })
}

// listed returns the harness's model with that ID.
func (w *wizard) listed(name, id string) (model modellist.Model, ok bool) {
	models := w.harnesses[name].models
	i := slices.IndexFunc(models, func(m modellist.Model) bool { return m.ID == id })
	if i < 0 {
		return modellist.Model{}, false
	}
	return models[i], true
}

// checkModel returns why a model or an alias isn't one to run a role on.
func (w *wizard) checkModel(name string, subagent bool, model string) error {
	id := w.base.Config.ResolveModel(model)
	if id == "" {
		return nil
	}
	if subagent {
		if err := config.CheckSubagentModel(name, id); err != nil {
			return fmt.Errorf("%q %w", id, err)
		}
		if config.SubagentChoices(name) != nil {
			return nil
		}
	}
	if c := w.config(name); c == nil || c.Models == nil {
		return nil
	}
	if _, ok := w.listed(name, id); ok || name == config.HarnessClaudeCode && config.KnownModel(name, id) {
		return nil
	}
	return fmt.Errorf("%s doesn't list a model %q", name, id)
}

func (w *wizard) askModel(ctx context.Context, role string) error {
	name, subagent := w.runsIn(role)
	use := func(model string) error {
		if err := w.checkModel(name, subagent, model); err != nil {
			return err
		}
		return w.answer(ctx, role, "model", model)
	}
	if kept, _, err := w.keep(role, "model", use); kept || err != nil {
		return err
	}
	def := harnessDefault
	if subagent {
		def = "the coordinator's model"
	}
	heading := fmt.Sprintf("%s's model in %s", title(role), name)
	if c := w.config(name); c == nil || c.Models == nil {
		if !w.Yes {
			w.printf("\n")
		}
		return w.ask(heading, def, func(answer string) error {
			if answer == def {
				answer = ""
			}
			return use(answer)
		})
	}

	models := w.offered(name, subagent)
	var shown []string // the IDs in the list shown last
	show := func(heading string, models []modellist.Model) {
		width := 0
		for _, m := range models {
			if m.Name != "" {
				width = max(width, len(m.ID))
			}
		}
		var lines []string
		for _, m := range models {
			lines = append(lines, strings.TrimSpace(fmt.Sprintf("%-*s  %s", width, m.ID, m.Name)))
			shown = append(shown, m.ID)
		}
		w.menu(heading, lines)
	}
	showAll := func() {
		shown = nil
		show(heading, append([]modellist.Model{{ID: def}}, models...))
	}
	switch {
	case w.Yes:
	case len(models) > maxModels:
		w.printf("\n%s: %d to choose from.\n", heading, len(models))
	default:
		showAll()
	}
	return w.ask("Number, ID, words to search for, or all", def, func(answer string) error {
		if answer == def {
			return use("")
		}
		err := w.checkModel(name, subagent, answer)
		if err == nil {
			return use(answer)
		}
		if n, notNumber := strconv.Atoi(answer); notNumber == nil && shown != nil {
			if n < 1 || n > len(shown) {
				return fmt.Errorf("there's no number %d in the list", n)
			}
			if shown[n-1] == def {
				return use("")
			}
			return use(shown[n-1])
		}
		if answer == "all" {
			showAll()
			return errAskAgain
		}
		matches := search(models, answer)
		switch {
		case len(matches) == 0:
			return err
		case len(matches) > maxModels:
			return fmt.Errorf("%d models match %q; add another word", len(matches), answer)
		}
		shown = nil
		show(fmt.Sprintf("Models that match %q", answer), matches)
		return errAskAgain
	})
}

// search returns the models whose ID and name have every word of text.
func search(models []modellist.Model, text string) []modellist.Model {
	words := strings.Fields(strings.ToLower(text))
	return slices.DeleteFunc(slices.Clone(models), func(m modellist.Model) bool {
		in := strings.ToLower(m.ID + " " + m.Name)
		return slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(in, word) })
	})
}

// efforts returns the efforts that a role can have in the harness with a resolved
// model. known is false if mh can't tell, and any might do.
func (w *wizard) efforts(name string, subagent bool, model string) (efforts []string, known bool) {
	c := w.config(name)
	if c == nil || c.Models == nil || subagent && !config.SubagentEffort(name) {
		return nil, false
	}
	perModel := len(c.Models.Argv) > 0 && c.Models.ItemEfforts != ""
	if model == "" && perModel {
		return nil, false
	}
	efforts = c.Models.Efforts
	if m, ok := w.listed(name, model); ok {
		efforts = m.Efforts
	}
	return efforts, perModel || len(efforts) > 0
}

// oldHarness returns the harness that the config files put a role in, or "" if
// they don't say. The reviewer only follows the coordinator's if it's set to.
func (w *wizard) oldHarness(role string) string {
	name, _, ok := w.existing(role, "harness")
	if name == "" && (ok || role != reviewer) {
		name, _, _ = w.existing(coordinator, "harness")
	}
	return name
}

func (w *wizard) askEffort(ctx context.Context, role string) error {
	name, subagent := w.runsIn(role)
	model := w.base.Config.ResolveModel(w.roles[role]["model"])
	efforts, known := w.efforts(name, subagent, model)
	use := func(effort string) error {
		if effort != "" && known && !slices.Contains(efforts, effort) {
			if len(efforts) == 0 {
				return fmt.Errorf("%s has no efforts to choose in %s", model, name)
			}
			return fmt.Errorf("it isn't one of %s", strings.Join(efforts, ", "))
		}
		return w.answer(ctx, role, "effort", effort)
	}
	value, file, _ := w.existing(role, "effort")
	if old := w.oldHarness(role); value != "" && old != "" && old != name {
		w.notef("%s = %q in %s doesn't move into the profile: it was set for %s, and the %s runs in %s now",
			config.KeyPath("roles", role, "effort"), value, file, old, role, name)
	} else if kept, _, err := w.keep(role, "effort", use); kept || err != nil {
		return err
	}
	if len(efforts) == 0 {
		return nil
	}
	def := harnessDefault
	if subagent {
		def = "the coordinator's effort"
	}
	return w.choose(title(role)+"'s effort", append([]string{def}, efforts...), def, func(effort string) error {
		if effort == def {
			effort = ""
		}
		return use(effort)
	})
}

func title(role string) string { return strings.ToUpper(role[:1]) + role[1:] }
