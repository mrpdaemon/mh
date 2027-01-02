package prompt

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"text/template/parse"

	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/prompts"
)

var (
	parseOnce sync.Once
	parsed    *template.Template
	files     []string
	parseErr  error
)

// templates returns the prompt files for tasks of type t: the templates, each named
// by its path, and the sorted paths. ParseFS would name them by base name, which collide.
func templates(t *tasktype.Type) (*template.Template, []string, error) {
	parseOnce.Do(func() {
		parsed = template.New("").Option("missingkey=error")
		files, parseErr = parseFiles(parsed, prompts.FS)
	})
	if parseErr != nil || t.Prompts.Files == nil {
		return parsed, files, parseErr
	}
	tmpl, err := parsed.Clone() // the original is cached
	if err != nil {
		return nil, nil, err
	}
	own, err := parseFiles(tmpl, t.Prompts.Files)
	if err != nil {
		return nil, nil, err
	}
	all := slices.Concat(files, own)
	slices.Sort(all)
	return tmpl, slices.Compact(all), nil
}

// parseFiles adds every file of fsys to root, and returns their sorted paths.
func parseFiles(root *template.Template, fsys fs.FS) ([]string, error) {
	var names []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		if _, err := root.New(p).Parse(string(b)); err != nil {
			return err
		}
		names = append(names, p)
		return nil
	})
	slices.Sort(names)
	return names, err
}

// typeDir has a type's own prompt files, laid out as the common ones.
func typeDir(t *tasktype.Type) string { return "types/" + t.Name + "/" }

// filesIn returns the files in the type's own folder dir, or else in the common one.
func filesIn(all []string, t *tasktype.Type, dir string) []string {
	for _, dir := range []string{typeDir(t) + dir, dir} {
		in := func(f string) bool { return path.Dir(f) == dir }
		if slices.ContainsFunc(all, in) {
			return slices.DeleteFunc(slices.Clone(all), func(f string) bool { return !in(f) })
		}
	}
	return nil
}

// fileFor returns the type's own version of a file, or else the common one, or "".
func fileFor(all []string, t *tasktype.Type, name string) string {
	for _, f := range []string{typeDir(t) + name, name} {
		if slices.Contains(all, f) {
			return f
		}
	}
	return ""
}

// Kind says what a Section is.
type Kind string

const (
	KindSection  Kind = "section" // a role or playbook section, or a role's full replacement
	KindShared   Kind = "shared"  // a shared text inside the section before it
	KindNotes    Kind = "notes"   // the harness notes
	KindFacts    Kind = "facts"
	KindAddition Kind = "addition" // a user's file at the end
)

// Section is one part of a prompt.
type Section struct {
	Name      string // "design"; for an addition or a full replacement, the file's label
	Kind      Kind
	Phases    []string // nil: the core, or a role without phases
	Protected bool
	File      *File  // the user's file; nil when built in
	In        string // for a shared text: the section that includes it
	template  string // built-in template, which a replaced section keeps
}

// Sections returns the parts of the prompt for d, in order (design §11.2): role
// sections, playbook sections for the coordinator, the harness add-on if there
// is one, the facts, then the user's additions. The coordinator gets only the
// sections for d's phase, plus the core unless d.PhaseOnly is set (design M1
// §12.1). In a type whose worktrees aren't trusted, a role whose prompt is the same in
// every type also gets the section untrusted (docs/design/task-types.md §11.2). A full
// replacement takes the place of all but the protected sections.
//
// A replaceable shared text follows each built-in section that includes it. It's
// there for listing: the section's own text contains it.
func Sections(d *Data) ([]Section, error) {
	t := d.TaskType()
	tmpl, all, err := templates(t)
	if err != nil {
		return nil, err
	}
	files := roleFiles(all, t, d.Role)
	if len(files) == 0 {
		return nil, fmt.Errorf("no prompt sections for role %q", d.Role)
	}
	if d.Role == RoleCoordinator {
		if !validPhase(t, d.Phase) {
			return nil, fmt.Errorf("unknown phase %q", d.Phase)
		}
		pb := t.DefaultPlaybook
		if d.Task != nil && d.Task.Playbook != "" {
			pb = d.Task.Playbook
		}
		sections := filesIn(all, t, "playbooks/"+pb)
		if len(sections) == 0 {
			return nil, fmt.Errorf("unknown playbook %q", pb)
		}
		files = append(files, sections...)
	}

	layers := d.Layers
	if layers == nil {
		layers = &Layers{}
	}
	var out []Section
	if f := layers.Replacement; f != nil && !d.PhaseOnly {
		out = append(out, Section{Name: f.Label, Kind: KindSection, File: f})
	}
	for _, f := range files {
		name := sectionName(f)
		phases := t.Prompts.Phases[d.Role][name]
		protected := isProtected(t, d.Role, name)
		if !included(d, phases) || layers.Replacement != nil && !protected {
			continue
		}
		s := Section{Name: name, Kind: KindSection, Phases: phases, Protected: protected, template: f}
		if !protected {
			s.File = layers.Sections[name]
		}
		out = append(out, s)
		if s.File != nil {
			continue
		}
		for _, shared := range includedShared(tmpl, f) {
			out = append(out, Section{Name: shared, Kind: KindShared, Phases: s.Phases, File: layers.Shared[shared], In: name, template: sharedTemplate(shared)})
		}
	}
	if d.PhaseOnly {
		return out, nil
	}
	if h := fileFor(all, t, "harness/"+d.Harness+"/"+d.Role+".md"); h != "" {
		out = append(out, Section{Name: "notes", Kind: KindNotes, template: h})
	}
	facts := fileFor(all, t, "facts/"+d.Role+".md.tmpl")
	if facts == "" {
		return nil, fmt.Errorf("no facts template for role %q", d.Role)
	}
	out = append(out, Section{Name: "facts", Kind: KindFacts, template: facts})
	for _, f := range layers.Additions {
		out = append(out, Section{Name: f.Label, Kind: KindAddition, File: f})
	}
	return out, nil
}

// includedShared returns the replaceable shared texts that a template includes,
// directly or through another template.
func includedShared(tmpl *template.Template, name string) []string {
	var out []string
	var walk func(*parse.ListNode)
	walk = func(list *parse.ListNode) {
		if list == nil {
			return
		}
		for _, n := range list.Nodes {
			switch n := n.(type) {
			case *parse.IfNode:
				walk(n.List)
				walk(n.ElseList)
			case *parse.RangeNode:
				walk(n.List)
				walk(n.ElseList)
			case *parse.WithNode:
				walk(n.List)
				walk(n.ElseList)
			case *parse.TemplateNode:
				i := slices.IndexFunc(sharedTexts, func(s string) bool { return sharedTemplate(s) == n.Name })
				if i < 0 {
					walk(tmpl.Lookup(n.Name).Root)
				} else if !slices.Contains(out, sharedTexts[i]) {
					out = append(out, sharedTexts[i])
				}
			}
		}
	}
	walk(tmpl.Lookup(name).Root)
	return out
}

// withShared returns tmpl with the user's shared texts in place of mh's, where
// those can be replaced. They become string constants, so that nothing in them
// is parsed.
func withShared(tmpl *template.Template, shared map[string]*File) (*template.Template, error) {
	if len(shared) == 0 {
		return tmpl, nil
	}
	tmpl, err := tmpl.Clone() // the original is cached
	if err != nil {
		return nil, err
	}
	for _, name := range sharedTexts {
		f := shared[name]
		if f == nil {
			continue
		}
		if _, err := tmpl.New(sharedTemplate(name)).Parse("{{" + strconv.Quote(f.render()+"\n") + "}}"); err != nil {
			return nil, err
		}
	}
	return tmpl, nil
}

func (f *File) render() string { return "<!-- from " + f.Label + " -->\n" + f.Text }

// Render writes the assembled prompt for d. Unlike Sections, it goes by how the
// task's repos are delivered: one without a pull request has no use for pullRequests.
func Render(w io.Writer, d *Data) error {
	tmpl, _, err := templates(d.TaskType())
	if err != nil {
		return err
	}
	sections, err := Sections(d)
	if err != nil {
		return err
	}
	if d.Layers != nil {
		if tmpl, err = withShared(tmpl, d.Layers.Shared); err != nil {
			return err
		}
	}
	if d.Role == RoleCoordinator {
		sections = slices.Insert(sections, 0, Section{template: "shared/phase.md"})
	}
	parts := []string{fmt.Sprintf("<!-- mh role %s, mh %s -->", d.Role, d.Version)}
	for _, s := range sections {
		var b bytes.Buffer
		switch {
		case s.Kind == KindShared, s.template == pullRequests && !d.Delivers("pr"):
			continue
		case s.File != nil:
			b.WriteString(s.File.render())
		default:
			if err := tmpl.ExecuteTemplate(&b, s.template, d); err != nil {
				return err
			}
		}
		parts = append(parts, strings.TrimSpace(b.String()))
	}
	_, err = io.WriteString(w, strings.Join(parts, "\n\n")+"\n")
	return err
}
