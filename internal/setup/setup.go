// Package setup implements the mh init wizard (M2 design §10.3), and the questions of
// mh profile new.
package setup

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// Options are the inputs to Run.
type Options struct {
	Yes         bool // take the defaults without asking, and register no repos
	WithoutTmux bool // go on if tmux isn't installed, which Yes alone doesn't
	In          io.Reader
	Out         io.Writer
	Width       int // of the terminal, to fit the table of the roles to; 0 if unknown
	LookPath    func(string) (string, error)
}

const (
	none = "none" // the answer that skips an optional question

	header = "# Written by mh init. mh config edit opens this file, and mh config show prints every key.\n"
)

// setting is one key of the new config.toml.
type setting struct{ table, key, value string }

type wizard struct {
	Prompter
	withoutTmux bool
	lookPath    func(string) (string, error)

	base     *config.Loaded    // the config files as they are
	files    map[string]string // their texts, by path
	firstRun bool              // there's no config.toml yet
	oldRepos string            // the text of repos.toml

	// The answers so far, and the config they make without the profile.
	settings []setting
	repos    string   // the new text of repos.toml
	picked   []string // the repos that it registers
	issue    string   // the ID of the issue whose URL gave the tracker
	cur      *config.Loaded

	sections []section // the ones with questions

	roles   *Roles
	profile string               // the default profile to write; empty if there is one
	chosen  config.RoleOverrides // what goes into it
}

// Run asks for the main settings, the roles of the default profile and the repos
// to register, shows a summary with the files it would write, and writes them. With an
// existing config.toml it only asks for the repos, and for the roles if there's no
// default profile. MH_SET doesn't affect it.
func Run(ctx context.Context, o Options) error {
	base, err := loadFiles(ctx, nil)
	if base != nil {
		for _, w := range base.Warnings {
			fmt.Fprintf(o.Out, "warning: %s\n", w)
		}
	}
	if config.CutShort(err) {
		return fmt.Errorf("the config files weren't fully checked (nothing was written):\n%w", err)
	}
	if err != nil {
		return fmt.Errorf("the config files have errors; fix them first (nothing was written):\n%w", err)
	}
	exists, err := configExists(base.ConfigFile)
	if err != nil {
		return err
	}
	files, err := readFiles(base)
	if err != nil {
		return err
	}
	repos := files[base.ReposFile]
	w := &wizard{
		Prompter:    Prompter{In: bufio.NewReader(o.In), Out: o.Out, Yes: o.Yes},
		withoutTmux: o.WithoutTmux, lookPath: o.LookPath,
		base: base, files: files, firstRun: !exists,
		oldRepos: repos, repos: repos, cur: base,
	}
	w.roles = &Roles{Prompter: w.Prompter, LookPath: o.LookPath, Loaded: base, Width: o.Width, Check: w.check, Existing: w.existing}
	if exists {
		return w.addMissing(ctx)
	}
	return w.setUp(ctx)
}

func (w *wizard) setUp(ctx context.Context) error {
	if !w.Yes {
		w.printf("This sets up mh. Enter takes what's proposed; nothing is written until you confirm at the end.\n")
	}
	err := w.checkTmux(ctx)
	if err == nil {
		err = w.findHarnesses(ctx)
	}
	if err == nil {
		err = w.askSections(ctx,
			section{"Folders and repos", w.asksFolders, w.askFolders},
			section{"What each role runs on", w.asksRoles, w.askRoles},
			section{"Issue tracker", w.asksTracker, w.askTracker},
			section{"Branch names", w.asksBranch, w.askBranch},
		)
	}
	if err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	if err := w.finish(ctx); err != nil {
		return err
	}
	w.printf("\nNext:\n")
	coordinator := coordinatorOf(w.chosen)
	if w.profile == "" {
		coordinator = w.cur.Config.Roles.Coordinator.Harness
	}
	if coordinator == config.HarnessClaudeCode {
		w.printf("  mh install claude-code\n")
	}
	if len(w.cur.Config.Repos) == 0 {
		w.printf("  mh repo add <path|url>\n")
	}
	w.printf("  mh task new <name>\n")
	return nil
}

// addMissing is all that's left to do when there's a config.toml.
func (w *wizard) addMissing(ctx context.Context) error {
	repos := section{"Repos", w.asksRepos, w.askRepos}
	name, _ := w.base.DefaultProfile()
	if name != "" {
		return w.addRepos(ctx, repos)
	}
	w.printf("%s already exists, but the config names no default profile, which says what each role runs on.\n", w.base.ConfigFile)
	if w.Yes {
		w.printf("\n")
	} else {
		w.printf("This adds one, then registers repos. For the rest, run mh config edit.\n")
	}
	err := w.findHarnesses(ctx)
	if err == nil {
		err = w.askSections(ctx, section{"What each role runs on", w.asksRoles, w.askRoles}, repos)
	}
	if err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	return w.finish(ctx)
}

// addRepos is addMissing for a config that has a default profile. It needs no summary.
func (w *wizard) addRepos(ctx context.Context, repos section) error {
	if w.Yes {
		w.printf("%s already exists, so nothing was changed; to change it, run mh config edit\n", w.base.ConfigFile)
		return nil
	}
	w.printf("%s already exists, so this only registers repos. For the rest, run mh config edit.\n", w.base.ConfigFile)
	if err := w.askSections(ctx, repos); err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	if w.repos == w.oldRepos {
		w.printf("Nothing to write.\n")
		return nil
	}
	w.showChange(w.base.ReposFile, w.repos)
	w.printf("\n")
	ok, err := w.confirm(writeQuestion, true)
	if err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	if !ok {
		return errNotWritten
	}
	return w.save([]string{w.base.ReposFile}, map[string]string{w.base.ReposFile: w.repos})
}

// checkTmux asks before it sets up mh without tmux. Only a yes or --without-tmux will do.
func (w *wizard) checkTmux(ctx context.Context) error {
	if w.onPath("tmux") {
		if w.withoutTmux {
			w.notef("tmux is installed, so --without-tmux changes nothing")
		}
		return nil
	}
	if w.noteElsewhere("runner", "kind", w.base.Config.Runner.Kind) {
		return nil
	}
	if !w.Yes {
		w.printf("\n")
	}
	w.printf(`Warning: tmux isn't installed. Without it, mh is a degraded experience: tasks
have no windows of their own to return to, and mh up can't bring them back after
a reboot. Please install tmux first, then run mh init again.

`)
	ok := w.withoutTmux
	if !ok && w.Yes {
		return errors.New("tmux isn't installed, and --yes doesn't confirm going without it: install tmux and run mh init again, or add --without-tmux")
	}
	if !ok {
		var err error
		if ok, err = w.confirm("Set up mh without tmux?", false); err != nil && !errors.Is(err, errInputEnded) {
			return err
		}
	}
	if !ok {
		return errors.New("install tmux, then run mh init again")
	}
	return w.set(ctx, setting{"runner", "kind", config.RunnerTerminal})
}

func (w *wizard) asksFolders(ctx context.Context) (bool, error) {
	if !w.elsewhere("paths", "code_dir") || !w.elsewhere("paths", "tasks_dir") {
		return true, nil
	}
	return w.asksRepos(ctx)
}

func (w *wizard) askFolders(ctx context.Context) error {
	if err := w.askPaths(ctx); err != nil {
		return err
	}
	return w.askRepos(ctx)
}

func (w *wizard) askPaths(ctx context.Context) error {
	for _, p := range []struct {
		question, key string
		dir           func() string
	}{
		{"Code folder", "code_dir", func() string { return w.cur.Config.Paths.CodeDir }},
		{"Tasks folder", "tasks_dir", func() string { return w.cur.Config.Paths.TasksDir }},
	} {
		if !w.noteElsewhere("paths", p.key, xdg.ShortenHome(p.dir())) {
			current := config.Default("paths", p.key)
			if i := slices.IndexFunc(w.settings, func(s setting) bool { return s.table == "paths" && s.key == p.key }); i >= 0 {
				current = w.settings[i].value
			}
			// It's shown as the folder that it stands for, and written with its variables.
			err := w.ask(fmt.Sprintf("%s [%s]", p.question, xdg.ShortenHome(p.dir())), "", func(answer string) error {
				if err := w.set(ctx, setting{"paths", p.key, cmp.Or(answer, current)}); err != nil {
					return err
				}
				if fi, err := os.Stat(p.dir()); err == nil && !fi.IsDir() {
					return fmt.Errorf("%s isn't a folder", p.dir())
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		if _, err := os.Stat(p.dir()); errors.Is(err, fs.ErrNotExist) {
			w.notef("%s doesn't exist yet; mh creates it when it needs it", p.dir())
		}
	}
	return nil
}

func (w *wizard) asksRepos(ctx context.Context) (bool, error) {
	found, err := w.findRepos(ctx, false)
	return len(found) > 0, err
}

// findRepos returns the repos in the code folder that can be registered. It says so if
// there are none, and why it leaves some out, unless askRepos is still to say that.
func (w *wizard) findRepos(ctx context.Context, asking bool) ([]repo.Found, error) {
	l, err := w.load(ctx, w.settings, w.oldRepos) // without the ones picked before
	if err != nil {
		return nil, err
	}
	paths := l.Config.Paths
	all, err := repo.Discover(ctx, l.Config, paths.CodeDir, paths.TasksDir)
	if err != nil {
		return nil, err
	}
	var found []repo.Found
	var notes []string
	for _, f := range all {
		if err := l.CheckNewRepoName(f.Name); err != nil {
			notes = append(notes, fmt.Sprintf("left out %s: %v. mh repo add --name registers it under another name", f.Path, err))
			continue
		}
		found = append(found, f)
	}
	if asking || len(found) == 0 {
		for _, note := range notes {
			w.notef("%s", note)
		}
	}
	if len(found) == 0 {
		w.printf("No unregistered repos in %s.\n", paths.CodeDir)
	}
	return found, nil
}

func (w *wizard) askRepos(ctx context.Context) error {
	if w.Yes {
		return nil
	}
	found, err := w.findRepos(ctx, true)
	if err != nil {
		return err
	}
	var names, lines []string
	for _, f := range found {
		names = append(names, f.Name)
		lines = append(lines, fmt.Sprintf("%s (%s, delivery %s)", f.Name, f.Kind, f.Delivery))
	}
	question, def := "Numbers or names to register, or all", none
	// The code folder may be another one than before.
	if again := slices.DeleteFunc(slices.Clone(w.picked), func(name string) bool { return !slices.Contains(names, name) }); len(again) > 0 {
		question, def = "Numbers or names to register, all, or none", strings.Join(again, ", ")
	}
	register := func(chosen []repo.Found) error {
		text := w.oldRepos
		var picked []string
		for _, f := range chosen {
			text = config.AppendRepo(text, config.RepoEntry{Name: f.Name, Kind: f.Kind})
			picked = append(picked, f.Name)
		}
		if err := w.apply(ctx, w.settings, text); err != nil {
			return err
		}
		w.picked = picked
		return nil
	}
	if len(found) == 0 {
		return register(nil)
	}
	w.menu("Repos in "+w.cur.Config.Paths.CodeDir, lines)
	return w.ask(question, def, func(answer string) error {
		chosen, err := pickRepos(found, names, answer)
		if err != nil {
			return err
		}
		return register(chosen)
	})
}

func pickRepos(found []repo.Found, names []string, answer string) ([]repo.Found, error) {
	switch answer {
	case none:
		return nil, nil
	case "all":
		return found, nil
	}
	var chosen []repo.Found
	for _, item := range strings.FieldsFunc(answer, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		i, err := pick(names, item)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(chosen, found[i]) {
			chosen = append(chosen, found[i])
		}
	}
	return chosen, nil
}

func (w *wizard) asksBranch(context.Context) (bool, error) {
	return !w.elsewhere("branch", "standalone_template"), nil
}

func (w *wizard) askBranch(ctx context.Context) error {
	const table, key = "branch", "standalone_template"
	if w.Yes {
		if w.noteElsewhere(table, key, "") {
			return nil
		}
		return w.set(ctx, setting{table, key, config.Default(table, key)})
	}
	w.printf("A task's branch is named after the task, such as %s. With a prefix it's <prefix>/%s.\n", exampleTask, exampleTask)
	question, answered := "Prefix, or Enter for none", w.answered(table)
	if answered {
		question = "Prefix, none for no prefix, or Enter for " + strings.TrimSuffix(w.cur.Config.Branch.StandaloneTemplate, "/{task}")
	}
	return w.ask(question, "", func(answer string) error {
		switch {
		case answer == "" || answer == none && !answered:
			return nil
		case answer == none:
			w.notef("→ branches like %s", exampleTask)
			return w.drop(ctx, table)
		}
		template := strings.TrimSuffix(answer, "/") + "/{task}"
		example := exampleBranch(&config.Config{Branch: config.Branch{StandaloneTemplate: template}})
		if err := gitx.CheckRefFormatBranch(ctx, os.TempDir(), example); err != nil { // it doesn't need a repo
			return fmt.Errorf("git doesn't allow a branch named %q; try a prefix of letters, digits and dashes", example)
		}
		if err := w.set(ctx, setting{table, key, template}); err != nil {
			return err
		}
		w.notef("→ branches like %s", example)
		return nil
	})
}

const exampleTask = "fix-login"

// exampleBranch returns the branch that c gives a task.
func exampleBranch(c *config.Config) string {
	return task.BranchName(c, "", &task.File{Name: exampleTask, FullName: exampleTask})
}

// set adds settings to the answers, all or none, if the resulting config is valid.
func (w *wizard) set(ctx context.Context, added ...setting) error {
	settings := slices.DeleteFunc(slices.Clone(w.settings), func(old setting) bool {
		return slices.ContainsFunc(added, func(s setting) bool { return s.table == old.table && s.key == old.key })
	})
	return w.apply(ctx, append(settings, added...), w.repos)
}

// answered reports whether the answers so far set any key of a table.
func (w *wizard) answered(table string) bool {
	return slices.ContainsFunc(w.settings, func(s setting) bool { return s.table == table })
}

// drop removes a table's settings from the answers.
func (w *wizard) drop(ctx context.Context, table string) error {
	return w.apply(ctx, slices.DeleteFunc(slices.Clone(w.settings), func(s setting) bool { return s.table == table }), w.repos)
}

// apply makes settings and repos the answers so far if the config they make is valid.
func (w *wizard) apply(ctx context.Context, settings []setting, repos string) error {
	l, err := w.load(ctx, settings, repos)
	if err != nil {
		return err
	}
	w.settings, w.repos, w.cur = settings, repos, l
	return nil
}

// load returns the config that settings and repos would make, without the new profile.
func (w *wizard) load(ctx context.Context, settings []setting, repos string) (*config.Loaded, error) {
	return loadFiles(ctx, w.replace(settings, repos))
}

// loadFiles loads the config files, with other texts for some. If they name no
// default profile, it leaves out what's wrong with the roles, since the wizard
// asks again for what doesn't work. It has no questions for unasked, though.
func loadFiles(ctx context.Context, replace map[string]string) (*config.Loaded, error) {
	l, err := config.Load(ctx, config.Options{AllowMissing: true, AllowNoProfile: true, FilesOnly: true, Replace: replace})
	if l == nil || l.Config.Roles.Profile != "" {
		return l, err
	}
	unasked := []string{"run_as", "permissions", "timeout"}
	return l, dropErrors(err, func(ke *config.KeyError) bool {
		key := ke.Key[strings.LastIndex(ke.Key, ".")+1:]
		return (ke.Role != "" || ke.ProfileRole != "") && !slices.Contains(unasked, key)
	})
}

// dropErrors returns the errors that err joins, without the KeyErrors that drop picks.
func dropErrors(err error, drop func(*config.KeyError) bool) error {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return err
	}
	return errors.Join(slices.DeleteFunc(slices.Clone(joined.Unwrap()), func(err error) bool {
		var ke *config.KeyError
		return errors.As(err, &ke) && drop(ke)
	})...)
}

// replace returns the texts of the files that settings and repos change.
func (w *wizard) replace(settings []setting, repos string) map[string]string {
	texts := map[string]string{}
	if w.firstRun {
		texts[w.base.ConfigFile] = render(settings)
	}
	if repos != w.oldRepos {
		texts[w.base.ReposFile] = repos
	}
	return texts
}

// source returns the file in config.d that sets a key, or config.SourceDefault.
func (w *wizard) source(table, key string) string {
	if s := w.base.Sources[table+"."+key]; s != "" {
		return s
	}
	return config.SourceDefault
}

// elsewhere reports whether a file in config.d sets the key. That file would override
// config.toml, so there's no point in asking.
func (w *wizard) elsewhere(table, key string) bool {
	return w.source(table, key) != config.SourceDefault
}

// noteElsewhere is elsewhere, and tells the user in place of the question.
func (w *wizard) noteElsewhere(table, key, value string) bool {
	if !w.elsewhere(table, key) {
		return false
	}
	note := fmt.Sprintf("%s.%s is already set in %s", table, key, w.source(table, key))
	if !w.Yes {
		note += ": " + value
	}
	w.notef("%s", note)
	return true
}

func (w *wizard) onPath(command string) bool {
	_, err := w.lookPath(command)
	return err == nil
}

// render writes settings as TOML, in the order of the questions, also if one of them
// was answered again.
func render(settings []setting) string {
	tables := []string{"runner", "paths", tracker, "branch"}
	settings = slices.Clone(settings)
	slices.SortStableFunc(settings, func(a, b setting) int {
		return cmp.Compare(slices.Index(tables, a.table), slices.Index(tables, b.table))
	})
	var b strings.Builder
	b.WriteString(header)
	table := ""
	for _, s := range settings {
		if s.table != table {
			table = s.table
			fmt.Fprintf(&b, "\n[%s]\n", table)
		}
		fmt.Fprintf(&b, "%s = %s\n", s.key, config.Value{Value: s.value}.TOML())
	}
	return b.String()
}

func configExists(path string) (bool, error) {
	if _, err := os.Stat(path); err == nil {
		return true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if _, err := os.Lstat(path); err == nil {
		return false, fmt.Errorf("%s is a symlink to a missing file; nothing was written", path)
	}
	return false, nil
}
