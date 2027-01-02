package prompt

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Layers are a role's customizations in tasks of one type, read from paths.roles_dir
// (docs/design/task-types.md §8.3).
type Layers struct {
	Replacement *File            // <type>/<role>.md, or <role>.md for a role that's the same in every type
	Sections    map[string]*File // <type>/<role>/sections/<name>.md or <role>/sections/<name>.md, by section name
	Shared      map[string]*File // _all/sections/<name>.md, by shared text name
	Additions   []*File          // _all.d, <role>.d, then <type>/<role>.d, each in file-name order
	Problems    []Problem        // files that are ignored, and why
}

// File is a user's markdown file. Its Label, such as "roles/_all.d/house.md",
// doesn't depend on where roles_dir is.
type File struct{ Path, Label, Text string }

// Problem says why the file or folder at Path is ignored.
type Problem struct{ Path, Message string }

func (p Problem) String() string { return p.Path + " is ignored: " + p.Message }

// MisplacedError is about replacements outside a type's folder, for a role whose prompt
// each type has its own of. Using them in every type would be wrong, and ignoring them
// could silently drop a rule.
type MisplacedError struct {
	Role  string
	Files []Misplaced
}

// Misplaced is a file, and where it could belong: a path in roles_dir for each type.
type Misplaced struct {
	File *File
	To   []string
}

// NotInType is what's wrong with a Misplaced file, after its name.
const NotInType = "isn't in the folder of a type of task"

func (e *MisplacedError) Error() string {
	texts := make([]string, 0, len(e.Files))
	for _, m := range e.Files {
		texts = append(texts, fmt.Sprintf("%s %s: %s", m.File.Path, NotInType, m.Fix(func(to string) string { return label(to) })))
	}
	return strings.Join(texts, "; ")
}

// Fix says where to move the file, with each place as show gives it.
func (m Misplaced) Fix(show func(to string) string) string {
	places := make([]string, 0, len(m.To))
	for _, to := range m.To {
		places = append(places, show(to))
	}
	fix := "move it to " + enumerate(places, "or")
	if len(places) > 1 {
		fix += ", or copy it to each one that should have it"
	}
	return fix
}

const (
	everyRole   = "_all"
	sectionsDir = "sections"
)

// LoadLayers reads the customizations that apply to role in tasks of type t. Problems
// cover only those, plus entries of roles_dir and of the type's folder that are for no
// role at all. A file or folder that exists but can't be read is an error: skipping it
// could silently drop a rule that the user relies on. So is a *MisplacedError.
func LoadLayers(rolesDir string, t *tasktype.Type, role string) (*Layers, error) {
	ls := &Layers{Sections: map[string]*File{}, Shared: map[string]*File{}}
	if err := ls.load(rolesDir, t, role); err != nil {
		return nil, fmt.Errorf("prompt customizations: %w", err)
	}
	return ls, nil
}

// HasReplacement reports whether role has a full replacement in tasks of type t,
// without reading the other layers. It fails if a replacement is misplaced.
func HasReplacement(rolesDir string, t *tasktype.Type, role string) (bool, error) {
	// As in load: a missing folder has no replacement, a broken link is an error.
	if top, err := readDir(rolesDir); err != nil || len(top) == 0 {
		return false, err
	}
	if err := (&Layers{}).checkMisplaced(rolesDir, role); err != nil {
		return false, err
	}
	for _, owner := range replacementOwners(t, role) {
		if f, err := readReplacement(rolesDir, owner); err != nil || f != nil && f.Text != "" {
			return err == nil, err
		}
	}
	return false, nil
}

func (ls *Layers) load(rolesDir string, t *tasktype.Type, role string) error {
	top, err := readDir(rolesDir)
	// With no folder, the paths below could be relative to the working directory.
	if err != nil || len(top) == 0 {
		return err
	}
	for _, e := range top {
		ls.checkTopLevel(rolesDir, e.Name())
	}
	own, err := readDir(filepath.Join(rolesDir, t.Name))
	if err != nil && t.HasRole(role) {
		return err
	}
	for _, e := range own {
		ls.checkTypeLevel(filepath.Join(rolesDir, t.Name), t, e.Name())
	}

	if err := ls.checkMisplaced(rolesDir, role); err != nil {
		return err
	}
	for _, owner := range replacementOwners(t, role) {
		if err := ls.replace(rolesDir, owner, t, role); err != nil {
			return err
		}
	}
	err = ls.replacements(rolesDir, everyRole, ls.Shared, func(name string) string {
		if slices.Contains(sharedTexts, name) {
			return ""
		}
		return fmt.Sprintf("there's no shared text %q; it can replace %s", name, strings.Join(sharedTexts, ", "))
	})
	if err != nil {
		return err
	}

	dirs := []string{everyRole + ".d", role + ".d"}
	if t.HasRole(role) {
		dirs = append(dirs, path.Join(t.Name, role+".d"))
	}
	for _, dir := range dirs {
		names, err := markdownFiles(filepath.Join(rolesDir, dir))
		if err != nil {
			return err
		}
		for _, n := range names {
			f, err := readFile(rolesDir, dir, n)
			if err != nil {
				return err
			}
			ls.Additions = append(ls.Additions, f)
		}
	}
	return nil
}

// replacementOwners returns the paths in roles_dir that a role's replacements can have,
// without ".md" or "/sections". A later one wins.
func replacementOwners(t *tasktype.Type, role string) []string {
	var owners []string
	if !differsByType(role) {
		owners = append(owners, role)
	}
	if t.HasRole(role) {
		owners = append(owners, path.Join(t.Name, role))
	}
	return owners
}

// differsByType reports whether a type has its own prompt for role.
func differsByType(role string) bool {
	return slices.ContainsFunc(tasktype.All(), func(t *tasktype.Type) bool {
		_, all, _ := templates(t) // Sections and Render report the error
		files := filesIn(all, t, "roles/"+role)
		return len(files) > 0 && strings.HasPrefix(files[0], typeDir(t))
	})
}

// checkMisplaced returns a *MisplacedError if there are replacements outside a type's
// folder for a role that differs by type. Empty ones are only problems, and so are sections
// that no type lets the user replace: they have no effect wherever they are.
func (ls *Layers) checkMisplaced(rolesDir, role string) error {
	if !differsByType(role) {
		return nil
	}
	e := &MisplacedError{Role: role}
	f, err := readReplacement(rolesDir, role)
	if err != nil {
		return err
	}
	if f != nil && !ls.empty(f) {
		e.Files = append(e.Files, Misplaced{f, belongs(role, "")})
	}
	sections := map[string]*File{}
	err = ls.replacements(rolesDir, role, sections, func(name string) string {
		if len(belongs(role, name)) > 0 {
			return ""
		}
		return useless(role, name)
	})
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(sections)) {
		e.Files = append(e.Files, Misplaced{sections[name], belongs(role, name)})
	}
	if len(e.Files) == 0 {
		return nil
	}
	return e
}

// belongs returns where a replacement of a role, or of its section, can be: in the folder
// of each type where it can be replaced.
func belongs(role, section string) []string {
	var places []string
	for _, t := range tasktype.All() {
		switch to := path.Join(t.Name, role); {
		case !t.HasRole(role):
		case section == "":
			places = append(places, to+".md")
		case slices.Contains(replaceable(t, role), section):
			places = append(places, path.Join(to, sectionsDir, section+".md"))
		}
	}
	return places
}

// useless says why a file outside a type's folder, for a section of role that no type lets
// the user replace, has no effect. It's the same text whatever the type of the prompt is.
func useless(role, section string) string {
	if protectedInAny(role, section) {
		return protected(role, section, role)
	}
	return fmt.Sprintf("no type of task has a section %q of the %s; replacements belong in %s/",
		section, role, label("<type>", role, sectionsDir))
}

func protectedInAny(role, section string) bool {
	return slices.ContainsFunc(tasktype.All(), func(t *tasktype.Type) bool { return isProtected(t, role, section) })
}

// protected says that owner's file can't replace a section of role.
func protected(role, section, owner string) string {
	return fmt.Sprintf("the %s's section %q is protected and can't be replaced; %s can add to it", role, section, label(owner+".d"))
}

// replace reads owner's replacements of role's sections, over those that are there.
func (ls *Layers) replace(rolesDir, owner string, t *tasktype.Type, role string) error {
	f, err := readReplacement(rolesDir, owner)
	if err != nil {
		return err
	}
	if f != nil && !ls.empty(f) {
		ls.Replacement = f
		clear(ls.Sections)
	}
	return ls.replacements(rolesDir, owner, ls.Sections, func(name string) string {
		names := replaceable(t, role)
		switch {
		case ls.Replacement != nil:
			return fmt.Sprintf("%s replaces all of the role's sections", ls.Replacement.Label)
		// Outside a type's folder, the text is the same whatever the type of the prompt is.
		case isProtected(t, role, name), owner == role && protectedInAny(role, name):
			return protected(role, name, owner)
		case !slices.Contains(names, name):
			return fmt.Sprintf("the %s has no section %q; it can replace %s", role, name, strings.Join(names, ", "))
		}
		return ""
	})
}

func (ls *Layers) problem(path, message string) {
	ls.Problems = append(ls.Problems, Problem{path, message})
}

func (ls *Layers) empty(f *File) bool {
	if f.Text == "" {
		ls.problem(f.Path, "it's empty")
	}
	return f.Text == ""
}

// customized returns whose customization an entry of a folder looks like, and whether
// it's a <owner>.md file or an <owner> folder rather than <owner>.d. owner is "" if it's none.
func customized(dir, name string) (owner string, isFile, isFolder bool) {
	fi, err := os.Stat(filepath.Join(dir, name))
	isDir := err == nil && fi.IsDir()
	if owner, ok := strings.CutSuffix(name, ".md"); ok && !isDir {
		return owner, true, false
	}
	if owner, ok := strings.CutSuffix(name, ".d"); ok {
		return owner, false, false
	}
	if isDir {
		return name, false, true
	}
	return "", false, false
}

// checkTopLevel reports an entry of roles_dir that looks like a customization
// but is for no role and no type.
func (ls *Layers) checkTopLevel(rolesDir, name string) {
	owner, isFile, isFolder := customized(rolesDir, name)
	p := filepath.Join(rolesDir, name)
	switch types := tasktype.Names(); {
	case owner == "", hidden(name), slices.Contains(Roles, owner), isFolder && slices.Contains(types, name):
	case owner == everyRole:
		if isFile {
			ls.problem(p, fmt.Sprintf("only a single role can be replaced; %s adds to every role", label(everyRole+".d")))
		}
	case isFolder:
		ls.problem(p, fmt.Sprintf("there's no role or type of task %q; use one of the roles %s, one of the types %s, or %s",
			owner, strings.Join(Roles, ", "), strings.Join(types, ", "), everyRole))
	default:
		ls.problem(p, fmt.Sprintf("there's no role %q; use one of %s, or %s", owner, strings.Join(Roles, ", "), everyRole))
	}
}

// checkTypeLevel reports an entry of the type's folder that looks like a customization
// but is for none of the type's roles.
func (ls *Layers) checkTypeLevel(dir string, t *tasktype.Type, name string) {
	if owner, _, _ := customized(dir, name); owner != "" && !hidden(name) && !t.HasRole(owner) {
		ls.problem(filepath.Join(dir, name), fmt.Sprintf("the type %s has no role %q; use one of %s", t.Name, owner, strings.Join(t.Roles, ", ")))
	}
}

// replacements reads <owner>/sections/ into dst, except for the files that
// ignored gives a reason for.
func (ls *Layers) replacements(rolesDir, owner string, dst map[string]*File, ignored func(name string) string) error {
	// On its own, since a broken <owner> link would make sections/ look missing.
	if _, err := readDir(filepath.Join(rolesDir, owner)); err != nil {
		return err
	}
	dir := filepath.Join(rolesDir, owner, sectionsDir)
	files, err := markdownFiles(dir)
	if err != nil {
		return err
	}
	for _, n := range files {
		name := strings.TrimSuffix(n, ".md")
		if reason := ignored(name); reason != "" {
			ls.problem(filepath.Join(dir, n), reason)
			continue
		}
		f, err := readFile(rolesDir, owner, sectionsDir, n)
		if err != nil {
			return err
		}
		if !ls.empty(f) {
			dst[name] = f
		}
	}
	return nil
}

// readReplacement returns <owner>.md, which may be empty, or nil if there's none.
func readReplacement(rolesDir, owner string) (*File, error) {
	p := filepath.Join(rolesDir, owner+".md")
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if fi, err := os.Stat(p); err != nil {
		return nil, err
	} else if fi.IsDir() {
		return nil, nil
	}
	return readFile(rolesDir, owner+".md")
}

func readFile(rolesDir string, elem ...string) (*File, error) {
	p := filepath.Join(rolesDir, filepath.Join(elem...))
	// Reading a named pipe would hang.
	if fi, err := os.Stat(p); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a regular file", p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return &File{Path: p, Label: label(elem...), Text: strings.TrimSpace(string(b))}, nil
}

func label(elem ...string) string { return path.Join("roles", path.Join(elem...)) }

// markdownFiles returns the names of the *.md files in dir, sorted. Hidden
// files and folders don't count.
func markdownFiles(dir string) ([]string, error) {
	entries, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if hidden(e.Name()) || filepath.Ext(e.Name()) != ".md" {
			continue
		}
		fi, err := os.Stat(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// readDir is os.ReadDir, but a missing folder is empty. A broken link isn't missing.
func readDir(dir string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if _, lerr := os.Lstat(dir); errors.Is(lerr, fs.ErrNotExist) {
			return nil, nil
		}
	}
	return entries, err
}

func hidden(name string) bool { return strings.HasPrefix(name, ".") }
