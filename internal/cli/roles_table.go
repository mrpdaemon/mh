package cli

import (
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

// configuredModel returns a role's model as the config names it, so that an alias
// for a long URL stays short, or "" if it stands for no model.
func configuredModel(c *config.Config, role string) string {
	if model := c.Role(role).Model; c.ResolveModel(model) != "" {
		return model
	}
	return ""
}

// rolesTable prints what each role runs on in l, and marks the values that are set
// elsewhere than in the shown profile or task.
type rolesTable struct {
	l   *config.Loaded
	own func(source string) bool
	// defaultProfile is what the legend calls the default profile, before its name.
	defaultProfile string

	marked []string // the sources of the marked values, each once
}

func (t *rolesTable) write(b *strings.Builder, width int) {
	header := []string{"ROLE", "HARNESS", "MODEL", "EFFORT", "RUNS AS"}
	var rows [][]string
	for _, role := range config.RoleNames {
		rows = append(rows, t.row(role))
	}
	_ = printFitted(b, header, rows, width) // a Builder's writes don't fail
	if len(t.marked) > 0 {
		b.WriteString("\n" + printable(t.legend()) + "\n")
	}
}

func (t *rolesTable) row(role string) []string {
	c := t.l.Config
	r := c.Role(role)
	source := func(role, key string) string { return t.l.Sources[config.KeyPath("roles", role, key)] }

	harnessFrom := role
	if r.Harness == "" {
		harnessFrom = "coordinator"
	}
	row := []string{
		role,
		t.cell(c.RoleHarness(role), source(harnessFrom, "harness")),
		t.cell(configuredModel(c, role), source(role, "model")),
		t.cell(r.Effort, source(role, "effort")),
	}
	if role == "coordinator" || c.RoleHarness(role) == "" { // no harness: an invalid config
		return append(row, "-")
	}
	mode, modeSource := t.l.RunMode(role), ""
	if r.RunAs != "" {
		modeSource = source(role, "run_as")
	}
	runsAs := t.cell(mode.As, modeSource)
	if mode.As == config.RunProcess {
		if permissions, from := t.l.Permissions(role); permissions != "" {
			runsAs += ", " + t.cell(permissions, from)
		}
	}
	return append(row, runsAs)
}

// cell returns a value with its mark, if its source needs one. An empty source is
// that of a value that nothing sets, and mh's own are a reset model and the usual
// permissions.
func (t *rolesTable) cell(value, source string) string {
	value = printable(orDash(value))
	if source == "" || config.IsDefault(source) || t.own(source) {
		return value
	}
	if !slices.Contains(t.marked, source) {
		t.marked = append(t.marked, source)
	}
	return value + "*"
}

func (t *rolesTable) legend() string {
	var names []string
	for _, source := range t.marked {
		if profile, ok := strings.CutPrefix(source, "profile "); ok {
			source = t.defaultProfile + " " + profile
		}
		names = append(names, source)
	}
	last := len(names) - 1
	if last == 0 {
		return "* from " + names[0]
	}
	return "* from " + strings.Join(names[:last], ", ") + " or " + names[last] + "; --verbose shows which"
}
