package setup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// section is a part of the questions that the user can go back to.
type section struct {
	title string
	asks  func(context.Context) (bool, error) // whether it has a question
	ask   func(context.Context) error         // it proposes the earlier answers if it runs again
}

// askSections runs the sections that have a question, each below a heading. With Yes,
// it runs all of them without headings, for their defaults.
func (w *wizard) askSections(ctx context.Context, sections ...section) error {
	if w.Yes {
		for _, s := range sections {
			if err := s.ask(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	for _, s := range sections {
		asks, err := s.asks(ctx)
		if err != nil {
			return err
		}
		if asks {
			w.sections = append(w.sections, s)
		}
	}
	for i := range w.sections {
		if err := w.askSection(ctx, i); err != nil {
			return err
		}
	}
	return nil
}

func (w *wizard) askSection(ctx context.Context, i int) error {
	number := ""
	if n := len(w.sections); n > 1 {
		number = fmt.Sprintf("%d/%d  ", i+1, n)
	}
	w.printf("\n%s%s\n", number, w.sections[i].title)
	return w.sections[i].ask(ctx)
}

const writeQuestion = "Write these files?"

var errNotWritten = errors.New("nothing was written")

// finish shows the summary, asks unless w.Yes, and writes the files.
func (w *wizard) finish(ctx context.Context) error {
	paths, texts, err := w.confirmed(ctx)
	switch {
	case err != nil:
		return fmt.Errorf("%w; nothing was written", err)
	case paths == nil:
		return errNotWritten
	}
	return w.save(paths, texts)
}

// confirmed returns the files to write, or none if the user stops. After a no, the
// user can change a section, and then sees the summary again.
func (w *wizard) confirmed(ctx context.Context) (paths []string, texts map[string]string, err error) {
	for {
		paths, texts, err := w.changes(ctx)
		if err != nil {
			return nil, nil, err
		}
		w.showSummary(paths, texts)
		if w.Yes {
			return paths, texts, nil
		}
		if ok, err := w.confirm(writeQuestion, true); err != nil || ok {
			return paths, texts, err
		}
		i, err := w.chooseSection()
		if err != nil || i < 0 {
			return nil, nil, err
		}
		if err := w.askSection(ctx, i); err != nil {
			return nil, nil, err
		}
	}
}

// chooseSection returns the index of the section to change, or -1 to stop.
func (w *wizard) chooseSection() (int, error) {
	n := len(w.sections)
	if n == 0 {
		return -1, nil
	}
	numbers := "1"
	if n > 1 {
		numbers = fmt.Sprintf("1-%d", n)
	}
	chosen := -1
	err := w.ask(fmt.Sprintf("Section to change (%s), or Enter to stop without writing", numbers), "", func(answer string) error {
		if answer == "" {
			return nil
		}
		i, err := strconv.Atoi(answer)
		if err != nil || i < 1 || i > n {
			return fmt.Errorf("%q isn't the number of a section (%s)", answer, numbers)
		}
		chosen = i - 1
		return nil
	})
	return chosen, err
}

// showSummary shows the config that the files would make, and what changes in them.
func (w *wizard) showSummary(paths []string, texts map[string]string) {
	c := w.cur.Config
	w.printf("\nSummary\n\n")
	w.row("Folders", append([]string{fmt.Sprintf("code %s, tasks %s", xdg.ShortenHome(c.Paths.CodeDir), xdg.ShortenHome(c.Paths.TasksDir))},
		w.setIn("paths", "code_dir", "tasks_dir")...)...)
	w.row("Repos", cmp.Or(strings.Join(w.picked, ", "), "none to register"))

	roles, profile := w.chosen, []string{fmt.Sprintf("in the new default profile %q", w.profile)}
	if w.profile == "" {
		name, _ := w.base.DefaultProfile()
		roles = w.base.Config.Profiles[name].Roles
		profile = append([]string{fmt.Sprintf("in the default profile %q", name)}, w.setIn("roles", "profile")...)
	}
	w.row("Roles", profile...)
	w.roles.Show(roles) // at the margin, as it needs the width
	w.showRunModes(roles)

	w.row("Tracker", append(w.trackerSummary(), w.setIn(tracker, "kind", "default_team", "id_pattern", "url_template", "default_repo")...)...)
	branch := strings.NewReplacer("{task}", "<task>", "{name}", "<name>").Replace(c.Branch.StandaloneTemplate)
	w.row("Branches", append([]string{fmt.Sprintf("%s, such as %s", branch, exampleBranch(c))}, w.setIn("branch", "standalone_template")...)...)
	if c.Runner.Kind == config.RunnerTerminal {
		w.row("Runner", append([]string{"the terminal, without tmux"}, w.setIn("runner", "kind")...)...)
	}

	var files, changed []string
	for _, path := range paths {
		what := "new"
		if _, exists := w.files[path]; exists {
			what = "changed as below"
			changed = append(changed, path)
		}
		files = append(files, fmt.Sprintf("%s (%s)", xdg.ShortenHome(path), what))
	}
	w.printf("\n")
	w.row("Files", files...)
	for _, path := range changed {
		w.showChange(path, texts[path])
	}
	w.printf("\n")
}

// showRunModes names the run_as and permissions of roles, which have no column in the table.
func (w *wizard) showRunModes(roles config.RoleOverrides) {
	shown := false
	for _, role := range config.RoleNames {
		var set []string
		for _, key := range []string{"run_as", "permissions"} {
			if value := roles[role][key]; value != "" {
				set = append(set, key+" "+value)
			}
		}
		if len(set) > 0 {
			shown = true
			w.notef("%s: %s", role, strings.Join(set, ", "))
		}
	}
	if shown {
		w.printf("\n")
	}
}

// row prints lines of the summary next to a label.
func (w *wizard) row(label string, lines ...string) {
	for _, line := range lines {
		w.printf("  %-8s  %s\n", label, line)
		label = ""
	}
}

func (w *wizard) trackerSummary() []string {
	t := w.cur.Config.Tracker
	if t.Kind == none {
		return []string{none}
	}
	if t.Kind == config.TrackerGitHub {
		return []string{describeTracker(t, "")}
	}
	lines := []string{describeTracker(t, cmp.Or(w.issue, cmp.Or(t.DefaultTeam, "ABC")+"-123")), "issue IDs match " + t.IDPattern}
	if t.IDPattern == teamPattern(t.DefaultTeam) {
		lines = append(lines, "for more teams, run mh config set tracker.id_pattern <pattern>")
	}
	return lines
}

// setIn has a line for each file in config.d that sets some of a table's keys.
func (w *wizard) setIn(table string, keys ...string) []string {
	in := map[string][]string{}
	for _, key := range keys {
		if source := w.source(table, key); source != config.SourceDefault && source != w.base.ConfigFile {
			in[source] = append(in[source], table+"."+key)
		}
	}
	var lines []string
	for _, file := range slices.Sorted(maps.Keys(in)) {
		lines = append(lines, fmt.Sprintf("set in %s: %s", xdg.ShortenHome(file), strings.Join(in[file], ", ")))
	}
	return lines
}
