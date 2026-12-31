package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/setup"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/task"
)

func newProfileCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "Show and change the profiles that tasks run on",
	}
	cmd.AddCommand(newProfileListCmd(), newProfileShowCmd(), newProfileNewCmd(), newProfileSetCmd(), newProfileRmCmd(), newProfileDefaultCmd())
	return cmd
}

func newProfileListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the profiles, with what each role runs on and how many tasks record them",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if l == nil {
				return err
			}
			tasks, terr := profileTasks(l)
			if terr != nil {
				return errors.Join(err, terr)
			}
			tasks.warn(cmd)
			profiles := []*profileInfo{}
			for _, name := range slices.Sorted(maps.Keys(l.Config.Profiles)) {
				profiles = append(profiles, newProfileInfo(l, err, tasks, name))
			}
			write := writeProfiles
			if asJSON {
				write = writeProfilesJSON
			}
			werr := write(cmd.OutOrStdout(), l, tasks, profiles)
			return cmp.Or(errors.Join(err, unreportedErrors(profiles...)), werr)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newProfileShowCmd() *cobra.Command {
	var asJSON, verbose bool
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Show what each role of a new task with this profile runs on",
		Long: "Show what each role of a new task with this profile runs on.\n\n" +
			"A * marks a value that's set elsewhere than in the profile. --verbose prints each value's\n" +
			"source, the time limits and why a role runs as it does.",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeArgs(completeProfiles),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if l == nil {
				return err
			}
			name := args[0]
			if l.Config.Profiles[name] == nil {
				return errors.Join(err, l.Config.UnknownProfile(name))
			}
			tasks, terr := profileTasks(l)
			if terr != nil {
				return errors.Join(err, terr)
			}
			tasks.warn(cmd)
			p := newProfileInfo(l, err, tasks, name)
			write := writeProfile
			switch {
			case asJSON:
				write = writeProfileJSON
			case verbose:
				write = writeProfileVerbose
			}
			werr := write(cmd.OutOrStdout(), l, p)
			return cmp.Or(errors.Join(err, unreportedErrors(p)), werr)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().BoolVar(&verbose, "verbose", false, "show every value's source, the time limits and why each role runs as it does")
	return cmd
}

func newProfileNewCmd() *cobra.Command {
	var from string
	cmd := &cobra.Command{
		Use:   "new <name>",
		Short: "Create a profile in config.toml: ask what each role runs on, or take it from flags",
		Long: "Create a profile in config.toml: ask what each role runs on, or take it from flags.\n\n" +
			"With only a name, at a terminal, it shows the default profile's roles in a table, asks for\n" +
			"changes and writes all four roles, so the new profile doesn't follow the default one. With\n" +
			"flags, it asks nothing and writes only what they set.\n\n" +
			"A flag per role sets its harness, model and effort, as in --reviewer agy,,high. It's short for\n" +
			"the --role flags, and an empty part sets nothing.\n\n" +
			"--from copies what the other profile sets itself. The per-role flags go on top, then --role: if\n" +
			"they move a role to another harness, the copied model is dropped.",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("from") && from == "" {
				return Usagef("--from needs a profile name")
			}
			roles, err := roleFlags(cmd)
			if err != nil {
				return err
			}
			if from == "" && !roleFlagsChanged(cmd) {
				if !atTerminal(cmd) {
					return Usagef("a new profile needs %s, --role or --from; without them mh asks, which needs a terminal", perRoleFlags())
				}
				return askNewProfile(cmd, args[0])
			}
			name := args[0]
			if from != "" {
				// EditProfile reports what makes the config invalid, if this doesn't repair it.
				l, err := config.Load(cmd.Context(), config.Options{FilesOnly: true})
				if l == nil {
					return unchanged(err)
				}
				p := l.Config.Profiles[from]
				if p == nil {
					return unchanged(l.Config.UnknownProfile(from))
				}
				roles = l.Override(p.Roles, roles)
			}
			res, err := editProfile(cmd, config.ProfileEdit{Name: name, Create: true, Set: roles})
			if err != nil {
				return err
			}
			noteCreated(cmd, name, res)
			return nil
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "start from a copy of this profile")
	addRoleFlags(cmd, "set one value, as <role>.<key>=<value>, on top of --from (repeatable)")
	_ = cmd.RegisterFlagCompletionFunc("from", completeProfiles)
	return cmd
}

// askNewProfile is mh profile new without flags.
func askNewProfile(cmd *cobra.Command, name string) error {
	out := cmd.OutOrStdout()
	res, err := setup.NewProfile(cmd.Context(), setup.NewProfileOptions{
		Name: name, In: cmd.InOrStdin(), Out: out, Width: terminalWidth(out), LookPath: exec.LookPath,
	})
	if err != nil {
		return err
	}
	printWarnings(cmd, res.Warnings)
	noteCreated(cmd, name, res)
	return nil
}

func noteCreated(cmd *cobra.Command, name string, res config.ProfileResult) {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "created profile %s in %s\n", name, res.Files[0])
	if res.NoDefault {
		noteNoDefault(out, name)
	} else {
		fmt.Fprintf(out, "To use it: mh task new <name> --profile %s\n", name)
	}
}

func newProfileSetCmd() *cobra.Command {
	var unsetFlags []string
	cmd := &cobra.Command{
		Use:   "set <name>",
		Short: "Change what a profile sets, in the config files that define it",
		Long: "Change what a profile sets, in the config files that define it.\n\n" +
			"A flag per role sets its harness, model and effort, as in --reviewer agy,,high. It's short for\n" +
			"the --role flags, and an empty part changes nothing.\n\n" +
			"Every --unset comes first, then the per-role flags, then every --role. A role's model stays when\n" +
			"its harness changes; to drop it, add --unset <role>.model.",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeArgs(completeProfiles),
		RunE: func(cmd *cobra.Command, args []string) error {
			roles, err := roleFlags(cmd)
			if err != nil {
				return err
			}
			unset, err := parseUnset(unsetFlags)
			if err != nil {
				return err
			}
			if !roleFlagsChanged(cmd) && len(unset) == 0 {
				return Usagef("nothing to change; use %s, --role or --unset", perRoleFlags())
			}
			sets, err := setFlags(cmd)
			if err != nil {
				return err
			}
			name := args[0]
			res, err := editProfile(cmd, config.ProfileEdit{Name: name, Unset: unset, Set: roles})
			if err != nil {
				return err
			}
			for _, key := range res.Skipped {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: profile %s doesn't set %s\n", name, key)
			}
			out := cmd.OutOrStdout()
			if len(res.Files) == 0 {
				fmt.Fprintf(out, "profile %s already has these values\n", name)
				return nil
			}
			for _, file := range res.Files {
				fmt.Fprintf(out, "changed profile %s in %s\n", name, file)
			}
			if res.NoDefault {
				noteNoDefault(out, name)
				return nil
			}
			noteTasks(out, countTasks(cmd, sets), name, res.Default)
			return nil
		},
	}
	addRoleFlags(cmd, "set one value, as <role>.<key>=<value> (repeatable)")
	cmd.Flags().StringArrayVar(&unsetFlags, "unset", nil, "remove one value, as <role>.<key>, or all that the profile sets for a <role> (repeatable)")
	return cmd
}

func newProfileRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "rm <name>",
		Short:             "Remove a profile from every config file that defines it",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeArgs(completeProfiles),
		RunE: func(cmd *cobra.Command, args []string) error {
			sets, err := setFlags(cmd)
			if err != nil {
				return err
			}
			name, out := args[0], cmd.OutOrStdout()
			res, err := editProfile(cmd, config.ProfileEdit{Name: name, Remove: true})
			if err != nil {
				return err
			}
			for _, file := range res.Files {
				fmt.Fprintf(out, "removed profile %s from %s\n", name, file)
			}
			switch tasks := countTasks(cmd, sets).recorded[name]; len(tasks) {
			case 0:
			case 1:
				fmt.Fprintf(out, "1 active task records it and keeps running on what it recorded: %s\n", tasks[0])
			default:
				fmt.Fprintf(out, "%d active tasks record it and keep running on what they recorded: %s\n", len(tasks), someTasks(tasks))
			}
			return nil
		},
	}
}

func newProfileDefaultCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "default [<name>]",
		Short:             "Print the name of the default profile, or make another profile the default",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeProfiles),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return changeDefaultProfile(cmd, args[0])
			}
			l, err := loadConfig(cmd)
			if l == nil {
				return err
			}
			if name, _ := l.DefaultProfile(); name != "" {
				fmt.Fprintln(cmd.OutOrStdout(), name)
			}
			return err
		},
	}
}

func changeDefaultProfile(cmd *cobra.Command, name string) error {
	// config.Set trims the value, and an empty one would unset roles.profile.
	if name == "" || name != strings.TrimSpace(name) {
		return Usagef("invalid profile name %q: it's empty or has spaces around it", name)
	}
	sets, err := setFlags(cmd)
	if err != nil {
		return err
	}
	res, err := config.Set(cmd.Context(), []string{"roles", "profile"}, name, "")
	if invalid := joinedErrors(err); len(invalid) > 0 {
		return fmt.Errorf("can't make %s the default profile (nothing was changed):\n%w", name, errors.Join(invalid...))
	}
	if err != nil {
		return err
	}
	printWarnings(cmd, res.Warnings)
	out := cmd.OutOrStdout()
	if !res.Changed {
		fmt.Fprintf(out, "%s is already the default profile\n", name)
		// Set only checks a change, and the file may name a profile that doesn't exist.
		_, err := loadConfigWith(cmd, config.Options{FilesOnly: true})
		return err
	}
	fmt.Fprintf(out, "the default profile is now %s (roles.profile in %s)\n", name, res.Value.Source)
	noteTasks(out, countTasks(cmd, sets), name, true)
	return nil
}

// editProfile is config.EditProfile, with its warnings printed.
func editProfile(cmd *cobra.Command, e config.ProfileEdit) (config.ProfileResult, error) {
	res, err := config.EditProfile(cmd.Context(), e)
	printWarnings(cmd, res.Warnings)
	return res, err
}

// parseUnset reads --unset values. A role with no keys means all of it. The names
// aren't checked, so that misspelled ones can be removed.
func parseUnset(flags []string) (config.RoleOverrides, error) {
	unset := config.RoleOverrides{}
	for _, s := range flags {
		path, err := config.SplitKey(s)
		if err != nil || len(path) > 2 {
			return nil, Usagef("--unset %q: want <role> or <role>.<key>", s)
		}
		keys, seen := unset[path[0]]
		if len(path) == 1 {
			unset[path[0]] = nil
		} else if !seen || len(keys) > 0 {
			unset.Set(path[0], path[1], "")
		}
	}
	return unset, nil
}

// countTasks is profileTasks after a change of the config files, with sets on top.
// The change is written, so what fails here is only a warning.
func countTasks(cmd *cobra.Command, sets []string) *profileUse {
	warn := func(err error) { fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %v\n", err) }
	l, err := config.Load(cmd.Context(), config.Options{Sets: sets, AllowNoProfile: true})
	if l == nil {
		warn(fmt.Errorf("the active tasks weren't checked: %w", err))
		return &profileUse{}
	}
	if err != nil {
		warn(invalidConfig(err)) // through MH_SET or --set
	}
	tasks, err := profileTasks(l)
	if err != nil {
		warn(fmt.Errorf("the active tasks weren't checked: %w", err))
		return &profileUse{}
	}
	tasks.warn(cmd)
	return tasks
}

// noteNoDefault says how to go on after a change of a profile if the config names no
// default one, since tasks need that too.
func noteNoDefault(w io.Writer, profile string) {
	fmt.Fprintf(w, "The config has no default profile yet. To make it this one: mh profile default %s\n", runner.Quote([]string{profile}))
}

// noteTasks says what a change of a profile, or of which one is the default, means
// for the tasks that exist.
func noteTasks(w io.Writer, tasks *profileUse, profile string, reachesDefault bool) {
	keep := "Existing tasks keep what they were created with."
	switch n := len(tasks.recorded[profile]); {
	case n == 1:
		keep = fmt.Sprintf("1 active task records %s and keeps what it was created with.", profile)
	case n > 1:
		keep = fmt.Sprintf("%d active tasks record %s and keep what they were created with.", n, profile)
	}
	fmt.Fprintf(w, "%s To move one: mh task roles <task> --profile %s\n", keep, runner.Quote([]string{profile}))
	if !reachesDefault {
		return
	}
	switch n := len(tasks.noCopy); {
	case n == 1:
		fmt.Fprintf(w, "1 task has no copy of a default profile and follows the config, so it changes now: %s\n", tasks.noCopy[0])
	case n > 1:
		fmt.Fprintf(w, "%d tasks have no copy of a default profile and follow the config, so they change now: %s\n", n, someTasks(tasks.noCopy))
	}
}

// someTasks lists up to five names.
func someTasks(names []string) string {
	const most = 5
	if more := len(names) - most; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), more)
	}
	return strings.Join(names, ", ")
}

// profileUse says which active tasks record which profile. The tasks are in
// order of their folders' names.
type profileUse struct {
	recorded   map[string][]string // by profile, as the task's own or as its copy of the default one
	noCopy     []string            // tasks without a copy, which follow the config's default profile
	unreadable []error
}

func profileTasks(l *config.Loaded) (*profileUse, error) {
	entries, err := task.List(l.Config.Paths.TasksDir)
	if err != nil {
		return nil, err
	}
	use := &profileUse{recorded: map[string][]string{}}
	for _, e := range entries {
		if e.Err != nil {
			use.unreadable = append(use.unreadable, fmt.Errorf("task %s isn't counted: %w", e.Name, e.Err))
		}
		f := e.File
		if f == nil {
			continue
		}
		if f.Profile != "" {
			use.recorded[f.Profile] = append(use.recorded[f.Profile], e.FullName())
		}
		if d := f.DefaultProfile; d == nil {
			use.noCopy = append(use.noCopy, e.FullName())
		} else if d.Name != f.Profile {
			use.recorded[d.Name] = append(use.recorded[d.Name], e.FullName())
		}
	}
	return use, nil
}

func (u *profileUse) warn(cmd *cobra.Command) {
	for _, err := range u.unreadable {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %v\n", err)
	}
}

// profileInfo is a profile as `mh profile list --json` prints it.
type profileInfo struct {
	Name    string               `json:"name"`
	Default bool                 `json:"default"`
	Files   []string             `json:"files"`
	Tasks   int                  `json:"tasks"`
	Own     config.RoleOverrides `json:"own"`
	Roles   map[string]roleJSON  `json:"roles,omitempty"`
	Error   string               `json:"error,omitempty"`

	merged *config.Loaded // what a new task with it gets; nil if the values can't be read
	err    error
	// unreported has the part of err that loadConfig's error lacks. Load checks
	// profiles without MH_SET and --set, and not at all if what's below them is invalid.
	unreported error
}

// newProfileInfo describes a profile of l. loadErr is loadConfig's error.
func newProfileInfo(l *config.Loaded, loadErr error, tasks *profileUse, name string) *profileInfo {
	own, _ := l.DefaultProfile()
	p := &profileInfo{
		Name: name, Default: own != "" && name == own, Files: append([]string{}, l.ProfileFiles(name)...),
		Tasks: len(tasks.recorded[name]), Own: l.Config.Profiles[name].Roles,
	}
	if p.Own == nil {
		p.Own = config.RoleOverrides{}
	}
	merged, err := l.WithProfile(name)
	// With MH_SET and --set, the values can fit although the profile is invalid.
	listed := errorsAt(loadErr, config.KeyPath("profiles", name))
	p.merged, p.err = merged, errors.Join(listed, newErrors(err, listed))
	p.unreported = newErrors(err, loadErr)
	if p.err != nil {
		p.Error = p.err.Error()
	} else {
		p.Roles = rolesJSON(p.merged, config.RoleNames)
	}
	return p
}

// joinedErrors returns the errors that err joins, as loadConfig's and WithProfile's do.
func joinedErrors(err error) []error {
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) {
		return nil
	}
	return joined.Unwrap()
}

// errorsAt returns those of loadConfig's errors that are about a key or one below it.
func errorsAt(loadErr error, key string) error {
	var found []error
	for _, err := range joinedErrors(loadErr) {
		if ke, ok := errors.AsType[*config.KeyError](err); ok && (ke.Key == key || strings.HasPrefix(ke.Key, key+".")) {
			found = append(found, err)
		}
	}
	return errors.Join(found...)
}

// newErrors returns those of a profile's errors that known doesn't have. An error
// about the same settings is the same one, though its text names another key.
func newErrors(err, known error) error {
	var found []error
	for _, e := range joinedErrors(err) {
		ke, ok := errors.AsType[*config.KeyError](e)
		if !slices.ContainsFunc(joinedErrors(known), func(k error) bool {
			kk, isKey := errors.AsType[*config.KeyError](k)
			return k.Error() == e.Error() || ok && isKey && len(ke.Settings) > 0 && slices.Equal(ke.Settings, kk.Settings)
		}) {
			found = append(found, e)
		}
	}
	return errors.Join(found...)
}

// unreportedErrors returns the profiles' errors that loadConfig's doesn't have.
func unreportedErrors(profiles ...*profileInfo) error {
	var errs []error
	for _, p := range profiles {
		if p.unreported != nil {
			errs = append(errs, fmt.Errorf("profile %s is invalid:\n%w", p.Name, p.unreported))
		}
	}
	return errors.Join(errs...)
}

func writeProfiles(w io.Writer, l *config.Loaded, tasks *profileUse, profiles []*profileInfo) error {
	if len(profiles) == 0 {
		_, err := fmt.Fprintln(w, "no profiles are configured")
		return err
	}
	roleWidth := 0
	for _, role := range config.RoleNames {
		roleWidth = max(roleWidth, len(role))
	}
	var b strings.Builder
	width := terminalWidth(w)
	line := func(s string) { b.WriteString(table.Truncate(table.Printable(s), width) + "\n") }
	for i, p := range profiles {
		if i > 0 {
			line("")
		}
		var marks []string
		if p.Default {
			marks = append(marks, "default")
		}
		if p.err != nil {
			marks = append(marks, "invalid")
		}
		header := p.Name
		if len(marks) > 0 {
			header += " (" + strings.Join(marks, ", ") + ")"
		}
		if p.Tasks == 1 {
			line(header + ", 1 task")
		} else {
			line(fmt.Sprintf("%s, %d tasks", header, p.Tasks))
		}
		if p.err != nil {
			continue
		}
		for _, role := range config.RoleNames {
			runsOn := p.Roles[role].Harness
			if model := table.ConfiguredModel(p.merged.Config, role); model != "" {
				runsOn += " " + model
			}
			line(fmt.Sprintf("  %-*s  %s", roleWidth, role, runsOn))
		}
	}
	if name, _ := l.DefaultProfile(); name != "" && len(tasks.noCopy) > 0 {
		line("")
		if n := len(tasks.noCopy); n == 1 {
			line("1 task has no copy of a default profile, and follows " + name)
		} else {
			line(fmt.Sprintf("%d tasks have no copy of a default profile, and follow %s", n, name))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeProfilesJSON(w io.Writer, l *config.Loaded, tasks *profileUse, profiles []*profileInfo) error {
	j := struct {
		Default   string         `json:"default"`
		Following int            `json:"tasks_following_default"`
		Profiles  []*profileInfo `json:"profiles"`
	}{Profiles: profiles}
	if j.Default, _ = l.DefaultProfile(); j.Default != "" {
		j.Following = len(tasks.noCopy)
	}
	return writeJSON(w, j)
}

func writeProfile(w io.Writer, l *config.Loaded, p *profileInfo) error {
	var b strings.Builder
	writeProfileHeader(&b, l, p)
	if p.merged != nil {
		b.WriteString("\n")
		roles := table.Roles{
			Loaded:         p.merged,
			Own:            func(source string) bool { return source == "profile "+p.Name },
			DefaultProfile: "the default profile",
		}
		roles.Write(&b, terminalWidth(w))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeProfileVerbose(w io.Writer, l *config.Loaded, p *profileInfo) error {
	var b strings.Builder
	writeProfileHeader(&b, l, p)
	if p.merged != nil {
		b.WriteString("\n")
		writeRoleLines(&b, p.merged, config.RoleNames)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeProfileHeader(b *strings.Builder, l *config.Loaded, p *profileInfo) {
	b.WriteString("profile " + p.Name)
	switch name, _ := l.DefaultProfile(); {
	case p.Default:
		b.WriteString(", the default profile")
	case name != "":
		b.WriteString(", on top of the default profile " + name)
	}
	tasks := fmt.Sprintf("%d active tasks record it", p.Tasks)
	switch p.Tasks {
	case 0:
		tasks = "no active tasks record it"
	case 1:
		tasks = "1 active task records it"
	}
	fmt.Fprintf(b, "\ndefined in %s, %s\n", cmp.Or(strings.Join(p.Files, ", "), "MH_SET or --set"), tasks)
}

func writeProfileJSON(w io.Writer, l *config.Loaded, p *profileInfo) error {
	name, _ := l.DefaultProfile()
	return writeJSON(w, struct {
		*profileInfo
		DefaultProfile string `json:"default_profile"`
	}{p, name})
}
