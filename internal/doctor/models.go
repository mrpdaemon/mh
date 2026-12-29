package doctor

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/modellist"
)

// modelsTimeout is how long each harness may take to list its models.
var modelsTimeout = 10 * time.Second

// modelUse is a role's model in a harness that lists its models.
type modelUse struct {
	role, by   string
	configured bool // by is a configured role, and not a profile's or a task's
	harness    string
	model      string // with an alias resolved
	alias      string // "" if the role names the model itself
	effort     string
	needs      string // the services, or ""
	// Where to change the model and the effort.
	modelSetting, effortSetting keySetting
}

// keySetting is a key and where to change it, as from checker.setting.
type keySetting struct {
	text  string
	unset bool // the role inherits the value, and needs one of its own
}

// name is the short one, since an alias can stand for a long URL.
func (u modelUse) name() string {
	if u.alias != "" {
		return u.alias
	}
	return u.model
}

// noteModel records a valid role's model for checkModels, unless the harness's list
// can't tell anything about it. l has the roles of owner, such as "task x", or the
// configured ones if owner is empty.
func (c *checker) noteModel(l *config.Loaded, role, owner string) {
	r, name := l.Config.Role(role), l.Config.RoleHarness(role)
	h, model := l.Config.Harnesses[name], l.Config.ResolveModel(r.Model)
	switch {
	case model == "" || h == nil || h.Models == nil || len(h.Models.Argv) == 0:
		return
	case !listsModel(l, role):
		return
	case c.invalidTable(config.KeyPath("harnesses", name, "models")):
		return // config reports it
	}
	u := modelUse{role: role, by: "the " + role, configured: owner == "", harness: name, model: model, effort: r.Effort}
	if owner != "" {
		u.by = owner + "'s " + role
	}
	u.modelSetting = c.roleSetting(l, u, owner, "model")
	if model != r.Model {
		u.alias = r.Model
		if !u.modelSetting.unset {
			key := l.Config.AliasKey(r.Model)
			u.modelSetting.text = c.setting(key, l.Sources[key])
		}
	}
	if r.Effort != "" {
		u.effortSetting = c.roleSetting(l, u, owner, "effort")
	}
	if needs := l.Config.Needs(name, r.Model); len(needs) == 1 {
		u.needs = "the service " + needs[0]
	} else if len(needs) > 1 {
		u.needs = "the services " + enumerate(needs)
	}
	c.modelUses = append(c.modelUses, u)
}

// listsModel reports whether the harness's list can have the role's model. The
// config's validation knows what other subagents take.
func listsModel(l *config.Loaded, role string) bool {
	return role == "coordinator" || l.RunMode(role).As == config.RunProcess || config.SameModels(l.Config.RoleHarness(role))
}

// roleSetting returns where to change a key of u's role. A profile or a task can
// inherit the default profile's value, which may be right for what the role runs on
// there. Then it needs one of its own.
func (c *checker) roleSetting(l *config.Loaded, u modelUse, owner, name string) keySetting {
	key := config.KeyPath("roles", u.role, name)
	source, configured := l.Sources[key], c.l.Config
	profile, _ := c.l.DefaultProfile()
	inherited := owner != "" && profile != "" && source == "profile "+profile
	same := listsModel(c.l, u.role) && configured.RoleHarness(u.role) == u.harness && configured.ResolveModel(configured.Role(u.role).Model) == u.model
	if !inherited || same {
		return keySetting{text: c.setting(key, source)}
	}
	if own, ok := strings.CutPrefix(owner, "profile "); ok {
		text := fmt.Sprintf("%s.%s with mh profile set %s --role %s.%s=<value>", config.KeyPath("profiles", own), key, own, u.role, name)
		return keySetting{text, true}
	}
	return keySetting{c.setting(key, owner), true}
}

// checkModels compares the models that the groups before it noted with what their
// harnesses list.
func (c *checker) checkModels(ctx context.Context) {
	uses := map[string][]modelUse{}
	for _, u := range c.modelUses {
		uses[u.harness] = append(uses[u.harness], u)
	}
	tools := c.harnessTools()
	names := slices.DeleteFunc(sortedKeys(uses), func(name string) bool {
		command := c.l.Config.Harnesses[name].Models.Argv[0]
		_, err := exec.LookPath(command)
		// The list's command can be another one than the harness's, which tools doesn't check.
		return err != nil && slices.ContainsFunc(tools, func(t tool) bool { return t.command == command })
	})
	lists := make([]struct {
		models []modellist.Model
		err    error
	}, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		if slices.ContainsFunc(uses[name], func(u modelUse) bool { return u.needs == "" }) {
			wg.Go(func() {
				lists[i].models, lists[i].err = modellist.Read(ctx, c.l.Config.Harnesses[name], modellist.Options{Timeout: modelsTimeout})
			})
		}
	}
	wg.Wait()
	for i, name := range names {
		c.compareModels(name, uses[name], lists[i].models, lists[i].err)
	}
}

// unlisted is a model that its harness doesn't list, or not with the effort.
type unlisted struct {
	model, effort string // effort is empty if it's about the model
	match         modellist.Match
	uses          []modelUse
}

// setting is the one that p's fix names for u.
func (p *unlisted) setting(u modelUse) keySetting {
	if p.effort != "" {
		return u.effortSetting
	}
	return u.modelSetting
}

// add adds u, unless the fix for its role as configured is the same.
func (p *unlisted) add(u modelUse) {
	if !slices.ContainsFunc(p.uses, func(v modelUse) bool { return v.configured && v.role == u.role && p.setting(v) == p.setting(u) }) {
		p.uses = append(p.uses, u)
	}
}

// compareModels reports on the uses of a harness's models. models and err are what
// reading its list returned, or both nil if there's nothing to compare.
func (c *checker) compareModels(harness string, uses []modelUse, models []modellist.Model, err error) {
	table := c.l.Config.Harnesses[harness].Models
	command := strings.Join(table.Argv, " ")
	if err != nil {
		fix := "run " + command + " to see why"
		if _, missing := exec.LookPath(table.Argv[0]); missing != nil {
			key := config.KeyPath("harnesses", harness, "models", "argv")
			fix = "install " + table.Argv[0] + ", or correct " + c.setting(key, c.l.Sources[key])
		}
		c.warn(harness, fix, "not compared: %v", err)
		return
	}
	var compared, effortless, skipped, needs []string
	var problems []*unlisted
	for _, u := range uses {
		if u.needs != "" {
			skipped = append(skipped, u.name())
			needs = append(needs, u.name()+" needs "+u.needs)
			continue
		}
		compared = append(compared, u.model)
		match := modellist.Find(table, models, u.model, u.effort)
		if match.Listed {
			continue
		}
		p := &unlisted{model: u.model, match: match}
		if len(match.Efforts) > 0 {
			if u.effort == "" { // mh can't tell what the harness does then
				effortless = append(effortless, u.model)
				continue
			}
			p.effort = u.effort
		}
		if i := slices.IndexFunc(problems, func(q *unlisted) bool { return q.model == p.model && q.effort == p.effort }); i >= 0 {
			p = problems[i]
		} else {
			problems = append(problems, p)
		}
		p.add(u)
	}

	compared = unique(compared)
	listed := len(compared)
	for _, model := range compared {
		if slices.Contains(effortless, model) || slices.ContainsFunc(problems, func(p *unlisted) bool { return p.model == model }) {
			listed--
		}
	}
	if listed > 0 || len(effortless) > 0 || len(needs) > 0 {
		c.ok(harness, "%s", modelsSummary(command, len(models), len(compared), listed, unique(effortless), len(unique(skipped)), unique(needs)))
	}
	for _, p := range problems {
		c.warnUnlisted(harness, command, p)
	}
}

// modelsSummary says how many of the compared models are listed, which ones only
// with an effort that their roles don't have, and which aren't compared, since they
// need services.
func modelsSummary(command string, total, compared, listed int, effortless []string, skipped int, needs []string) string {
	var parts []string
	if compared > 0 {
		parts = append(parts, fmt.Sprintf("%s lists %s", command, plural(total, "model")))
	}
	verb := "are"
	if listed == 1 {
		verb = "is"
	}
	switch {
	case listed == 0:
	case compared == 1:
		parts = append(parts, "the one in use is among them")
	case listed == compared:
		parts = append(parts, fmt.Sprintf("the %d in use are among them", listed))
	default:
		parts = append(parts, fmt.Sprintf("%d of the %d in use %s among them", listed, compared, verb))
	}
	if len(effortless) > 0 {
		verb := "is"
		if len(effortless) > 1 {
			verb = "are"
		}
		parts = append(parts, fmt.Sprintf("%s %s listed only with an effort, and used without one", list(effortless), verb))
	}
	if skipped > 0 {
		text := list(needs) + ", so it isn't compared"
		if skipped > 1 {
			text = list(needs) + ", so they aren't compared"
		}
		if compared == 0 {
			text = "not asked: " + text
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "; ")
}

func (c *checker) warnUnlisted(harness, command string, p *unlisted) {
	var by, aliases, settings, missing []string
	for _, u := range p.uses {
		by = append(by, u.by)
		if u.alias != "" {
			aliases = append(aliases, u.alias)
		}
		if s := p.setting(u); s.unset {
			missing = append(missing, s.text)
		} else {
			settings = append(settings, s.text)
		}
	}
	model := fmt.Sprintf("%q", p.model)
	switch aliases = unique(aliases); len(aliases) {
	case 0:
	case 1:
		model += " (alias " + aliases[0] + ")"
	default:
		model += " (aliases " + enumerate(aliases) + ")"
	}
	var fixes []string
	if len(settings) > 0 {
		fixes = append(fixes, "correct "+list(unique(settings)))
	}
	if len(missing) > 0 {
		fixes = append(fixes, "set "+list(unique(missing)))
	}
	fix := strings.Join(fixes, ", and ") + ", unless " + harness + " takes it without listing it"
	if p.effort != "" {
		efforts := "the effort "
		if len(p.match.Efforts) > 1 {
			efforts = "the efforts "
		}
		c.warn(harness, fix, "%s lists %s only with %s, not with %s; used by %s",
			harness, model, efforts+enumerate(p.match.Efforts), p.effort, list(by))
		return
	}
	closest := "it lists none with a similar name"
	switch len(p.match.Closest) {
	case 0:
		fix += "; " + command + " prints those that it lists"
	case 1:
		closest = "the closest is " + p.match.Closest[0]
	default:
		closest = "the closest are " + enumerate(p.match.Closest)
	}
	c.warn(harness, fix, "%s isn't a model that %s lists; %s; used by %s", model, harness, closest, list(by))
}
