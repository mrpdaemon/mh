package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

func newTaskRolesCmd(version string) *cobra.Command {
	var profile string
	var reset []string
	var asJSON, verbose bool
	cmd := &cobra.Command{
		Use:   "roles [<task>]",
		Short: "Show or change the harness, model and effort of a task's roles",
		Long: "Show or change the harness, model and effort of a task's roles.\n\n" +
			"Without a flag that changes them, it prints what each role runs on and changes nothing.\n" +
			"A * marks a value that's set elsewhere than in the task. --verbose prints each value's source,\n" +
			"the time limits and why a role runs as it does.\n\n" +
			"With --profile, --reset, a flag per role or --role, it changes what the task records, in that\n" +
			"order. A flag per role sets its harness, model and effort, as in --reviewer agy,,high. It's\n" +
			"short for the --role flags, and an empty part changes nothing. --profile also records the\n" +
			"config's current default profile. The coordinator's harness can change only while no\n" +
			"coordinator runs.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused(cmd.CommandPath()); err != nil {
				return err
			}
			if cmd.Flags().Changed("profile") && profile == "" {
				return Usagef("--profile needs a profile name")
			}
			roles, err := roleFlags(cmd)
			if err != nil {
				return err
			}
			for _, r := range reset {
				if !slices.Contains(config.RoleNames, r) {
					return Usagef("--reset: unknown role %q; want one of %s", r, strings.Join(config.RoleNames, ", "))
				}
			}
			if profile == "" && !roleFlagsChanged(cmd) && len(reset) == 0 {
				return showRoles(cmd, firstArg(args), asJSON, verbose)
			}
			if verbose {
				return Usagef("--verbose only shows the roles; use it without --profile, --reset, %s and --role", perRoleFlags())
			}
			o := task.ChangeOptions{Profile: profile, Reset: reset, Roles: roles}
			return changeRoles(cmd, version, firstArg(args), o, asJSON)
		},
	}
	f := cmd.Flags()
	f.StringVar(&profile, "profile", "", "replace the recorded roles with this profile's")
	addRoleFlags(cmd, "change one value, as <role>.<key>=<value> (repeatable)")
	f.StringArrayVar(&reset, "reset", nil, "drop what's recorded for this role, so that it follows the task's default profile, or else the config's (repeatable)")
	f.BoolVar(&asJSON, "json", false, "print JSON")
	f.BoolVar(&verbose, "verbose", false, "show the roles with every value's source, the time limits and why each runs as it does")
	_ = cmd.RegisterFlagCompletionFunc("profile", completeProfiles)
	_ = cmd.RegisterFlagCompletionFunc("reset", cobra.FixedCompletions(config.RoleNames, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func showRoles(cmd *cobra.Command, hint string, asJSON, verbose bool) error {
	l, err := loadConfig(cmd)
	if l == nil {
		return err
	}
	e, terr := findManagedTask(cmd, l.Config, hint)
	if terr != nil {
		return errors.Join(err, terr)
	}
	merged, terr := task.Config(cmd.Context(), l, e.Dir, e.File)
	if merged == nil {
		return errors.Join(err, terr)
	}
	write := writeRoles
	switch {
	case asJSON:
		write = writeRolesJSON
	case verbose:
		write = writeRolesVerbose
	}
	werr := write(cmd.OutOrStdout(), merged, e.FullName(), e.File)
	return cmp.Or(withTaskError(err, terr), werr)
}

func changeRoles(cmd *cobra.Command, version, hint string, o task.ChangeOptions, asJSON bool) error {
	l, err := loadConfig(cmd)
	if err != nil {
		return unchanged(err)
	}
	e, err := findManagedTask(cmd, l.Config, hint)
	if err != nil {
		return unchanged(err)
	}
	name := e.FullName()
	change, err := saveRoles(cmd, version, l, e, o, ", then "+taskRunCommand(name, runFlags{}))
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if !change.Changed {
		merged, err := task.Config(cmd.Context(), l, e.Dir, change.File)
		if !asJSON {
			fmt.Fprintln(out, "nothing to change")
		} else if merged != nil {
			err = cmp.Or(err, writeRolesJSON(out, merged, name, change.File))
		}
		return err // the recorded roles may not fit the config
	}
	if asJSON {
		if change.self {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: %s\n", session.RolesNotice)
		}
		if change.untold != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: %s\n", untoldNote(change.untold))
		}
		return writeRolesJSON(out, change.New, name, change.File)
	}
	printRoleChange(out, name, change, true)
	return nil
}

// roleChange is a change that saveRoles made, and how the coordinator learns of it.
type roleChange struct {
	*task.ChangeResult
	told bool // a running coordinator's hooks tell it
	self bool // it ran this command itself
	// untold is the coordinator's harness, if mh can't know whether one runs there.
	untold string
}

func untoldNote(harness string) string {
	return harness + " doesn't report its sessions to mh, so if the coordinator is running, tell it to load its instructions again (mh role coordinator)"
}

// saveRoles changes the roles that the task records, unless o's checks or a
// running coordinator are in the way. It then removes the old harness's files,
// marks the coordinator's sessions and prints warnings. next ends the advice in a
// refusal to change the coordinator's harness, after "this command again".
func saveRoles(cmd *cobra.Command, version string, l *config.Loaded, e *task.Entry, o task.ChangeOptions, next string) (*roleChange, error) {
	name, errOut := e.FullName(), cmd.ErrOrStderr()
	if err := checkTypeRoles(e, o); err != nil {
		return nil, err
	}
	o.CheckHarness = func() error { return checkNoCoordinator(cmd, l, e, next) }
	res, err := task.ChangeRoles(cmd.Context(), l, e.Dir, o)
	if err != nil {
		return nil, unchanged(err)
	}
	change := &roleChange{ChangeResult: res}
	if !res.Changed {
		return change, nil
	}
	warnings := res.Warnings
	if res.OldHarness != "" {
		_, removal := launch.RemoveTaskFiles(cmd.Context(), res.Old, harness.Launch{Task: name, TaskDir: e.Dir, Version: version}, res.OldHarness)
		warnings = append(warnings, removal...)
	}
	for _, w := range warnings {
		fmt.Fprintf(errOut, "mh: warning: %s\n", w)
	}
	noteSharedHarness(cmd, res.SharedHarness)
	if res.OthersChanged() {
		caller, _ := procx.Harness(os.Getpid()) // the zero Proc outside a harness
		coordinator, self, err := session.MarkRolesChanged(e.Dir, caller)
		if err != nil {
			fmt.Fprintf(errOut, "mh: warning: telling the coordinator's sessions: %v; ask one that runs, or that you reopen, to run mh role coordinator\n", err)
		}
		change.told, change.self = err == nil && coordinator != nil && !self, self
		// A coordinator from before a change of its harness has nothing to load.
		if h := res.New.Config.Roles.Coordinator.Harness; err == nil && coordinator == nil && res.OldHarness == "" {
			if underCoordinator(h, e.Dir) {
				change.self = true
			} else if config.HidesSessions(h, e.Dir) {
				change.untold = h
			}
		}
	}
	return change, nil
}

// checkTypeRoles refuses to change roles that the task's type doesn't have.
func checkTypeRoles(e *task.Entry, o task.ChangeOptions) error {
	t := e.File.TaskType()
	if role := missingRole(t, o.Roles, o.Reset); role != "" {
		return Usagef("%s is a %s task, which has no %s; its roles are %s", e.FullName(), t.Name, role, strings.Join(t.Roles, ", "))
	}
	return nil
}

// missingRole returns the first role in roles or others that t doesn't have, or "".
func missingRole(t *tasktype.Type, roles config.RoleOverrides, others []string) string {
	for _, role := range config.RoleNames {
		if _, given := roles[role]; (given || slices.Contains(others, role)) && !t.HasRole(role) {
			return role
		}
	}
	return ""
}

// printRoleChange prints what a change did. nextStart means that no coordinator
// is about to start: a change of the coordinator waits for that, and one that runs
// has to load the others'.
func printRoleChange(out io.Writer, name string, change *roleChange, nextStart bool) {
	for _, r := range change.Roles {
		fmt.Fprintf(out, "%s: %s -> %s\n", r.Role, r.Old, r.New)
	}
	if change.CoordinatorChanged() && nextStart {
		fmt.Fprintf(out, "the coordinator's change applies the next time it starts: %s\n", taskRunCommand(name, runFlags{}))
	}
	if change.OthersChanged() {
		told := ""
		if change.told {
			told = "; the running coordinator is told to load its instructions again, at its next prompt or when its turn ends"
		} else if change.untold != "" && nextStart {
			told = "; " + untoldNote(change.untold)
		}
		fmt.Fprintf(out, "changes to other roles apply from their next run%s\n", told)
	}
	if change.self {
		fmt.Fprintln(out, session.RolesNotice)
	}
	if len(change.Roles) == 0 {
		fmt.Fprintln(out, "recorded, but every role runs as before")
	}
}

// unchanged adds to a refusal that nothing was changed, unless it says already
// that nothing was started.
func unchanged(err error) error {
	_, usage := errors.AsType[*UsageError](err)
	_, refused := errors.AsType[refusedError](err)
	_, noTerminal := errors.AsType[*noTerminalError](err)
	if usage || refused || noTerminal {
		return err
	}
	return fmt.Errorf("%w (nothing was changed)", err)
}

// checkNoCoordinator returns why the coordinator's harness can't change: a
// coordinator is live, or may be. next is as in saveRoles.
func checkNoCoordinator(cmd *cobra.Command, l *config.Loaded, e *task.Entry, next string) error {
	name := e.FullName()
	recs, err := session.Live(e.Dir)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: checking the task's sessions: %v\n", err)
	}
	if live := session.Coordinator(recs); live != nil {
		return fmt.Errorf("the coordinator of %s is running in %s (%s), so its harness can't change; run mh task stop %s, then this command again%s",
			name, live.Harness, live.Process(), name, next)
	}
	if use := possibleCoordinator(cmd, l.Config, coordinatorHarness(l, e), name, e.Dir); use.why != "" {
		return fmt.Errorf("%s, so the coordinator's harness can't change; end it, then run this command again%s", use.why, next)
	}
	return nil
}

// noteSharedHarness tells the user if the coordinator and the reviewer share a
// harness. An empty h means that they don't.
func noteSharedHarness(cmd *cobra.Command, h string) {
	if h != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: the coordinator and the reviewer both run in %s, so this task's reviews aren't independent\n", h)
	}
}

// roleValues returns the keys of a role that mh config show prints.
func roleValues(l *config.Loaded, role string) []config.Value {
	return slices.DeleteFunc(l.Values(), func(v config.Value) bool { return v.Path[0] != "roles" || v.Path[1] != role })
}

func writeRoles(w io.Writer, l *config.Loaded, name string, f *task.File) error {
	var b strings.Builder
	writeRolesHeader(&b, l, name, f)
	roles := table.Roles{
		Loaded: l,
		Names:  f.TaskType().Roles,
		// Also "task <name>, from profile <profile>", for its copy of the default one.
		Own:            func(source string) bool { return strings.HasPrefix(source, "task ") },
		DefaultProfile: "the config's default profile",
	}
	roles.Write(&b, terminalWidth(w))
	_, err := io.WriteString(w, b.String())
	return err
}

func writeRolesVerbose(w io.Writer, l *config.Loaded, name string, f *task.File) error {
	var b strings.Builder
	writeRolesHeader(&b, l, name, f)
	writeRoleLines(&b, l, f.TaskType().Roles)
	_, err := io.WriteString(w, b.String())
	return err
}

func writeRolesHeader(b *strings.Builder, l *config.Loaded, name string, f *task.File) {
	profile := "no profile"
	if f.Profile != "" {
		profile = "profile " + f.Profile
	}
	if d := f.DefaultProfile; d != nil {
		profile += ", default profile " + d.Name
	} else if configured, _ := l.DefaultProfile(); configured != "" {
		profile += ", no default profile recorded"
	}
	fmt.Fprintf(b, "task %s, %s\n\n", name, profile)
}

// writeRoleLines writes what each of the roles runs on in l, and where each value is from.
func writeRoleLines(b *strings.Builder, l *config.Loaded, roles []string) {
	for _, role := range roles {
		fmt.Fprintf(b, "%s: %s\n", role, l.DescribeRole(role))
		for _, v := range roleValues(l, role) {
			fmt.Fprintf(b, "  %s = %s  # %s\n", v.Path[2], v.TOML(), v.Source)
		}
	}
}

type taskRolesJSON struct {
	Task           string               `json:"task"`
	Profile        string               `json:"profile"`
	DefaultProfile *task.DefaultProfile `json:"default_profile,omitempty"`
	Recorded       config.RoleOverrides `json:"recorded"`
	Roles          map[string]roleJSON  `json:"roles"`
}

type roleJSON struct {
	Harness string            `json:"harness"`
	Model   string            `json:"model"`
	Effort  string            `json:"effort"`
	RunAs   string            `json:"run_as,omitempty"`
	Why     string            `json:"why,omitempty"`
	Sources map[string]string `json:"sources"`
}

func writeRolesJSON(w io.Writer, l *config.Loaded, name string, f *task.File) error {
	return writeJSON(w, taskRolesJSON{Task: name, Profile: f.Profile, DefaultProfile: f.DefaultProfile, Recorded: f.Roles, Roles: rolesJSON(l, f.TaskType().Roles)})
}

// rolesJSON returns what each of the roles in names runs on in l.
func rolesJSON(l *config.Loaded, names []string) map[string]roleJSON {
	roles := map[string]roleJSON{}
	for _, role := range names {
		c := l.Config.Role(role)
		r := roleJSON{Harness: l.Config.RoleHarness(role), Model: l.Config.ResolveModel(c.Model), Effort: c.Effort, Sources: map[string]string{}}
		if role != "coordinator" {
			mode := l.RunMode(role)
			r.RunAs, r.Why = mode.As, mode.Why
		}
		for _, v := range roleValues(l, role) {
			r.Sources[v.Path[2]] = v.Source
		}
		roles[role] = r
	}
	return roles
}
