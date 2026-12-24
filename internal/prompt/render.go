package prompt

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"text/template"

	"github.com/mrpdaemon/mh/prompts"
)

var (
	parseOnce sync.Once
	parsed    *template.Template
	files     []string
	parseErr  error
)

// templates parses every file in prompts.FS, each named by its full path.
// ParseFS would name them by base name, which collide.
func templates() (*template.Template, []string, error) {
	parseOnce.Do(func() {
		root := template.New("").Option("missingkey=error")
		parseErr = fs.WalkDir(prompts.FS, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := fs.ReadFile(prompts.FS, p)
			if err != nil {
				return err
			}
			if _, err := root.New(p).Parse(string(b)); err != nil {
				return err
			}
			files = append(files, p)
			return nil
		})
		slices.Sort(files)
		parsed = root
	})
	return parsed, files, parseErr
}

// Sections returns the template names assembled for d, in order (design
// §11.2): role sections, playbook sections for the coordinator, the harness
// add-on if there is one, then the facts. The coordinator gets only the sections
// for d's phase, plus the core unless d.PhaseOnly is set (design M1 §12.1).
func Sections(d *Data) ([]string, error) {
	_, all, err := templates()
	if err != nil {
		return nil, err
	}
	under := func(dir string) []string {
		var out []string
		for _, f := range all {
			if path.Dir(f) == dir {
				out = append(out, f)
			}
		}
		return out
	}
	out := under("roles/" + d.Role)
	if len(out) == 0 {
		return nil, fmt.Errorf("no prompt sections for role %q", d.Role)
	}
	if d.Role == RoleCoordinator {
		if !validPhase(d.Phase) {
			return nil, fmt.Errorf("unknown phase %q", d.Phase)
		}
		pb := DefaultPlaybook
		if d.Task != nil && d.Task.Playbook != "" {
			pb = d.Task.Playbook
		}
		sections := under("playbooks/" + pb)
		if len(sections) == 0 {
			return nil, fmt.Errorf("unknown playbook %q", pb)
		}
		out = slices.DeleteFunc(append(out, sections...), func(f string) bool { return !included(d, f) })
		if d.PhaseOnly {
			return out, nil
		}
	}
	if h := "harness/" + d.Harness + "/" + d.Role + ".md"; slices.Contains(all, h) {
		out = append(out, h)
	}
	facts := "facts/" + d.Role + ".md.tmpl"
	if !slices.Contains(all, facts) {
		return nil, fmt.Errorf("no facts template for role %q", d.Role)
	}
	return append(out, facts), nil
}

// Render writes the assembled prompt for d.
func Render(w io.Writer, d *Data) error {
	tmpl, _, err := templates()
	if err != nil {
		return err
	}
	names, err := Sections(d)
	if err != nil {
		return err
	}
	if d.Role == RoleCoordinator {
		names = slices.Insert(names, 0, "shared/phase.md")
	}
	parts := []string{fmt.Sprintf("<!-- mh role %s, mh %s -->", d.Role, d.Version)}
	for _, n := range names {
		var b bytes.Buffer
		if err := tmpl.ExecuteTemplate(&b, n, d); err != nil {
			return err
		}
		parts = append(parts, strings.TrimSpace(b.String()))
	}
	_, err = io.WriteString(w, strings.Join(parts, "\n\n")+"\n")
	return err
}
