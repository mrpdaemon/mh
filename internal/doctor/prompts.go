package doctor

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/prompt"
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
	affected := map[string][]string{} // error -> roles
	for _, role := range prompt.Roles {
		ls, err := prompt.LoadLayers(dir, role)
		if err != nil {
			if affected[err.Error()] == nil {
				unreadable = append(unreadable, err.Error())
			}
			affected[err.Error()] = append(affected[err.Error()], role)
			continue
		}
		for _, p := range ls.Problems {
			if !slices.Contains(problems, p) { // files for every role come up in each
				problems = append(problems, p)
			}
		}
		c.checkRole(role, ls)
	}
	for _, msg := range unreadable {
		name := strings.Join(affected[msg], ", ")
		if len(affected[msg]) == len(prompt.Roles) {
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

// checkRole reports which parts of a role's prompt are the user's.
func (c *checker) checkRole(role string, ls *prompt.Layers) {
	sections, err := prompt.Sections(&prompt.Data{Role: role, Phase: prompt.PhaseAll, Layers: ls})
	if err != nil {
		c.fail(role, "", "%v", err)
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
		c.warn(role, fmt.Sprintf("use additions in roles/%s.d/ or replace single sections, unless you want this", role),
			"%s replaces the whole prompt%s, so improvements in new versions of mh don't reach it", ls.Replacement.Label, custom)
	case custom != "":
		c.ok(role, "%s", custom)
	default:
		c.ok(role, "built in")
	}
}
