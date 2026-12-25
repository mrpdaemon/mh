package prompt

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/tabwriter"
)

// WriteSections lists the parts of the prompt for d with their phases and
// source (design M2 §7.3). The coordinator's cover every phase, whatever d's is.
func WriteSections(w io.Writer, d *Data) error {
	all := *d
	if d.Role == RoleCoordinator {
		all.Phase, all.PhaseOnly = PhaseAll, false
	}
	sections, err := Sections(&all)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(name, phases, source string) {
		if d.Role == RoleCoordinator {
			name += "\t" + phases
		}
		fmt.Fprintf(tw, "%s\t%s\n", name, source)
	}
	row("SECTION", "PHASES", "SOURCE")
	for _, s := range sections {
		name := path.Base(s.Name) // additions and full replacements are named by label
		if s.Kind == KindShared {
			name = "  " + name
		}
		phases := "core"
		if s.Phases != nil {
			phases = strings.Join(s.Phases, ", ")
		}
		row(name, phases, s.source())
	}
	return tw.Flush()
}

func (s Section) source() string {
	switch {
	case s.Kind == KindAddition:
		return "added from " + tildePath(s.File.Path)
	case s.File != nil:
		return "replaced by " + tildePath(s.File.Path)
	case s.Protected:
		return "built in, protected"
	}
	return "built in"
}

// tildePath shortens the home folder to ~.
func tildePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if rest, ok := strings.CutPrefix(p, filepath.Clean(home)+"/"); ok {
		return "~/" + rest
	}
	return p
}
