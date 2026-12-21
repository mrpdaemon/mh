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
	"github.com/mrpdaemon/mh/internal/xdg"
)

// Claude model families, the only model names Claude Code subagents accept.
var claudeFamilies = []string{"opus", "sonnet", "haiku", "fable"}

// ClaudeFamily reduces a family name or a claude-<family>-… model ID to its
// family. It reports false for anything else.
func ClaudeFamily(model string) (string, bool) {
	if slices.Contains(claudeFamilies, model) {
		return model, true
	}
	rest, ok := strings.CutPrefix(model, "claude-")
	if !ok {
		return "", false
	}
	family, version, ok := strings.Cut(rest, "-")
	if !ok || version == "" || !slices.Contains(claudeFamilies, family) {
		return "", false
	}
	return family, true
}

var (
	repoName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	templateVar = regexp.MustCompile(`\{([^{}]*)\}`)
	// argVar matches engine placeholders plus near-misses like {Model}; other braces, e.g. JSON, are literal.
	argVar = regexp.MustCompile(`\{\s*([A-Za-z_][A-Za-z0-9_-]*)\s*\}`)
	// Placeholders allowed in headless argv (design §13.1).
	headlessVars = []string{"prompt", "prompt_file", "model", "effort", "session", "mh"}
)

type validator struct {
	l    *Loaded
	errs []error
}

func (v *validator) errorf(key, format string, a ...any) {
	v.errs = append(v.errs, fmt.Errorf("%s (from %s): %s", key, v.source(key), fmt.Sprintf(format, a...)))
}

func (v *validator) source(key string) string {
	if src := v.l.Sources[key]; src != "" {
		return src
	}
	return SourceDefault
}

func (v *validator) warnf(format string, a ...any) {
	v.l.Warnings = append(v.l.Warnings, fmt.Sprintf(format, a...))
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

func (l *Loaded) validate(ctx context.Context) []error {
	v := &validator{l: l}
	c := l.Config

	c.Paths.CodeDir = v.path("paths.code_dir", c.Paths.CodeDir, "")
	c.Paths.TasksDir = v.path("paths.tasks_dir", c.Paths.TasksDir, c.Paths.CodeDir)
	c.Paths.HooksDir = v.path("paths.hooks_dir", c.Paths.HooksDir, c.Paths.CodeDir)

	v.vars("branch.standalone_template", c.Branch.StandaloneTemplate, "task", "name")
	if c.Branch.StandaloneTemplate == "" {
		v.errorf("branch.standalone_template", "must not be empty")
	}
	v.vars("branch.template", c.Branch.Template, "project", "task", "name")

	v.oneOf("tracker.kind", c.Tracker.Kind, "none", "linear")
	if _, err := regexp.Compile(c.Tracker.IDPattern); err != nil || c.Tracker.IDPattern == "" {
		v.errorf("tracker.id_pattern", "invalid regular expression %q", c.Tracker.IDPattern)
	}
	if u := c.Tracker.URLTemplate; u != "" && v.vars("tracker.url_template", u, "id") && !strings.Contains(u, "{id}") {
		v.errorf("tracker.url_template", "must contain {id}")
	}

	v.oneOf("runner.kind", c.Runner.Kind, "tmux", "foreground")
	if c.Runner.Kind == "tmux" && c.Runner.Session == "" {
		v.errorf("runner.session", "must not be empty")
	}

	v.harnesses()
	v.roles()
	v.repos(ctx)
	return v.errs
}

func (v *validator) harnesses() {
	for _, name := range sortedKeys(v.l.Config.Harnesses) {
		h := v.l.Config.Harnesses[name]
		key := func(k ...string) string { return KeyPath(append([]string{"harnesses", name}, k...)...) }
		if name == HarnessClaudeCode {
			if h.Kind != "" || h.Headless != nil {
				v.errorf(key(), "claude-code is built in; only launch_args can be set")
			}
			continue
		}
		if h.Kind != KindHeadless {
			v.errorf(key("kind"), "%q must be %q", h.Kind, KindHeadless)
			continue
		}
		if len(h.LaunchArgs) > 0 {
			v.errorf(key("launch_args"), "only applies to claude-code")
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
		for _, a := range hl.Argv {
			if g, ok := strings.CutPrefix(a, "@"); ok {
				if _, ok := hl.Groups[g]; !ok {
					v.errorf(key("headless", "argv"), "group %s is not defined", a)
				}
				continue
			}
			v.argVars(key("headless", "argv"), a)
		}
		for _, g := range sortedKeys(hl.Groups) {
			for _, a := range hl.Groups[g] {
				v.argVars(key("headless", "groups", g), a)
			}
		}
		v.oneOf(key("headless", "output", "format"), hl.Output.Format, "json", "text")
		if hl.Output.Format == "json" && len(hl.Output.Response) == 0 {
			v.errorf(key("headless", "output", "response"), "must not be empty for json output")
		}
	}
}

func (v *validator) roles() {
	c := v.l.Config
	if h := c.Roles.Coordinator.Harness; h != HarnessClaudeCode {
		v.errorf("roles.coordinator.harness", "%q can't run the coordinator; only %s is interactive", h, HarnessClaudeCode)
	}
	if m := c.Roles.Coordinator.Model; c.ResolveModel(m) == "" {
		v.errorf("roles.coordinator.model", "%q resolves to an empty model", m)
	}
	if h := c.Roles.Reviewer.Harness; c.Harnesses[h] == nil {
		v.errorf("roles.reviewer.harness", "no harness named %q", h)
	} else if c.Harnesses[h].Kind != KindHeadless {
		v.errorf("roles.reviewer.harness", "%q isn't headless; the reviewer runs through mh agent run", h)
	}
	if d, err := time.ParseDuration(c.Roles.Reviewer.Timeout); err != nil || d <= 0 {
		v.errorf("roles.reviewer.timeout", "%q is not a positive duration such as 30m", c.Roles.Reviewer.Timeout)
	}

	// Builders and explorers run as Claude Code subagents, which only take family names.
	family := func(role, model string) string {
		resolved := c.ResolveModel(model)
		f, ok := ClaudeFamily(resolved)
		if !ok {
			shown := fmt.Sprintf("%q", resolved)
			if resolved != model {
				alias := KeyPath("models", model)
				shown = fmt.Sprintf("%q (alias %s, from %s)", resolved, alias, v.source(alias))
			}
			v.errorf("roles."+role+".model", "%s isn't a Claude model; %ss run as Claude Code subagents, so use %s, or an ID like claude-<family>-…",
				shown, role, strings.Join(claudeFamilies, ", "))
		}
		return f
	}
	v.l.Models = SubagentModels{
		Builder:  family("builder", c.Roles.Builder.Model),
		Explorer: family("explorer", c.Roles.Explorer.Model),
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
		if r.BranchTemplate != "" {
			v.vars(key("branch_template"), r.BranchTemplate, "task", "name")
		}
		r.Path = v.path(key("path"), r.Path, c.Paths.CodeDir)
		if !filepath.IsAbs(r.Path) {
			continue
		}
		if _, err := os.Stat(r.Path); errors.Is(err, fs.ErrNotExist) {
			v.warnf("repo %s: %s does not exist", name, r.Path)
		} else if !gitx.IsRepo(ctx, r.Path) {
			v.errorf(key("path"), "%s is not a git repository", r.Path)
		}
		if hook := filepath.Join(c.Paths.HooksDir, "init-"+name); len(r.Init) > 0 && isExecutable(hook) {
			v.errorf(key("init"), "both init and the hook %s are defined; keep one", hook)
		}
	}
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
