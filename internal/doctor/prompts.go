package doctor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/xdg"
)

func (c *checker) checkPrompts(context.Context) {
	if c.keyError("paths.roles_dir") != nil {
		c.warn("prompts", "correct paths.roles_dir", "not checked, since paths.roles_dir isn't valid")
		return
	}
	dir := c.l.Config.Paths.RolesDir
	var problems []prompt.Problem
	var unreadable []string           // errors, in the order found
	affected := map[string][]string{} // error -> prompts
	moved := map[string]bool{}        // paths of misplaced files, which each type with the role has
	checks := promptChecks()
	for _, pc := range checks {
		ls, err := prompt.LoadLayers(dir, pc.typ, pc.role)
		var misplaced *prompt.MisplacedError
		switch {
		case errors.As(err, &misplaced):
			for _, m := range misplaced.Files {
				if !moved[m.File.Path] {
					moved[m.File.Path] = true
					c.fail(m.File.Label, c.moveFix(m), "it %s, so mh prints no prompt for the %s", prompt.NotInType, pc.role)
				}
			}
			continue
		case err != nil:
			if affected[err.Error()] == nil {
				unreadable = append(unreadable, err.Error())
			}
			affected[err.Error()] = append(affected[err.Error()], pc.name)
			continue
		}
		for _, p := range ls.Problems {
			if !slices.Contains(problems, p) { // files for every role come up in each
				problems = append(problems, p)
			}
		}
		c.checkPrompt(pc, ls)
	}
	for _, msg := range unreadable {
		name := strings.Join(affected[msg], ", ")
		if len(affected[msg]) == len(checks) {
			name = "every role"
		}
		c.fail(name, "make it readable, or remove it", "%s; mh prints no prompt without it", msg)
	}
	for _, p := range problems {
		name := p.Path
		if rel, err := filepath.Rel(dir, p.Path); err == nil {
			name = filepath.Join("roles", rel)
		}
		c.warn(name, "rename, move or remove "+xdg.ShortenHome(p.Path), "ignored: %s", p.Message)
	}
}

// promptCheck is a prompt to check: a role's in tasks of a type.
type promptCheck struct {
	name string // "development builder", or the role alone if it's in no type
	typ  *tasktype.Type
	role string
}

// promptChecks returns every type's roles, then the roles that are in no type.
func promptChecks() []promptCheck {
	var checks []promptCheck
	inType := map[string]bool{}
	for _, t := range tasktype.All() {
		for _, role := range prompt.Roles {
			if t.HasRole(role) {
				checks = append(checks, promptCheck{t.Name + " " + role, t, role})
				inType[role] = true
			}
		}
	}
	for _, role := range prompt.Roles {
		if !inType[role] {
			checks = append(checks, promptCheck{role, prompt.Data{}.TaskType(), role})
		}
	}
	return checks
}

func (c *checker) moveFix(m prompt.Misplaced) string {
	return m.Fix(func(to string) string { return xdg.ShortenHome(filepath.Join(c.l.Config.Paths.RolesDir, to)) })
}

// checkPrompt reports which parts of a prompt are the user's.
func (c *checker) checkPrompt(pc promptCheck, ls *prompt.Layers) {
	sections, err := prompt.Sections(&prompt.Data{Role: pc.role, Type: pc.typ, Phase: prompt.PhaseAll, Layers: ls})
	if err != nil {
		c.fail(pc.name, "", "%v", err)
		return
	}
	var replaced []string
	for _, s := range sections {
		if s.File != nil && s.Kind != prompt.KindAddition && !slices.Contains(replaced, s.Name) {
			replaced = append(replaced, s.Name)
		}
	}
	var parts []string
	if ls.Replacement == nil && len(replaced) > 0 {
		parts = append(parts, "replaces "+strings.Join(replaced, ", "))
	}
	if n := len(ls.Additions); n > 0 {
		parts = append(parts, plural(n, "addition"))
	}
	custom := strings.Join(parts, "; ")
	switch {
	case ls.Replacement != nil:
		if custom != "" {
			custom = " (and has " + custom + ")"
		}
		c.warn(pc.name, fmt.Sprintf("use additions in %s.d/ or replace single sections, unless you want this", strings.TrimSuffix(ls.Replacement.Label, ".md")),
			"%s replaces the whole prompt%s, so improvements in new versions of mh don't reach it", ls.Replacement.Label, custom)
	case custom != "":
		c.ok(pc.name, "%s", custom)
	default:
		c.ok(pc.name, "built in")
	}
}
