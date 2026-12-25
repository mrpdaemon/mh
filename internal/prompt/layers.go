package prompt

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Layers are a role's customizations, read from paths.roles_dir (design M2 §7).
type Layers struct {
	Replacement *File            // <role>.md
	Sections    map[string]*File // <role>/sections/<name>.md, by section name
	Shared      map[string]*File // _all/sections/<name>.md, by shared text name
	Additions   []*File          // _all.d, then <role>.d, each in file-name order
	Problems    []Problem        // files that are ignored, and why
}

// File is a user's markdown file. Its Label, such as "roles/_all.d/house.md",
// doesn't depend on where roles_dir is.
type File struct{ Path, Label, Text string }

// Problem says why the file or folder at Path is ignored.
type Problem struct{ Path, Message string }

func (p Problem) String() string { return p.Path + " is ignored: " + p.Message }

const (
	everyRole   = "_all"
	sectionsDir = "sections"
)

// LoadLayers reads the customizations that apply to role. Problems cover only
// those, plus top-level entries that are for no role at all. A file or folder
// that exists but can't be read is an error: skipping it could silently drop a
// rule that the user relies on.
func LoadLayers(rolesDir, role string) (*Layers, error) {
	ls := &Layers{Sections: map[string]*File{}, Shared: map[string]*File{}}
	if err := ls.load(rolesDir, role); err != nil {
		return nil, fmt.Errorf("prompt customizations: %w", err)
	}
	return ls, nil
}

// HasReplacement reports whether role has a full replacement, without reading
// the other layers.
func HasReplacement(rolesDir, role string) (bool, error) {
	// As in load: a missing folder has no replacement, a broken link is an error.
	if top, err := readDir(rolesDir); err != nil || len(top) == 0 {
		return false, err
	}
	f, err := readReplacement(rolesDir, role)
	return f != nil && f.Text != "", err
}

func (ls *Layers) load(rolesDir, role string) error {
	top, err := readDir(rolesDir)
	// With no folder, the paths below could be relative to the working directory.
	if err != nil || len(top) == 0 {
		return err
	}
	for _, e := range top {
		ls.checkTopLevel(rolesDir, e.Name())
	}

	f, err := readReplacement(rolesDir, role)
	if err != nil {
		return err
	}
	if f != nil && !ls.empty(f) {
		ls.Replacement = f
	}

	err = ls.replacements(rolesDir, role, ls.Sections, func(name string) string {
		names := replaceable(role)
		switch {
		case ls.Replacement != nil:
			return fmt.Sprintf("%s replaces all of the role's sections", ls.Replacement.Label)
		case isProtected(role, name):
			return fmt.Sprintf("the %s's section %q is protected and can't be replaced; %s can add to it", role, name, label(role+".d"))
		case !slices.Contains(names, name):
			return fmt.Sprintf("the %s has no section %q; it can replace %s", role, name, strings.Join(names, ", "))
		}
		return ""
	})
	if err != nil {
		return err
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

	for _, dir := range []string{everyRole + ".d", role + ".d"} {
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

func (ls *Layers) problem(path, message string) {
	ls.Problems = append(ls.Problems, Problem{path, message})
}

func (ls *Layers) empty(f *File) bool {
	if f.Text == "" {
		ls.problem(f.Path, "it's empty")
	}
	return f.Text == ""
}

// checkTopLevel reports an entry of roles_dir that looks like a customization
// but is for no role.
func (ls *Layers) checkTopLevel(rolesDir, name string) {
	p := filepath.Join(rolesDir, name)
	fi, err := os.Stat(p)
	isDir := err == nil && fi.IsDir()
	owner, isFile := strings.CutSuffix(name, ".md")
	isFile = isFile && !isDir
	if !isFile {
		var additions bool
		if owner, additions = strings.CutSuffix(name, ".d"); !additions && !isDir {
			return
		}
	}
	switch {
	case hidden(name), slices.Contains(Roles, owner):
	case owner != everyRole:
		ls.problem(p, fmt.Sprintf("there's no role %q; use one of %s, or %s", owner, strings.Join(Roles, ", "), everyRole))
	case isFile:
		ls.problem(p, fmt.Sprintf("only a single role can be replaced; %s adds to every role", label(everyRole+".d")))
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

// readReplacement returns <role>.md, which may be empty, or nil if there's none.
func readReplacement(rolesDir, role string) (*File, error) {
	p := filepath.Join(rolesDir, role+".md")
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if fi, err := os.Stat(p); err != nil {
		return nil, err
	} else if fi.IsDir() {
		return nil, nil
	}
	return readFile(rolesDir, role+".md")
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
