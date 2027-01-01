package config

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/xdg"
)

var (
	repoName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`) // names a folder and a tmux window
	issueRepo   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	templateVar = regexp.MustCompile(`\{([^{}]*)\}`)
	// argVar matches engine placeholders plus near-misses like {Model}; other braces, e.g. JSON, are literal.
	argVar = regexp.MustCompile(`\{\s*([A-Za-z_][A-Za-z0-9_-]*)\s*\}`)
	// Placeholders allowed in headless argv (design §13.1).
	headlessVars = []string{"prompt", "prompt_file", "model", "effort", "session", "mh"}
)

// KeyError is a validation error about one key.
type KeyError struct {
	Key     string // dotted, as in KeyPath; may be a table or an array entry
	Source  string // as in Loaded.Sources; empty if there are Settings, or if nothing sets the key
	Message string
	Role    string // the configured role, or a task's, that it's about
	// ProfileRole is the role if it's about a profile on top of the default one. Role is empty then.
	ProfileRole string
	Moved       bool // a config file sets it in [roles.<role>], but it belongs in the default profile
	NoProfile   bool // the config names no default profile
	// Settings are the ones that don't work together, if it isn't about one value.
	Settings []Setting
	// Err is the context's error if the check of the key didn't finish, so the value may be fine.
	Err error
}

func (e *KeyError) Unwrap() error { return e.Err }

// CutShort reports whether err, from Load or a change of the config, has a check that the
// context ended, so that it doesn't show that the config is invalid.
func CutShort(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (e *KeyError) Error() string {
	if len(e.Settings) > 0 {
		return e.Key + ": " + e.Detail()
	}
	if e.Source == "" {
		return e.Key + ": " + e.Message
	}
	return fmt.Sprintf("%s (from %s): %s", e.Key, e.Source, e.Message)
}

// Detail returns the message and where the values are from, without the key.
func (e *KeyError) Detail() string {
	if len(e.Settings) == 0 && e.Source == "" {
		return e.Message
	}
	if len(e.Settings) == 0 {
		return fmt.Sprintf("%s (from %s)", e.Message, e.Source)
	}
	var settings []string
	for _, s := range e.Settings {
		settings = append(settings, fmt.Sprintf("%s = %q from %s", s.Key, s.Value, s.Source))
	}
	return fmt.Sprintf("%s (%s)", e.Message, strings.Join(settings, "; "))
}

// Setting is a key's value and where it's from, as in Loaded.Sources.
type Setting struct{ Key, Value, Source string }

// Warning is a problem with one key that doesn't make the config invalid.
type Warning struct {
	Key     string // as in KeyError
	Text    string // the whole warning, key or repo included
	Renamed bool   // Key is the old name of a key
}

func (w Warning) String() string { return w.Text }

type validator struct {
	l      *Loaded
	prefix string // "profiles.<name>." when checking a profile's roles
	// configured means that the profile is the default one, so that its roles are
	// the configured ones.
	configured bool
	// missing means that there's no default profile, or that it lacks the
	// coordinator's harness, which the caller reports.
	missing bool
	errs    []error
}

func (v *validator) errorf(key, format string, a ...any) {
	v.errs = append(v.errs, &KeyError{Key: v.prefix + key, Source: v.source(key), Message: fmt.Sprintf(format, a...)})
}

// tableErrorf is errorf for the table at path. Sources only has the keys in it.
func (v *validator) tableErrorf(path []string, format string, a ...any) {
	_, source := lookup(slices.Concat(v.l.files, v.l.sets), path...)
	v.errs = append(v.errs, &KeyError{Key: KeyPath(path...), Source: source, Message: fmt.Sprintf(format, a...)})
}

func (v *validator) source(key string) string {
	entry, _, _ := strings.Cut(key, "[") // array entries share the array's source
	for _, k := range []string{v.prefix + key, key, entry} {
		if src := v.l.Sources[k]; src != "" {
			return src
		}
	}
	return SourceDefault
}

func (v *validator) warnf(key, format string, a ...any) {
	v.l.Warnings = append(v.l.Warnings, Warning{Key: key, Text: fmt.Sprintf(format, a...)})
}

// vars checks that s only uses the given {variables} and has no stray braces.
func (v *validator) vars(key, s string, allowed ...string) bool {
	for _, m := range templateVar.FindAllStringSubmatch(s, -1) {
		if !slices.Contains(allowed, m[1]) {
			if len(allowed) == 0 {
				v.errorf(key, "unknown variable {%s}; none are allowed here", m[1])
			} else {
				v.errorf(key, "unknown variable {%s}; allowed: {%s}", m[1], strings.Join(allowed, "}, {"))
			}
			return false
		}
	}
	if strings.ContainsAny(templateVar.ReplaceAllString(s, ""), "{}") {
		v.errorf(key, "unbalanced brace in %q", s)
		return false
	}
	return true
}

// argVars checks the placeholders in a headless argv or group entry.
func (v *validator) argVars(key, s string) {
	for _, m := range argVar.FindAllStringSubmatch(s, -1) {
		if !slices.Contains(headlessVars, m[1]) || m[0] != "{"+m[1]+"}" {
			v.errorf(key, "unknown variable %s; allowed: {%s}", m[0], strings.Join(headlessVars, "}, {"))
			return
		}
	}
}

func (v *validator) oneOf(key, value string, allowed ...string) {
	if !slices.Contains(allowed, value) {
		v.errorf(key, "%q must be one of %s", value, strings.Join(allowed, ", "))
	}
}

// path expands ~ and {code_dir} and requires an absolute result.
func (v *validator) path(key, value, codeDir string) string {
	allowed := []string{"code_dir"}
	if codeDir == "" {
		allowed = nil
	}
	if !v.vars(key, value, allowed...) {
		return value
	}
	p, err := xdg.ExpandHome(strings.ReplaceAll(value, "{code_dir}", codeDir))
	if err != nil {
		v.errorf(key, "%v", err)
		return value
	}
	if !filepath.IsAbs(p) {
		v.errorf(key, "%q must be an absolute path or start with ~ or {code_dir}", value)
		return value
	}
	return filepath.Clean(p)
}

// validate checks all but the profiles. missing is as in validator.
func (l *Loaded) validate(ctx context.Context, missing bool) []error {
	v := &validator{l: l, missing: missing}
	c := l.Config

	v.paths()

	v.vars("branch.standalone_template", c.Branch.StandaloneTemplate, "task", "name")
	if c.Branch.StandaloneTemplate == "" {
		v.errorf("branch.standalone_template", "must not be empty")
	}
	v.vars("branch.template", c.Branch.Template, "project", "task", "name")

	v.trackers()

	if d, err := time.ParseDuration(c.GitHub.MaxAge); err != nil || d < 0 {
		v.errorf("github.max_age", "%q is not a duration such as 1m, or 0", c.GitHub.MaxAge)
	}
	if d, err := time.ParseDuration(c.Down.Wait); err != nil || d < 0 {
		v.errorf("down.wait", "%q is not a duration such as 10m, or 0", c.Down.Wait)
	}

	v.runner()
	v.harnesses()
	v.services()
	v.roles()
	v.types()
	v.repos(ctx)
	return v.errs
}

// paths expands and checks [paths].
func (v *validator) paths() {
	p := &v.l.Config.Paths
	p.CodeDir = v.path("paths.code_dir", p.CodeDir, "")
	p.TasksDir = v.path("paths.tasks_dir", p.TasksDir, p.CodeDir)
	p.HooksDir = v.path("paths.hooks_dir", p.HooksDir, p.CodeDir)
	p.RolesDir = v.path("paths.roles_dir", p.RolesDir, p.CodeDir)
}

// trackers checks [tracker] and [trackers].
func (v *validator) trackers() {
	c := v.l.Config
	v.tracker(c.Tracker, "tracker")
	for _, name := range sortedKeys(c.Trackers) {
		path := []string{"trackers", name}
		if name == DefaultTracker {
			v.tableErrorf(path, "the name is reserved: %q stands for [tracker]", name)
		} else if !repoName.MatchString(name) {
			v.tableErrorf(path, "invalid tracker name; use letters, digits, '.', '_' and '-'")
		}
		v.tracker(*c.Trackers[name], path...)
	}
}

// tracker checks the tracker in the table at path.
func (v *validator) tracker(t Tracker, path ...string) {
	key := func(k string) string { return KeyPath(append(slices.Clone(path), k)...) }
	v.oneOf(key("kind"), t.Kind, "none", "linear", TrackerGitHub)
	if _, err := regexp.Compile(t.IDPattern); err != nil || t.IDPattern == "" {
		v.errorf(key("id_pattern"), "invalid regular expression %q", t.IDPattern)
	}
	if u := t.URLTemplate; u != "" && v.vars(key("url_template"), u, "id") && !strings.Contains(u, "{id}") {
		v.errorf(key("url_template"), "must contain {id}")
	}
	if t.DefaultRepo != "" && !ValidIssueRepo(t.DefaultRepo) {
		v.errorf(key("default_repo"), "%q is not a GitHub repo as owner/repo", t.DefaultRepo)
	}
}

// ValidIssueRepo reports whether s names a repo on GitHub, as owner/repo.
func ValidIssueRepo(s string) bool {
	_, repo, _ := strings.Cut(s, "/")
	return issueRepo.MatchString(s) && repo != "." && repo != ".."
}

func (v *validator) runner() {
	r := &v.l.Config.Runner
	t := &r.Tmux
	if r.Kind != RunnerForeground {
		v.oneOf("runner.kind", r.Kind, RunnerTmux, RunnerTerminal)
	}
	v.oneOf("runner.tmux.layout", t.Layout, LayoutPerProject, LayoutSingle)
	v.oneOf("runner.tmux.split", t.Split, SplitSideBySide, SplitStacked)
	if r.Kind == RunnerTmux {
		if t.Layout == LayoutSingle && t.Session == "" {
			v.errorf("runner.tmux.session", "must not be empty")
		}
		if t.Layout == LayoutPerProject && t.HomeSession == "" {
			v.errorf("runner.tmux.home_session", "must not be empty")
		}
	}
	v.sessionName("runner.tmux.home_session", t.HomeSession)
	v.sessionName("runner.tmux.session", t.Session)

	type window struct{ session, name string }
	seen := map[window]string{}
	for i := range t.Pinned {
		p := &t.Pinned[i]
		entry := fmt.Sprintf("runner.tmux.pinned[%d]", i)
		if p.Session == "" {
			p.Session = t.TaskSession("")
		} else {
			v.sessionName(entry+".session", p.Session)
		}
		if len(p.Panes) == 0 {
			p.Panes = []string{"", ""}
		}
		if p.Name == "" {
			v.errorf(entry+".name", "must not be empty")
		} else if w := (window{p.Session, p.Name}); seen[w] != "" {
			v.errorf(entry+".name", "%s is also named %q in session %q", seen[w], p.Name, p.Session)
		} else {
			seen[w] = entry
		}
		if p.Dir == "" {
			v.errorf(entry+".dir", "must not be empty")
			continue
		}
		p.Dir = v.path(entry+".dir", p.Dir, v.l.Config.Paths.CodeDir)
		if !filepath.IsAbs(p.Dir) {
			continue
		}
		if _, err := os.Stat(p.Dir); errors.Is(err, fs.ErrNotExist) {
			v.warnf(entry+".dir", "%s.dir: %s does not exist", entry, p.Dir)
		}
	}
}

// sessionName rejects the characters tmux uses to separate parts of a target.
func (v *validator) sessionName(key, name string) {
	if strings.ContainsAny(name, ":.") {
		v.errorf(key, "%q must not contain ':' or '.'", name)
	}
}

func (v *validator) harnesses() {
	for _, name := range sortedKeys(v.l.Config.Harnesses) {
		h := v.l.Config.Harnesses[name]
		key := func(k ...string) string { return KeyPath(append([]string{"harnesses", name}, k...)...) }
		for _, e := range h.UnsetEnv {
			if !envName.MatchString(e) {
				v.errorf(key("unset_env"), "%q is not a variable name", e)
			} else if strings.HasPrefix(e, "MH_") {
				v.errorf(key("unset_env"), "%s can't be removed; mh needs its own variables", e)
			}
		}
		if h.Models != nil {
			v.modelList(h.Models, func(k string) string { return key("models", k) })
		}
		if h.Kind != "" && h.Kind != KindHeadless {
			v.errorf(key("kind"), "%q must be %q", h.Kind, KindHeadless)
			continue
		}
		if len(h.LaunchArgs) > 0 && !IsInteractive(name) {
			v.errorf(key("launch_args"), "only applies to interactive harnesses (%s)", strings.Join(InteractiveHarnesses(), ", "))
		}
		if h.Kind == "" && !h.IsHeadless() {
			if !IsInteractive(name) {
				v.errorf(key(), "needs a headless table (%s)", key("headless"))
			}
			continue
		}
		hl := h.Headless
		if hl == nil || len(hl.Argv) == 0 {
			v.errorf(key("headless", "argv"), "must not be empty")
			continue
		}
		v.oneOf(key("headless", "prompt_via"), hl.PromptVia, "arg", "stdin", "file")
		need := map[string]string{"arg": "{prompt}", "file": "{prompt_file}"}[hl.PromptVia]
		if need != "" && !slices.ContainsFunc(hl.Argv, func(a string) bool { return strings.Contains(a, need) }) {
			v.errorf(key("headless", "argv"), "prompt_via %q needs %s in argv", hl.PromptVia, need)
		}
		if hl.Session != "" {
			v.oneOf(key("headless", "session"), hl.Session, SessionGiven)
		}
		if hl.Session == SessionGiven {
			if !hl.UsesSession() {
				v.errorf(key("headless", "argv"), "session %q needs {session} in argv, or in a group that argv names", SessionGiven)
			}
			if hl.Output.Session != "" {
				v.errorf(key("headless", "session"), "%q can't be combined with %s", SessionGiven, key("headless", "output", "session"))
			}
		}
		for _, a := range hl.Argv {
			if g, ok := strings.CutPrefix(a, "@"); ok {
				_, ok := hl.Groups[g]
				switch {
				case g == ArgAccess:
					if hl.Access.Auto == nil && hl.Access.Full == nil {
						v.errorf(key("headless", "argv"), "@access needs %s or %s", key("headless", "access", "auto"), key("headless", "access", "full"))
					}
				case g == ArgReadOnly:
					if hl.ReadOnly == nil {
						v.errorf(key("headless", "argv"), "@read_only needs %s", key("headless", "read_only"))
					}
				case !ok:
					v.errorf(key("headless", "argv"), "group %s is not defined", a)
				}
				continue
			}
			v.argVars(key("headless", "argv"), a)
		}
		argList := func(args []string, k ...string) {
			for _, a := range args {
				v.argVars(key(append([]string{"headless"}, k...)...), a)
			}
		}
		argList(hl.Access.Auto, "access", "auto")
		argList(hl.Access.Full, "access", "full")
		argList(hl.ReadOnly, "read_only")
		for _, g := range sortedKeys(hl.Groups) {
			if g == ArgAccess || g == ArgReadOnly {
				v.errorf(key("headless", "groups", g), "the name is reserved: @%s stands for %s", g, key("headless", g))
			}
			argList(hl.Groups[g], "groups", g)
		}
		v.oneOf(key("headless", "output", "format"), hl.Output.Format, "json", "text")
		if hl.Output.Format == "json" && len(hl.Output.Response) == 0 {
			v.errorf(key("headless", "output", "response"), "must not be empty for json output")
		}
		match, resetIn := key("headless", "output", "limit", "match"), key("headless", "output", "limit", "reset_in")
		limit := hl.Output.Limit
		if _, err := regexp.Compile(limit.Match); err != nil {
			v.errorf(match, "invalid regular expression: %v", err)
		}
		if re, err := regexp.Compile(limit.ResetIn); err != nil {
			v.errorf(resetIn, "invalid regular expression: %v", err)
		} else if limit.ResetIn != "" && re.NumSubexp() == 0 {
			v.errorf(resetIn, "needs a group around the time until the reset, as in 'Resets in ([0-9dhms]+)'")
		}
		if limit.ResetIn != "" && limit.Match == "" {
			v.errorf(resetIn, "needs %s", match)
		}
		if hl.Output.Format == "json" && limit.Match != "" && len(hl.Output.Error) == 0 {
			v.errorf(match, "needs %s for json output", key("headless", "output", "error"))
		}
	}
}

// modelList checks a harness's models table. Without argv, the keys that describe
// its output don't count, since a list in the config leaves the built-in ones there.
func (v *validator) modelList(m *ModelList, key func(string) string) {
	if slices.ContainsFunc(m.List, func(id string) bool { return strings.TrimSpace(id) == "" }) {
		v.errorf(key("list"), "must not have an empty entry")
	}
	if slices.ContainsFunc(m.EffortSuffixes, func(s string) bool { return strings.TrimSpace(s) == "" }) {
		v.errorf(key("effort_suffixes"), "must not have an empty entry")
	}
	if len(m.Argv) == 0 {
		if len(m.List) == 0 {
			v.errorf(key("argv"), "must not be empty without %s", key("list"))
		}
		return
	}
	for _, a := range m.Argv {
		if p := argVar.FindString(a); p != "" {
			v.errorf(key("argv"), "unknown variable %s; none are allowed here", p)
		}
	}
	v.oneOf(key("format"), m.Format, FormatLines, FormatJSON, FormatTable)
	switch {
	case m.Format == FormatJSON && m.Items == "":
		v.errorf(key("items"), "must not be empty for %s output", FormatJSON)
	case m.Format == FormatTable && len(m.Columns) == 0:
		v.errorf(key("columns"), "must not be empty for %s output", FormatTable)
	}
}

// roleErrorf is errorf for one of a role's keys. When checking a profile, it names
// the key that the value is from, which can be another profile's or --set's.
func (v *validator) roleErrorf(role, key, format string, a ...any) {
	profileRole := ""
	if v.prefix != "" && !v.configured {
		role, profileRole = "", role
	}
	fullKey, source := v.prefix+key, v.source(key)
	if from := v.l.Sources[key]; v.prefix != "" && from != "" {
		fullKey, source = key, from
		if profile, ok := strings.CutPrefix(from, profileSource); ok {
			fullKey = KeyPath("profiles", profile) + "." + key
			source = v.l.Sources[fullKey]
		}
	}
	v.errs = append(v.errs, &KeyError{Key: fullKey, Source: source, Message: fmt.Sprintf(format, a...), Role: role, ProfileRole: profileRole})
}

// services checks [services] and everything that needs one.
func (v *validator) services() {
	c := v.l.Config
	for _, name := range sortedKeys(c.Services) {
		s := c.Services[name]
		key := func(k string) string { return KeyPath("services", name, k) }
		if !serviceName.MatchString(name) {
			v.errorf(KeyPath("services", name), "invalid service name; use letters, digits, '_' and '-'")
		}
		if strings.TrimSpace(s.Check) == "" {
			v.errorf(key("check"), "must not be empty")
		}
		if d, err := time.ParseDuration(s.ReadyTimeout); err != nil || d <= 0 {
			v.errorf(key("ready_timeout"), "%q is not a positive duration such as 2m", s.ReadyTimeout)
		}
		if s.MaxParallel < 0 {
			v.errorf(key("max_parallel"), "%d must not be negative; 0 means no limit", s.MaxParallel)
		}
	}

	needs := func(key string, names []string) {
		for _, name := range names {
			if c.Services[name] == nil {
				v.errorf(key, "no service named %q", name)
			}
		}
	}
	for _, alias := range sortedKeys(c.Models) {
		// An empty ID is the harness's own model, as with an empty string.
		if key := KeyPath("models", alias, "id"); c.Models[alias].table && v.l.Sources[key] == "" {
			v.errorf(key, "must be set when the alias is a table")
		}
		needs(KeyPath("models", alias, "needs"), c.Models[alias].Needs)
	}
	for _, name := range sortedKeys(c.Harnesses) {
		needs(KeyPath("harnesses", name, "needs"), c.Harnesses[name].Needs)
	}
}

func (v *validator) roles() {
	c := v.l.Config
	coordinator := c.Roles.Coordinator.Harness
	ch, ok := interactive[coordinator]
	missing := v.missing && coordinator == ""
	if !ok && !missing {
		v.roleErrorf(roleCoordinator, "roles.coordinator.harness", "%q can't run the coordinator; interactive harnesses: %s",
			coordinator, strings.Join(InteractiveHarnesses(), ", "))
	}
	models := map[string]string{} // role -> its model as the harness names it
	for _, role := range RoleNames[1:] {
		r, mode := c.Role(role), v.l.RunMode(role)
		errorf := func(k, format string, a ...any) { v.roleErrorf(role, KeyPath("roles", role, k), format, a...) }
		if r.Permissions != "" && r.Permissions != PermissionsAuto && r.Permissions != PermissionsFull {
			errorf("permissions", "%q must be one of %s, %s", r.Permissions, PermissionsAuto, PermissionsFull)
		}
		if d, err := time.ParseDuration(r.Timeout); v.prefix == "" && (err != nil || d <= 0) { // a profile can't set it
			errorf("timeout", "%q is not a positive duration such as 30m", r.Timeout)
		}
		if r.RunAs != "" && r.RunAs != RunSubagent && r.RunAs != RunProcess {
			errorf("run_as", "%q must be one of %s, %s", r.RunAs, RunSubagent, RunProcess)
		}
		if h := r.Harness; h != "" && c.Harnesses[h] == nil && !IsInteractive(h) {
			errorf("harness", "no harness named %q", h)
		}
		// The missing harness could be this one, and the role then a subagent, not a process.
		unclear := missing && r.RunAs == "" && HasSubagents(r.Harness)
		if ke := v.l.roleFault(role, v.prefix); ke != nil && !unclear {
			if v.prefix != "" {
				ke.Key, ke.Message = strings.TrimSuffix(v.prefix, "."), "the "+role+" "+ke.Message
				if !v.configured {
					ke.Role, ke.ProfileRole = "", role
				}
			}
			v.errs = append(v.errs, ke)
		}
		models[role] = c.ResolveModel(r.Model)
		if models[role] != "" && ch.Subagents && mode.As == RunSubagent && c.RoleHarness(role) == coordinator {
			models[role], _ = ch.Rule(models[role]) // roleFault reports the error
		}
	}
	if !ok {
		return
	}
	v.l.Models = SubagentModels{Builder: models[roleBuilder], Explorer: models[roleExplorer]}
	v.l.DefinitionModels = SubagentModels{
		Builder:  c.ResolveModel(c.Roles.Builder.Model),
		Explorer: c.ResolveModel(c.Roles.Explorer.Model),
		Reviewer: c.ResolveModel(c.Roles.Reviewer.Model),
	}
}

// types checks [types].
func (v *validator) types() {
	c := v.l.Config
	for _, name := range sortedKeys(c.Types) {
		path := []string{"types", name}
		if _, ok := tasktype.Get(name); !ok {
			v.tableErrorf(path, "unknown type of task %q; the types are: %s", name, strings.Join(tasktype.Names(), ", "))
			continue
		}
		if p := c.Types[name].Profile; p != "" && c.Profiles[p] == nil {
			v.errorf(typeProfileKey(name), "%v", c.UnknownProfile(p))
		}
	}
}

func (v *validator) repos(ctx context.Context) {
	c := v.l.Config
	for _, name := range sortedKeys(c.Repos) {
		r := c.Repos[name]
		key := func(k string) string { return KeyPath("repos", name, k) }
		if !repoName.MatchString(name) {
			v.errorf(KeyPath("repos", name), "invalid repo name; use letters, digits, '.', '_' and '-'")
		}
		v.oneOf(key("kind"), r.Kind, "git", "github")
		v.oneOf(key("delivery"), r.Delivery, "merge", "pr")
		v.oneOf(key("merge_style"), r.MergeStyle, "squash", "rebase")
		v.oneOf(key("stacking"), r.Stacking, StackingManual, StackingGhStack)
		if r.Stacking == StackingGhStack && r.Kind != "github" {
			v.errorf(key("stacking"), "%q needs kind = \"github\"", StackingGhStack)
		}
		if r.BranchTemplate != "" {
			v.vars(key("branch_template"), r.BranchTemplate, "task", "name")
		}
		if _, ok := c.TrackerNamed(r.Tracker); !ok {
			v.errorf(key("tracker"), "%v", c.UnknownTracker(r.Tracker))
		}
		r.Path = v.path(key("path"), r.Path, c.Paths.CodeDir)
		if !filepath.IsAbs(r.Path) {
			continue
		}
		if _, err := os.Stat(r.Path); errors.Is(err, fs.ErrNotExist) {
			v.warnf(key("path"), "repo %s: %s does not exist", name, r.Path)
		} else if !hasGitDir(r.Path) && !gitx.IsRepo(ctx, r.Path) {
			if err := ctx.Err(); err != nil {
				k := key("path")
				v.errs = append(v.errs, &KeyError{Key: k, Source: v.source(k), Err: err,
					Message: fmt.Sprintf("couldn't check whether %s is a git repository: %v", r.Path, err)})
			} else {
				v.errorf(key("path"), "%s is not a git repository", r.Path)
			}
		}
		if hook := filepath.Join(c.Paths.HooksDir, "init-"+name); len(r.Init) > 0 && isExecutable(hook) {
			v.errorf(key("init"), "both init and the hook %s are defined; keep one", hook)
		}
	}
}

// hasGitDir reports whether path is the top of a main checkout or a linked worktree,
// without starting git: every mh command checks every repo, several times. False only
// means that git has to tell. What git would refuse can pass: another user's repo, one
// that is bare by its config, damaged, unreadable or in a format that this git doesn't
// know, and one whose core.worktree is elsewhere. GIT_DIR and GIT_WORK_TREE don't count.
func hasGitDir(path string) bool {
	gitDir := path + "/.git"
	if b, err := os.ReadFile(gitDir); err == nil {
		dir, ok := strings.CutPrefix(strings.TrimRight(string(b), "\r\n"), "gitdir: ")
		if !ok || dir == "" {
			return false
		}
		if !filepath.IsAbs(dir) {
			dir = path + "/" + dir // not Join: its Clean is wrong for .. after a symlink
		}
		gitDir = dir
	}
	_, err := os.Stat(gitDir + "/HEAD")
	return err == nil
}

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
