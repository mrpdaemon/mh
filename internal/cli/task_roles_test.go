package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const agyProfile = "[profiles.agy.roles.coordinator]\nharness = \"agy\"\n[profiles.agy.roles.builder]\nmodel = \"flash\"\n" +
	"[profiles.agy.roles.reviewer]\nharness = \"claude-code\"\nmodel = \"strongest\"\n"

// rolesTask adds profile agy to the config and creates task t1.
func rolesTask(t *testing.T) (dir string) {
	t.Helper()
	e, tasks := taskSetup(t)
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+agyProfile)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	return filepath.Join(tasks, "t1")
}

func TestTaskRolesShow(t *testing.T) {
	dir := rolesTask(t)
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "builder.model=sonnet"); code != ExitOK {
		t.Fatal(errOut)
	}
	before := testutil.Tree(t, dir)
	table := `task t1, no profile, default profile test

ROLE         HARNESS      MODEL      EFFORT  RUNS AS
coordinator  claude-code  strongest  high    -
builder      claude-code  sonnet     -       subagent
explorer     claude-code  strongest  -       subagent
reviewer     agy          -          high    process, auto
`
	verbose := `task t1, no profile, default profile test

coordinator: claude-code, model opus (alias strongest), effort high
  harness = "claude-code"  # task t1
  model = "strongest"  # task t1, from profile test
  effort = "high"  # task t1, from profile test
builder: claude-code, model sonnet, as a subagent (the coordinator's harness)
  harness = ""  # task t1
  model = "sonnet"  # task t1
  timeout = "2h"  # default
explorer: claude-code, model opus (alias strongest), as a subagent (the coordinator's harness)
  model = "strongest"  # task t1, from profile test
  timeout = "30m"  # default
reviewer: agy, its default model, effort high, as a separate process (another harness than the coordinator's), with auto permissions
  harness = "agy"  # task t1, from profile test
  model = "reviewer"  # task t1, from profile test
  effort = "high"  # task t1, from profile test
  timeout = "30m"  # default
`
	t.Chdir(filepath.Join(dir, "app"))
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"task", "roles", "t1"}, table}, {[]string{"task", "roles"}, table},
		{[]string{"task", "roles", "t1", "--verbose"}, verbose}, {[]string{"task", "roles", "--verbose"}, verbose},
	} {
		if code, out, errOut := run(t, tc.args...); code != ExitOK || out != tc.want || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q\n%s\nwant\n%s", tc.args, code, errOut, out, tc.want)
		}
	}
	for _, change := range [][]string{{"--role", "builder.model=opus"}, {"--reset", "builder"}, {"--profile", "agy"}} {
		code, out, errOut := run(t, append([]string{"task", "roles", "t1", "--verbose"}, change...)...)
		if code != ExitUsage || out != "" || !strings.HasPrefix(errOut, "mh: --verbose only shows the roles") {
			t.Errorf("--verbose with %q: exit %d, stdout %q, stderr %q", change, code, out, errOut)
		}
	}

	row := "\nreviewer     claude-code  -          high    subagent*\n\n* from --set\n"
	reviewer := "\nreviewer: claude-code, the coordinator's model, effort high, as a subagent (set by run_as)\n" +
		"  harness = \"\"  # --set\n"
	subagent := []string{"--set", "roles.reviewer.harness=", "--set", "roles.reviewer.run_as=subagent"}
	if code, out, errOut := run(t, append([]string{"task", "roles"}, subagent...)...); code != ExitOK || !strings.HasSuffix(out, row) || errOut != "" {
		t.Errorf("a reviewer as a subagent: exit %d, stderr %q\n%s", code, errOut, out)
	}
	if code, out, errOut := run(t, append([]string{"task", "roles", "--verbose"}, subagent...)...); code != ExitOK || !strings.Contains(out, reviewer) || errOut != "" {
		t.Errorf("a reviewer as a subagent, --verbose: exit %d, stderr %q\n%s", code, errOut, out)
	}

	code, out, errOut := run(t, append([]string{"task", "roles", "--json", "--set", "roles.explorer.harness=fake"}, subagent...)...)
	var got taskRolesJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != ExitOK || errOut != "" {
		t.Fatalf("--json: exit %d, %v, stderr %q\n%s", code, err, errOut, out)
	}
	if got.Task != "t1" || got.Profile != "" || !reflect.DeepEqual(got.Recorded, config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "builder": {"harness": "", "model": "sonnet"}}) {
		t.Errorf("--json: %+v", got)
	}
	const own = "task t1, from profile test"
	for role, want := range map[string]roleJSON{
		"coordinator": {Harness: "claude-code", Model: "opus", Effort: "high", Sources: map[string]string{"harness": "task t1", "model": own, "effort": own}},
		"builder": {Harness: "claude-code", Model: "sonnet", RunAs: "subagent", Why: "the coordinator's harness",
			Sources: map[string]string{"harness": "task t1", "model": "task t1", "timeout": "default"}},
		"explorer": {Harness: "fake", Model: "opus", RunAs: "process", Why: "another harness than the coordinator's",
			Sources: map[string]string{"harness": "--set", "model": own, "timeout": "default"}},
		"reviewer": {Harness: "claude-code", Effort: "high", RunAs: "subagent", Why: "set by run_as",
			Sources: map[string]string{"harness": "--set", "model": own, "effort": own, "run_as": "--set", "timeout": "default"}},
	} {
		if !reflect.DeepEqual(got.Roles[role], want) {
			t.Errorf("--json: %s %+v\nwant %+v", role, got.Roles[role], want)
		}
	}
	if len(got.Roles) != 4 {
		t.Errorf("--json has %d roles", len(got.Roles))
	}
	_, asJSON, _ := run(t, "task", "roles", "--json")
	if code, out, errOut := run(t, "task", "roles", "--json", "--verbose"); code != ExitOK || out != asJSON || errOut != "" {
		t.Errorf("--json --verbose: exit %d, stderr %q\n%s\nwant\n%s", code, errOut, out, asJSON)
	}

	if !maps.Equal(before, testutil.Tree(t, dir)) {
		t.Error("showing the roles changed the task folder")
	}
}

func TestTaskRolesChange(t *testing.T) {
	rolesTask(t)
	const (
		subagent    = ", as a subagent (the coordinator's harness)"
		process     = ", as a separate process (another harness than the coordinator's), with "
		auto        = process + "auto permissions"
		starts      = "the coordinator's change applies the next time it starts: mh task run t1\n"
		othersApply = "changes to other roles apply from their next run\n"
	)
	for _, tc := range []struct {
		args        []string
		out, errOut string
	}{
		{[]string{"--role", "reviewer.effort=low"}, "reviewer: agy, its default model, effort high" + auto + " -> agy, its default model, effort low" + auto + "\n" + othersApply, ""},
		{[]string{"--role", "reviewer.effort=low"}, "nothing to change\n", ""},
		{[]string{"--role", "explorer.effort="}, "recorded, but every role runs as before\n", ""},
		{[]string{"--role", "builder.harness=agy"},
			"builder: claude-code, model opus (alias strongest)" + subagent + " -> agy, its default model" + process + "full permissions\n" + othersApply, ""},
		{[]string{"--reset", "builder"},
			"builder: agy, its default model" + process + "full permissions -> claude-code, model opus (alias strongest)" + subagent + "\n" + othersApply, ""},
		{[]string{"--role", "coordinator.model=x", "--role", "coordinator.model=sonnet"},
			"coordinator: claude-code, model opus (alias strongest), effort high -> claude-code, model sonnet, effort high\n" + starts, ""},
		// The flags apply in a fixed order.
		{[]string{"--role", "builder.model=pro", "--reset", "builder", "--profile", "agy"},
			"coordinator: claude-code, model sonnet, effort high -> agy, its default model, effort high\n" +
				"builder: claude-code, model opus (alias strongest)" + subagent + " -> agy, model pro" + subagent + "\n" +
				"explorer: claude-code, model opus (alias strongest)" + subagent + " -> agy, the coordinator's model" + subagent + "\n" +
				"reviewer: agy, its default model, effort low" + auto + " -> claude-code, model opus (alias strongest), effort high" + auto + "\n" + starts + othersApply, ""},
		{[]string{"--reset", "reviewer"},
			"reviewer: claude-code, model opus (alias strongest), effort high" + auto + " -> agy, the coordinator's model, effort high" + subagent + "\n" + othersApply,
			"mh: note: the coordinator and the reviewer both run in agy, so this task's reviews aren't independent\n"},
	} {
		if code, out, errOut := run(t, append([]string{"task", "roles", "t1"}, tc.args...)...); code != ExitOK || out != tc.out || errOut != tc.errOut {
			t.Errorf("%q: exit %d, stdout\n%s\nwant\n%s\nstderr %q, want %q", tc.args, code, out, tc.out, errOut, tc.errOut)
		}
	}

	for _, state := range []string{"changed", "unchanged"} {
		code, out, errOut := run(t, "task", "roles", "t1", "--json", "--role", "reviewer.harness=claude-code")
		_, shown, _ := run(t, "task", "roles", "t1", "--json")
		if code != ExitOK || errOut != "" || out != shown || !strings.Contains(out, `"profile": "agy"`) {
			t.Errorf("--json, %s: exit %d, stderr %q\n%s\nwant\n%s", state, code, errOut, out, shown)
		}
	}
	if code, out, _ := run(t, "task", "events", "t1", "--type", events.RolesChanged); code != ExitOK || strings.Count(out, "\n") != 8 {
		t.Errorf("events: exit %d\n%s", code, out)
	}
	if code, out, _ := run(t, "__complete", "task", "roles", "t1", "--reset", ""); code != ExitOK || !strings.HasPrefix(out, "coordinator\nbuilder\n") {
		t.Errorf("--reset completion: %q", out)
	}
	if code, out, _ := run(t, "__complete", "task", "roles", "t1", "--profile", ""); code != ExitOK || !strings.HasPrefix(out, "agy\n") {
		t.Errorf("--profile completion: %q", out)
	}
	if code, out, _ := run(t, "__complete", "task", "roles", ""); code != ExitOK || !strings.HasPrefix(out, "t1\n") {
		t.Errorf("task completion: %q", out)
	}
}

func TestTaskRolesPerRoleFlags(t *testing.T) {
	dir := rolesTask(t)
	recorded := func() config.RoleOverrides {
		t.Helper()
		f, err := task.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		return f.Roles
	}
	for _, tc := range []struct {
		name        string
		short, long []string
	}{
		{"one role", []string{"--builder", "agy,pro,low"},
			[]string{"--role", "builder.harness=agy", "--role", "builder.model=pro", "--role", "builder.effort=low"}},
		{"a moved role loses its model", []string{"--builder", "agy"}, []string{"--role", "builder.harness=agy"}},
		{"with the other flags, in the fixed order",
			[]string{"--role", "reviewer.effort=max", "--reviewer", ",pro,low", "--explorer", ",flash", "--reset", "reviewer", "--profile", "agy"},
			[]string{"--profile", "agy", "--reset", "reviewer", "--role", "explorer.model=flash", "--role", "reviewer.model=pro", "--role", "reviewer.effort=max"}},
	} {
		var outs []string
		var roles []config.RoleOverrides
		for _, flags := range [][]string{tc.short, tc.long} {
			// Where each case starts: a builder in Claude Code with a model of its own.
			if code, _, errOut := run(t, "task", "roles", "t1", "--profile", "test", "--role", "builder.model=sonnet"); code != ExitOK {
				t.Fatal(errOut)
			}
			before := recorded()
			code, out, errOut := run(t, append([]string{"task", "roles", "t1"}, flags...)...)
			if code != ExitOK || !strings.Contains(out, " -> ") || reflect.DeepEqual(before, recorded()) {
				t.Errorf("%s, %q: exit %d, stdout %q, stderr %q", tc.name, flags, code, out, errOut)
			}
			outs, roles = append(outs, out), append(roles, recorded())
		}
		if outs[0] != outs[1] || !reflect.DeepEqual(roles[0], roles[1]) {
			t.Errorf("%s: recorded %v, want %v; stdout\n%s\nwant\n%s", tc.name, roles[0], roles[1], outs[0], outs[1])
		}
	}

	before := testutil.Tree(t, dir)
	if code, out, _ := run(t, "task", "roles", "t1"); code != ExitOK || !strings.HasPrefix(out, "task t1, profile agy, ") {
		t.Errorf("without flags: exit %d, stdout %q", code, out)
	}
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--reviewer", ""}, ExitUsage, `mh: --reviewer "": want <harness>`},
		{[]string{"--reset", "builder", "--builder", "a,b,c,d"}, ExitUsage, `mh: --builder "a,b,c,d": want <harness>`},
		{[]string{"--builder", "agy", "--verbose"}, ExitUsage,
			"mh: --verbose only shows the roles; use it without --profile, --reset, --coordinator, --builder, --explorer, --reviewer and --role\n"},
		{[]string{"--reviewer", "gone"}, ExitFailure, "mh: "},
	} {
		if code, out, errOut := run(t, append([]string{"task", "roles", "t1"}, tc.args...)...); code != tc.code || out != "" || !strings.HasPrefix(errOut, tc.want) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
	if !maps.Equal(before, testutil.Tree(t, dir)) {
		t.Error("showing or refusing changed the task folder")
	}
}

func TestTaskRolesRefuses(t *testing.T) {
	dir := rolesTask(t)
	before := testutil.Tree(t, dir)
	const suffix = " (nothing was changed)\n"
	refused := func(name, want string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"task", "roles", "t1"}, args...)...)
		if code != ExitFailure || out != "" || !strings.Contains(errOut, want) || !strings.HasSuffix(errOut, suffix) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want %q", name, code, out, errOut, want)
		}
		if !maps.Equal(before, testutil.Tree(t, dir)) {
			t.Errorf("%s: the task folder changed", name)
		}
	}
	for _, args := range [][]string{{"--profile", ""}, {"--reset", "boss"}, {"--reset", ""}, {"--role", "builder.timeout=1h"}, {"--role", "model=opus"}, {"--set", "x", "--reset", "builder"}} {
		if code, out, errOut := run(t, append([]string{"task", "roles", "t1"}, args...)...); code != ExitUsage || out != "" || !strings.Contains(errOut, args[0]) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	refused("unknown profile", `no profile named "nope"; want one of agy`, "--profile", "nope")
	refused("invalid", `no harness named "gone"`, "--role", "reviewer.harness=gone")
	refused("a reviewer's model", `for another model, set roles.reviewer.run_as = "process"`, "--role", "reviewer.harness=", "--role", "reviewer.model=opus[1m]")
	refused("invalid config", "invalid config:", "--reset", "builder", "--set", "runner.kind=nope")
	if code, _, errOut := run(t, "task", "roles", "nope", "--reset", "builder"); code != ExitFailure || !strings.HasSuffix(errOut, suffix) {
		t.Errorf("unknown task: exit %d, stderr %q", code, errOut)
	}
	for _, role := range []string{"builder", "explorer", "reviewer"} {
		t.Setenv("MH_ROLE", role)
		// Before it checks the flags.
		if code, out, errOut := run(t, "task", "roles", "t1", "--role", "reviewer.effort=low", "--reset", "boss"); code != ExitFailure || out != "" || !strings.Contains(errOut, "mh task roles is refused for the "+role) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", role, code, out, errOut)
		}
	}
	if !maps.Equal(before, testutil.Tree(t, dir)) {
		t.Error("a role's process changed the task folder")
	}
	t.Setenv("MH_ROLE", "coordinator")
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "reviewer.effort=low"); code != ExitOK {
		t.Errorf("as the coordinator: exit %d, stderr %q", code, errOut)
	}
}

func TestTaskRolesLiveCoordinator(t *testing.T) {
	dir := rolesTask(t)
	pid, stop := testutil.Sleeper(t)
	recordCoordinator(t, dir, pid, "")
	sessiontest.Put(t, dir, "extra", session.RoleExtra, os.Getpid())
	toAgy := []string{"task", "roles", "t1", "--role", "coordinator.harness=agy"}
	refused := func(process string) {
		t.Helper()
		want := "mh: the coordinator of t1 is running in claude-code (" + process + "), so its harness can't change; run mh task stop t1, then this command again, then mh task run t1 (nothing was changed)\n"
		if code, out, errOut := run(t, toAgy...); code != ExitFailure || out != "" || errOut != want {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", process, code, out, errOut)
		}
	}
	refused(fmt.Sprintf("process %d", pid))
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "coordinator.model=sonnet", "--role", "coordinator.effort=low"); code != ExitOK || errOut != "" {
		t.Errorf("model and effort: exit %d, stderr %q", code, errOut)
	}
	stop()
	sessiontest.Put(t, dir, "coord", session.RoleCoordinator, 0)
	refused("unknown process")
	if code, _, errOut := run(t, "task", "stop", "--force", "t1"); code != ExitFailure || !strings.Contains(errOut, "inside session extra") {
		t.Fatalf("task stop: exit %d, stderr %q", code, errOut)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".mh", "sessions")); err != nil {
		t.Fatal(err)
	}
	// Only the coordinator counts, not another session.
	sessiontest.Put(t, dir, "extra", session.RoleExtra, os.Getpid())
	if code, _, errOut := run(t, toAgy...); code != ExitOK || strings.Contains(errOut, "warning") {
		t.Errorf("without a coordinator: exit %d, stderr %q", code, errOut)
	}
}

func TestTaskRolesTellsCoordinator(t *testing.T) {
	dir := rolesTask(t)
	caller := startHarness(t)
	pid, _ := testutil.Sleeper(t)
	const applies = "changes to other roles apply from their next run"
	marked := func() bool {
		t.Helper()
		r, err := session.Load(dir, "coord")
		if err != nil {
			t.Fatal(err)
		}
		return r.RolesChanged
	}
	change := func(want, wantErr string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"task", "roles", "t1", "--role"}, args...)...)
		if code != ExitOK || !strings.HasSuffix(out, want) || errOut != wantErr {
			t.Errorf("%q: exit %d, stdout\n%s\nstderr %q, want %q and %q", args, code, out, errOut, want, wantErr)
		}
	}

	// An ended session can be reopened. Nothing is said about it.
	earlier := func(want bool) {
		t.Helper()
		var was bool
		err := session.Update(dir, "earlier", func(r *session.Record, _ bool) (bool, error) {
			was = r.RolesChanged
			r.Role, r.RolesChanged = session.RoleCoordinator, false
			r.End("prompt_input_exit", time.Now())
			return true, nil
		})
		if err != nil || was != want {
			t.Errorf("the ended session was marked: %v, want %v; %v", was, want, err)
		}
	}
	earlier(false)
	change("\n"+applies+"\n", "", "builder.model=opus")
	earlier(true)

	recordCoordinator(t, dir, pid, "")
	change("the next time it starts: mh task run t1\n", "", "coordinator.model=sonnet")
	change("nothing to change\n", "", "coordinator.model=sonnet")
	change("every role runs as before\n", "", "explorer.effort=")
	if marked() {
		t.Error("a change that isn't in its instructions marked the coordinator")
	}
	earlier(false)
	change("\n"+applies+"; the running coordinator is told to load its instructions again, at its next prompt or when its turn ends\n", "", "builder.model=sonnet")
	if !marked() {
		t.Error("the coordinator isn't marked")
	}
	recordCoordinator(t, dir, caller.PID, "")
	if code, _, errOut := run(t, "role", "coordinator", "--task", "t1", "--phase", "design"); code != ExitOK || !marked() {
		t.Errorf("mh role --phase: exit %d, stderr %q, marked %v", code, errOut, marked())
	}
	if code, _, errOut := run(t, "role", "coordinator", "--task", "t1"); code != ExitOK || marked() {
		t.Errorf("mh role: exit %d, stderr %q, marked %v", code, errOut, marked())
	}

	// The coordinator itself, whose process runs mh.
	earlier(true)
	change("\n"+applies+"\n"+session.RolesNotice+"\n", "", "builder.model=haiku")
	earlier(true)
	change("\n}\n", "mh: note: "+session.RolesNotice+"\n", "builder.model=sonnet", "--json")
	change("the next time it starts: mh task run t1\n", "", "coordinator.model=opus")
	if marked() {
		t.Error("the coordinator is marked, though it ran the command")
	}

	recordCoordinator(t, dir, pid, "")
	change("\n}\n", "", "builder.model=haiku", "--json")
	if !marked() {
		t.Error("--json: the coordinator isn't marked")
	}

	// The roles are saved by then, so this is only a warning.
	if err := clearRolesChanged(dir, "coord"); err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(dir, ".mh", "sessions")
	if err := os.RemoveAll(filepath.Join(sessions, "lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(sessions, "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, "task", "roles", "t1", "--role", "builder.model=sonnet")
	if code != ExitOK || !strings.HasSuffix(out, "\n"+applies+"\n") || !strings.HasPrefix(errOut, "mh: warning: telling the coordinator's sessions: ") {
		t.Errorf("no lock: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestTaskRolesAgentPane(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	socket := "--set=runner.tmux.socket=" + sock
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", socket); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	waitCalls(t, log, 1)
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")

	roles := func(args ...string) (int, string, string) {
		return run(t, append([]string{"task", "roles", "t1", socket}, args...)...)
	}
	want := "mh: sleep is running in the coordinator's pane, so the coordinator's harness can't change; end it, then run this command again, then mh task run t1 (nothing was changed)\n"
	if code, out, errOut := roles("--role", "coordinator.harness=agy"); code != ExitFailure || out != "" || errOut != want {
		t.Errorf("busy pane: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, errOut := roles("--role", "coordinator.model=sonnet"); code != ExitOK || errOut != "" {
		t.Errorf("busy pane, only the model: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := roles("--role", "coordinator.harness=agy", "--set=runner.kind=terminal"); code != ExitOK {
		t.Errorf("the terminal runner has no pane: exit %d, stderr %q", code, errOut)
	}
	tmuxOutput(t, sock, "send-keys", "-t", agent, "C-c")
	waitShell(t, sock, agent)
	if code, _, errOut := roles("--role", "coordinator.harness=claude-code"); code != ExitOK || errOut != "" {
		t.Errorf("idle pane: exit %d, stderr %q", code, errOut)
	}

	// A tmux that doesn't work isn't in the way.
	bin := t.TempDir()
	writeTestFile(t, filepath.Join(bin, "tmux"), "#!/bin/sh\necho broken >&2\nexit 3\n")
	if err := os.Chmod(filepath.Join(bin, "tmux"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if code, _, errOut := roles("--role", "coordinator.harness=agy"); code != ExitOK || !strings.Contains(errOut, "mh: warning: looking for the task's window: ") {
		t.Errorf("broken tmux: exit %d, stderr %q", code, errOut)
	}
	if b, err := os.ReadFile(filepath.Join(tasks, "t1", ".mh", "task.toml")); err != nil || !strings.Contains(string(b), `harness = "agy"`) {
		t.Errorf("task.toml: %v\n%s", err, b)
	}
}

func TestTaskRolesRemovesFiles(t *testing.T) {
	dir := rolesTask(t)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := launch.WriteTaskFiles(context.Background(), l, harness.Launch{Task: "t1", TaskDir: dir, Version: "0.1"}); err != nil {
		t.Fatal(err)
	}
	builder := filepath.Join(dir, ".claude", "agents", "mh-builder.md")
	writeTestFile(t, builder, "mine")
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "coordinator.model=sonnet"); code != ExitOK || errOut != "" {
		t.Errorf("another model: exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude", "settings.json")); err != nil {
		t.Errorf("another model removed the files: %v", err)
	}
	code, _, errOut := run(t, "task", "roles", "t1", "--profile", "agy")
	if code != ExitOK || strings.Count(errOut, "\n") != 1 || !strings.HasPrefix(errOut, "mh: warning: ") || !strings.Contains(errOut, builder) {
		t.Errorf("another harness: exit %d, stderr %q", code, errOut)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, ".claude")); err != nil || len(entries) != 1 {
		t.Errorf(".claude has %v, %v", entries, err)
	}
	if entries, err := os.ReadDir(filepath.Dir(builder)); err != nil || len(entries) != 1 {
		t.Errorf(".claude/agents has %v, %v", entries, err)
	}
}

// coordinatorGone returns a task.toml with an unknown harness for the coordinator
// in the task's own roles, and not in its copy of the default profile.
func coordinatorGone(t *testing.T, text string) string {
	t.Helper()
	own := regexp.MustCompile(`(\[roles\.coordinator\]\s+harness = )"claude-code"`)
	if !own.MatchString(text) {
		t.Fatalf("no harness in %s", text)
	}
	return own.ReplaceAllString(text, `${1}"gone"`)
}

// The recorded roles may no longer fit the config.
func TestTaskRolesInvalid(t *testing.T) {
	dir := rolesTask(t)
	path := filepath.Join(dir, ".mh", "task.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, coordinatorGone(t, string(b)))
	const problem = `"gone" can't run the coordinator`
	for _, tc := range []struct{ args, out string }{
		{"", "task t1, no profile, default profile test\n\nROLE         HARNESS  MODEL "},
		{"--verbose", "task t1, no profile, default profile test\n\ncoordinator: gone, "},
		{"--json", "{\n  \"task\": \"t1\","},
		{"--reset=builder", "nothing to change\n"},
		{"--role=builder.effort=low", ""},
	} {
		code, out, errOut := run(t, strings.Fields("task roles t1 "+tc.args)...)
		if code != ExitFailure || !strings.HasPrefix(out, tc.out) || (tc.out == "") != (out == "") || !strings.Contains(errOut, problem) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
	}
	code, out, errOut := run(t, "task", "roles", "t1", "--reset", "coordinator")
	if code != ExitOK || !strings.HasPrefix(out, "coordinator: gone, ") || !strings.Contains(errOut, `mh: warning: mh can't run a coordinator in harness "gone"`) {
		t.Errorf("repair: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, errOut := run(t, "task", "roles", "t1"); code != ExitOK || errOut != "" {
		t.Errorf("repaired: exit %d, stderr %q", code, errOut)
	}
}
