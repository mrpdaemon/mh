package table

import (
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

// ConfiguredModel returns a role's model as the config names it, so that an alias
// for a long URL stays short, or "" if it stands for no model.
func ConfiguredModel(c *config.Config, role string) string {
	if model := c.Role(role).Model; c.ResolveModel(model) != "" {
		return model
	}
	return ""
}

// Roles prints what each role runs on in Loaded, and marks the values that are set
// elsewhere than in the shown profile or task.
type Roles struct {
	Loaded *config.Loaded
	// Names are the roles to print, by default all of them.
	Names []string
	// Own reports whether a source is the shown profile or task. Its values get no mark.
	// If it's nil, no value gets one.
	Own func(source string) bool
	// DefaultProfile is what the legend calls the default profile, before its name.
	DefaultProfile string
	// Notes has a few words per role. If set, they replace RUNS AS, in a last column
	// without a header.
	Notes map[string]string
	// Empty returns what a role's harness, model or effort shows without a value. If
	// it's nil or returns "", that's "-".
	Empty func(role, key string) string

	marked []string // the sources of the marked values, each once
}

// Write prints the table, and the legend if a value is marked, to fit width.
func (t *Roles) Write(b *strings.Builder, width int) {
	t.marked = nil
	header := []string{"ROLE", "HARNESS", "MODEL", "EFFORT", "RUNS AS"}
	if t.Notes != nil {
		header[len(header)-1] = ""
	}
	var rows [][]string
	names := t.Names
	if names == nil {
		names = config.RoleNames
	}
	for _, role := range names {
		rows = append(rows, t.row(role))
	}
	var lines strings.Builder
	_ = Print(&lines, header, rows, width) // a Builder's writes don't fail
	for line := range strings.Lines(lines.String()) {
		// An empty last cell leaves the padding of the one before it.
		b.WriteString(strings.TrimRight(line, " \n") + "\n")
	}
	if len(t.marked) > 0 {
		b.WriteString("\n" + Printable(t.legend()) + "\n")
	}
}

func (t *Roles) row(role string) []string {
	c := t.Loaded.Config
	r := c.Role(role)
	source := func(role, key string) string { return t.Loaded.Sources[config.KeyPath("roles", role, key)] }

	harnessFrom := role
	if r.Harness == "" {
		harnessFrom = "coordinator"
	}
	value := func(key, value, source string) string {
		if value == "" && t.Empty != nil {
			value = t.Empty(role, key)
		}
		return t.cell(value, source)
	}
	row := []string{
		role,
		value("harness", c.RoleHarness(role), source(harnessFrom, "harness")),
		value("model", ConfiguredModel(c, role), source(role, "model")),
		value("effort", r.Effort, source(role, "effort")),
	}
	if t.Notes != nil {
		return append(row, Printable(t.Notes[role]))
	}
	if role == "coordinator" || c.RoleHarness(role) == "" { // no harness: an invalid config
		return append(row, "-")
	}
	mode, modeSource := t.Loaded.RunMode(role), ""
	if r.RunAs != "" {
		modeSource = source(role, "run_as")
	}
	runsAs := t.cell(mode.As, modeSource)
	if mode.As == config.RunProcess {
		if permissions, from := t.Loaded.Permissions(role); permissions != "" {
			runsAs += ", " + t.cell(permissions, from)
		}
	}
	return append(row, runsAs)
}

// cell returns a value with its mark, if its source needs one. An empty source is
// that of a value that nothing sets, and mh's own are a reset model and the usual
// permissions.
func (t *Roles) cell(value, source string) string {
	value = Printable(OrDash(value))
	if source == "" || config.IsDefault(source) || t.Own == nil || t.Own(source) {
		return value
	}
	if !slices.Contains(t.marked, source) {
		t.marked = append(t.marked, source)
	}
	return value + "*"
}

func (t *Roles) legend() string {
	var names []string
	for _, source := range t.marked {
		if profile, ok := strings.CutPrefix(source, "profile "); ok {
			source = t.DefaultProfile + " " + profile
		}
		names = append(names, source)
	}
	last := len(names) - 1
	if last == 0 {
		return "* from " + names[0]
	}
	return "* from " + strings.Join(names[:last], ", ") + " or " + names[last] + "; --verbose shows which"
}
