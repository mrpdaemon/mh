// Package setup implements the mh init wizard (M2 design §10.3).
package setup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/repo"
)

// Options are the inputs to Run.
type Options struct {
	Yes         bool // take the defaults without asking, and register no repos
	WithoutTmux bool // go on if tmux isn't installed, which Yes alone doesn't
	In          io.Reader
	Out         io.Writer
	LookPath    func(string) (string, error)
}

const (
	none   = "none" // the answer that skips an optional question
	linear = "linear"

	header = "# Written by mh init. mh config edit opens this file, and mh config show prints every key.\n"
)

var errInputEnded = errors.New("the input ended before the last answer")

// setting is one key of the new config.toml.
type setting struct{ table, key, value string }

type wizard struct {
	Options
	in       *bufio.Reader
	base     *config.Loaded // the config files as they are
	firstRun bool           // there's no config.toml yet
	oldRepos string         // the text of repos.toml

	// The answers so far, and the config they make.
	settings []setting
	repos    string // the new text of repos.toml
	cur      *config.Loaded
}

// Run asks for the main settings and the repos to register, shows the files it
// would write, and writes them. With an existing config.toml it only registers
// repos. MH_SET doesn't affect it.
func Run(ctx context.Context, o Options) error {
	base, err := config.Load(ctx, config.Options{AllowMissing: true, FilesOnly: true})
	if base != nil {
		for _, w := range base.Warnings {
			fmt.Fprintf(o.Out, "warning: %s\n", w)
		}
	}
	if err != nil {
		return fmt.Errorf("the config files have errors; fix them first (nothing was written):\n%w", err)
	}
	exists, err := configExists(base.ConfigFile)
	if err != nil {
		return err
	}
	repos, err := readRepos(base.ReposFile)
	if err != nil {
		return err
	}
	w := &wizard{
		Options: o, in: bufio.NewReader(o.In), base: base, firstRun: !exists,
		oldRepos: repos, repos: repos, cur: base,
	}
	if exists {
		return w.registerRepos(ctx)
	}
	return w.setUp(ctx)
}

func (w *wizard) setUp(ctx context.Context) error {
	if !w.Yes {
		w.printf("This sets up mh. Enter takes the default in brackets; nothing is written until the end.\n\n")
	}
	for _, step := range []func(context.Context) error{
		w.checkTmux, w.askPaths, w.askRepos, w.askRoles, w.askTracker, w.askBranch,
	} {
		if err := step(ctx); err != nil {
			return fmt.Errorf("%w; nothing was written", err)
		}
	}
	if err := w.write(); err != nil {
		return err
	}
	w.printf("\nNext:\n")
	if w.cur.Config.Roles.Coordinator.Harness == config.HarnessClaudeCode {
		w.printf("  mh install claude-code\n")
	}
	if len(w.cur.Config.Repos) == 0 {
		w.printf("  mh repo add <path|url>\n")
	}
	w.printf("  mh task new <name>\n")
	return nil
}

// registerRepos is all that's left to do when there's a config.toml.
func (w *wizard) registerRepos(ctx context.Context) error {
	if w.Yes {
		w.printf("%s already exists, so nothing was changed; to change it, run mh config edit\n", w.base.ConfigFile)
		return nil
	}
	w.printf("%s already exists, so this only registers repos. For the rest, run mh config edit.\n\n", w.base.ConfigFile)
	if err := w.askRepos(ctx); err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	if w.repos == w.oldRepos {
		w.printf("Nothing to write.\n")
		return nil
	}
	return w.write()
}

// checkTmux asks before it sets up mh without tmux. Only a yes or WithoutTmux will do.
func (w *wizard) checkTmux(ctx context.Context) error {
	if w.onPath("tmux") {
		if w.WithoutTmux {
			w.notef("tmux is installed, so --without-tmux changes nothing")
		}
		return nil
	}
	if w.setElsewhere("runner", "kind") {
		return nil
	}
	w.printf(`Warning: tmux isn't installed. Without it, mh is a degraded experience: tasks
have no windows of their own to return to, and mh up can't bring them back after
a reboot. Please install tmux first, then run mh init again.

`)
	ok := w.WithoutTmux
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

func (w *wizard) askPaths(ctx context.Context) error {
	for _, p := range []struct {
		question, key string
		dir           func() string
	}{
		{"Code folder", "code_dir", func() string { return w.cur.Config.Paths.CodeDir }},
		{"Tasks folder", "tasks_dir", func() string { return w.cur.Config.Paths.TasksDir }},
	} {
		if !w.setElsewhere("paths", p.key) {
			err := w.ask(p.question, config.Default("paths", p.key), func(answer string) error {
				if err := w.set(ctx, setting{"paths", p.key, answer}); err != nil {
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

func (w *wizard) askRepos(ctx context.Context) error {
	if w.Yes {
		return nil
	}
	paths := w.cur.Config.Paths
	all, err := repo.Discover(ctx, w.cur.Config, paths.CodeDir, paths.TasksDir)
	if err != nil {
		return err
	}
	var found []repo.Found
	var names, lines []string
	for _, f := range all {
		if err := w.cur.CheckNewRepoName(f.Name); err != nil {
			w.notef("left out %s: %v. mh repo add --name registers it under another name", f.Path, err)
			continue
		}
		found = append(found, f)
		names = append(names, f.Name)
		lines = append(lines, fmt.Sprintf("%s (%s, delivery %s)", f.Name, f.Kind, f.Delivery))
	}
	if len(found) == 0 {
		w.printf("No unregistered repos in %s.\n", paths.CodeDir)
		return nil
	}
	w.menu("Repos in "+paths.CodeDir, lines)
	return w.ask("Numbers or names to register, or all", none, func(answer string) error {
		chosen, err := pickRepos(found, names, answer)
		if err != nil {
			return err
		}
		text := w.oldRepos
		for _, f := range chosen {
			text = config.AppendRepo(text, config.RepoEntry{Name: f.Name, Kind: f.Kind})
		}
		return w.apply(ctx, w.settings, text)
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

// askRoles asks for the roles' harnesses, unless a file in config.d names a
// default profile. Then only profiles can set them.
func (w *wizard) askRoles(ctx context.Context) error {
	if name, _ := w.base.DefaultProfile(); name != "" {
		w.notef("the default profile %q decides the roles' harnesses (roles.profile in %s)", name, w.source("roles", "profile"))
		return nil
	}
	for _, ask := range []func(context.Context) error{w.askCoordinator, w.askBuilder, w.askExplorer, w.askReviewer} {
		if err := ask(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (w *wizard) askCoordinator(ctx context.Context) error {
	const table = "roles.coordinator"
	if w.setElsewhere(table, "harness") {
		return nil
	}
	var names, commands []string
	for _, name := range config.InteractiveHarnesses() {
		command := config.InteractiveCommand(name)
		commands = append(commands, command)
		if w.onPath(command) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		w.notef("none of the harnesses that can run the coordinator is on PATH (%s)", strings.Join(commands, ", "))
		names = config.InteractiveHarnesses()
	}
	names = slices.DeleteFunc(names, func(name string) bool {
		_, err := w.withHarness(ctx, "coordinator", name)
		if err != nil {
			w.notef("left out %s: %v", name, err)
		}
		return err != nil
	})
	use := func(name string) error { return w.set(ctx, setting{table, "harness", name}) }
	builtIn := w.base.Config.Roles.Coordinator.Harness // which fits, since the config loaded with it
	if len(names) == 0 {
		w.notef("none of the harnesses on PATH that can run the coordinator fits the config files; it stays %s, which isn't on PATH", builtIn)
		return use(builtIn)
	}
	def := builtIn
	if !slices.Contains(names, builtIn) {
		// pi never asks before it acts, and fx is experimental as a coordinator, so each takes a choice of the user's.
		chosen := []string{config.HarnessPi, config.HarnessFx}
		if i := slices.IndexFunc(names, func(name string) bool { return !slices.Contains(chosen, name) }); i >= 0 {
			def = names[i]
		} else {
			never := "it's"
			if len(names) > 1 {
				never = "they're"
			}
			w.notef("of the harnesses on PATH, only %s can run the coordinator, and %s never the default; that stays %s, which isn't on PATH", strings.Join(names, " and "), never, builtIn)
			names = append(names, builtIn)
			slices.Sort(names)
		}
	}
	lines := slices.Clone(names)
	if i := slices.Index(names, config.HarnessFx); i >= 0 {
		lines[i] += " (experimental)"
	}
	return w.chooseFrom("Coordinator's harness", lines, names, def, use)
}

func (w *wizard) askBuilder(ctx context.Context) error {
	return w.askSubagentRole(ctx, "builder", "Builder's harness")
}

func (w *wizard) askExplorer(ctx context.Context) error {
	return w.askSubagentRole(ctx, "explorer", "Explorer's harness")
}

// askSubagentRole asks for the harness of a role that follows the coordinator's
// by default, if it can run in another one.
func (w *wizard) askSubagentRole(ctx context.Context, role, title string) error {
	table := "roles." + role
	if w.setElsewhere(table, "harness") {
		return nil
	}
	coordinator := w.cur.Config.Roles.Coordinator.Harness
	names := []string{coordinator}
	for _, name := range w.headlessOnPath() {
		if name == coordinator {
			continue
		}
		if _, err := w.withHarness(ctx, role, name); err == nil {
			names = append(names, name)
		}
	}
	if len(names) == 1 {
		return nil
	}
	slices.Sort(names)
	return w.choose(title, names, coordinator, func(name string) error {
		if name == coordinator {
			return nil // without a harness of its own, the role keeps following the coordinator's
		}
		return w.set(ctx, setting{table, "harness", name})
	})
}

// withHarness returns the config that the answers so far and a role's harness would make.
func (w *wizard) withHarness(ctx context.Context, role, harness string) (*config.Loaded, error) {
	return w.load(ctx, append(slices.Clone(w.settings), setting{"roles." + role, "harness", harness}), w.repos)
}

// headlessOnPath returns the headless harnesses whose command is on PATH, sorted.
func (w *wizard) headlessOnPath() []string {
	var names []string
	for name, h := range w.cur.Config.Harnesses {
		// A command that starts with a placeholder, as the fake harness's, isn't an agent CLI.
		if h.IsHeadless() && !strings.HasPrefix(h.Headless.Argv[0], "{") && w.onPath(h.Headless.Argv[0]) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (w *wizard) askReviewer(ctx context.Context) error {
	const table = "roles.reviewer"
	if w.setElsewhere(table, "harness") {
		return nil
	}
	roles := w.cur.Config.Roles
	coordinator := roles.Coordinator.Harness
	names := slices.DeleteFunc(w.headlessOnPath(), func(name string) bool {
		_, err := w.withHarness(ctx, "reviewer", name)
		return err != nil
	})
	use := func(name string) error { return w.set(ctx, setting{table, "harness", name}) }
	var err error
	if len(names) == 0 {
		w.notef("no harness that can run the reviewer is on PATH; it stays %s", roles.Reviewer.Harness)
		err = use(roles.Reviewer.Harness)
	} else {
		var def string
		names, def = w.reviewerDefault(names, coordinator, roles.Reviewer.Harness)
		err = w.choose("Reviewer's harness", names, def, use)
	}
	if err != nil {
		return err
	}
	reviewer := w.cur.Config.Roles.Reviewer.Harness
	if reviewer == coordinator {
		w.notef("the coordinator runs in %s too, so reviews won't be independent", coordinator)
	}
	process := w.cur.RunMode("reviewer").As == config.RunProcess // a subagent's definition denies the tools
	if h := w.cur.Config.Harnesses[reviewer]; process && h.IsHeadless() && !slices.Contains(h.Headless.Argv, "@"+config.ArgReadOnly) {
		w.notef("mh has no read-only arguments for %s, so reviews being read-only rests on the reviewer's prompt and on mh's check of the worktrees", reviewer)
	}
	return nil
}

// reviewerDefault picks the default among names: another harness than the
// coordinator's, for independent reviews, but only if it offers the reviewer's
// usual permissions. Otherwise it's the coordinator's, or else the current one,
// which it adds to names.
func (w *wizard) reviewerDefault(names []string, coordinator, current string) (choices []string, def string) {
	usual := config.UsualPermissions("reviewer")
	for _, name := range names {
		if name != coordinator && w.cur.Config.Harnesses[name].Headless.Offers(usual) {
			return names, name
		}
	}
	if slices.Contains(names, coordinator) {
		return names, coordinator
	}
	if !slices.Contains(names, current) {
		w.notef("no harness on PATH can run the reviewer with %s permissions; the default stays %s, which isn't on PATH", usual, current)
		names = append(names, current)
		slices.Sort(names)
	}
	return names, current
}

var teamKey = regexp.MustCompile(`^[A-Z][A-Z0-9]*$`)

func (w *wizard) askTracker(ctx context.Context) error {
	const table = "tracker"
	if !w.setElsewhere(table, "kind") {
		err := w.choose("Issue tracker", []string{none, linear}, config.Default(table, "kind"), func(kind string) error {
			return w.set(ctx, setting{table, "kind", kind})
		})
		if err != nil {
			return err
		}
	}
	if w.cur.Config.Tracker.Kind != linear {
		return nil
	}
	if !w.setElsewhere(table, "default_team") {
		err := w.ask("Default team key, such as ABC", none, func(answer string) error {
			team := ""
			if answer != none {
				if team = strings.ToUpper(answer); !teamKey.MatchString(team) {
					return fmt.Errorf("%q isn't a team key: a letter, then letters and digits", answer)
				}
			}
			return w.set(ctx, setting{table, "default_team", team})
		})
		if err != nil {
			return err
		}
	}
	pattern := config.Default(table, "id_pattern")
	if team := w.cur.Config.Tracker.DefaultTeam; team != "" {
		pattern = regexp.QuoteMeta(team) + "-[0-9]+"
	}
	if err := w.askText(ctx, "Issue ID pattern", table, "id_pattern", pattern); err != nil {
		return err
	}
	if w.setElsewhere(table, "url_template") {
		return nil
	}
	return w.ask("Issue URL template, such as https://linear.app/<workspace>/issue/{id}", none, func(answer string) error {
		if answer == none {
			return nil
		}
		return w.set(ctx, setting{table, "url_template", answer})
	})
}

func (w *wizard) askBranch(ctx context.Context) error {
	return w.askText(ctx, "Branch template", "branch", "standalone_template", config.Default("branch", "standalone_template"))
}

// write shows the new files, asks unless w.Yes, and writes them.
func (w *wizard) write() error {
	type file struct{ path, text, shown string }
	var files []file
	if w.firstRun {
		text := render(w.settings)
		files = append(files, file{w.base.ConfigFile, text, text})
	}
	if w.repos != w.oldRepos {
		files = append(files, file{w.base.ReposFile, w.repos, strings.TrimLeft(w.repos[len(w.oldRepos):], "\n")})
	}
	for _, f := range files {
		added := ""
		if f.shown != f.text {
			added = " (added at the end)"
		}
		w.printf("\n%s%s:\n\n%s", f.path, added, indent(f.shown))
	}
	w.printf("\n")
	if !w.Yes {
		ok, err := w.confirm("Write these files?", true)
		if err != nil {
			return fmt.Errorf("%w; nothing was written", err)
		}
		if !ok {
			return errors.New("nothing was written")
		}
	}

	if err := w.checkUnchanged(); err != nil {
		return err
	}
	for i, f := range files {
		err := os.MkdirAll(filepath.Dir(f.path), 0o755)
		if err == nil {
			err = fsx.WriteFileAtomic(f.path, []byte(f.text), 0o644)
		}
		if err != nil && i > 0 {
			return fmt.Errorf("the repos weren't registered; run mh init again to do that: %w", err)
		}
		if err != nil {
			return fmt.Errorf("%w; nothing was written", err)
		}
		w.printf("wrote %s\n", f.path)
	}
	return nil
}

// checkUnchanged keeps the wizard from overwriting what was written while it waited for answers.
func (w *wizard) checkUnchanged() error {
	exists, err := configExists(w.base.ConfigFile)
	if err != nil {
		return err
	}
	repos, err := readRepos(w.base.ReposFile)
	if err != nil {
		return err
	}
	if exists == w.firstRun || repos != w.oldRepos {
		return errors.New("the config files changed in the meantime; nothing was written")
	}
	return nil
}

// set adds a setting to the answers if the resulting config is valid.
func (w *wizard) set(ctx context.Context, s setting) error {
	settings := slices.DeleteFunc(slices.Clone(w.settings), func(o setting) bool { return o.table == s.table && o.key == s.key })
	return w.apply(ctx, append(settings, s), w.repos)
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

// load returns the config that settings and repos would make.
func (w *wizard) load(ctx context.Context, settings []setting, repos string) (*config.Loaded, error) {
	replace := map[string]string{}
	if w.firstRun {
		replace[w.base.ConfigFile] = render(settings)
	}
	if repos != w.oldRepos {
		replace[w.base.ReposFile] = repos
	}
	return config.Load(ctx, config.Options{AllowMissing: true, FilesOnly: true, Replace: replace})
}

// source returns the file in config.d that sets a key, or config.SourceDefault.
func (w *wizard) source(table, key string) string {
	if s := w.base.Sources[table+"."+key]; s != "" {
		return s
	}
	return config.SourceDefault
}

// setElsewhere reports, and tells the user, that a file in config.d sets the
// key. That file would override config.toml, so there's no point in asking.
func (w *wizard) setElsewhere(table, key string) bool {
	source := w.source(table, key)
	if source == config.SourceDefault {
		return false
	}
	w.notef("%s.%s is already set in %s", table, key, source)
	return true
}

func (w *wizard) onPath(command string) bool {
	_, err := w.LookPath(command)
	return err == nil
}

// askText asks for a key's value.
func (w *wizard) askText(ctx context.Context, question, table, key, def string) error {
	if w.setElsewhere(table, key) {
		return nil
	}
	return w.ask(question, def, func(answer string) error {
		return w.set(ctx, setting{table, key, answer})
	})
}

// choose asks for one of names, by number or name.
func (w *wizard) choose(title string, names []string, def string, use func(string) error) error {
	return w.chooseFrom(title, names, names, def, use)
}

// chooseFrom is choose with a menu that has a line of its own for each name.
func (w *wizard) chooseFrom(title string, lines, names []string, def string, use func(string) error) error {
	if !w.Yes {
		w.menu(title, lines)
	}
	return w.ask("Number or name", def, func(answer string) error {
		i, err := pick(names, answer)
		if err != nil {
			return err
		}
		return use(names[i])
	})
}

// ask passes the answer, or def for an empty one, to use, and asks again as
// long as that returns an error. With w.Yes, it takes def.
func (w *wizard) ask(question, def string, use func(string) error) error {
	if w.Yes {
		return use(def)
	}
	for {
		answer, err := w.prompt(question, def)
		if err != nil {
			return err
		}
		if answer == "" {
			answer = def
		}
		if err := use(answer); err == nil {
			return nil
		} else {
			w.notef("%v", err)
		}
	}
}

// confirm asks a yes-or-no question. def is the answer that Enter gives.
func (w *wizard) confirm(question string, def bool) (bool, error) {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	for {
		answer, err := w.prompt(question, hint)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		w.notef("answer y or n")
	}
}

func (w *wizard) prompt(question, hint string) (string, error) {
	w.printf("%s [%s]: ", question, hint)
	line, err := w.in.ReadString('\n')
	line = strings.TrimSpace(line)
	// The last line may lack its newline.
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		w.printf("\n")
		if errors.Is(err, io.EOF) {
			return "", errInputEnded
		}
		return "", err
	}
	return line, nil
}

func (w *wizard) menu(title string, lines []string) {
	w.printf("\n%s:\n", title)
	for i, line := range lines {
		w.printf("  %d) %s\n", i+1, line)
	}
}

func (w *wizard) notef(format string, a ...any) {
	w.printf("%s", indent(fmt.Sprintf(format, a...)+"\n"))
}

func (w *wizard) printf(format string, a ...any) { fmt.Fprintf(w.Out, format, a...) }

// pick finds answer in names, or else as a number counted from 1.
func pick(names []string, answer string) (int, error) {
	if i := slices.Index(names, answer); i >= 0 {
		return i, nil
	}
	i, err := strconv.Atoi(answer)
	if err != nil {
		return 0, fmt.Errorf("%q isn't in the list", answer)
	}
	if i < 1 || i > len(names) {
		return 0, fmt.Errorf("there's no number %d in the list", i)
	}
	return i - 1, nil
}

// render writes settings as TOML. Those of one table must be next to each other.
func render(settings []setting) string {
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

func indent(text string) string {
	lines := strings.SplitAfter(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			lines[i] = "  " + line
		}
	}
	return strings.Join(lines, "")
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

func readRepos(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}
