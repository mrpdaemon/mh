package doctor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestConfigDoesNotParse(t *testing.T) {
	e, _ := setup(t, "[runner\n")
	findings := run()
	got := in(findings, "config")
	if len(got) != 1 || !strings.HasPrefix(got[0], "fail files: "+e.ConfigFile+": toml: line ") ||
		!strings.Contains(got[0], "(the checks that need the config were skipped)") {
		t.Errorf("config: %q", got)
	}
	if got := in(findings, "tools"); len(got) != 1 || !strings.HasPrefix(got[0], "ok git: ") {
		t.Errorf("tools: %q", got)
	}
	if got := in(findings, "hooks"); len(got) != 1 || !strings.HasPrefix(got[0], "ok mh: ") {
		t.Errorf("hooks: %q", got)
	}
	if len(findings) != 3 {
		t.Errorf("findings: %+v", findings)
	}

	t.Setenv("MH_CONFIG", filepath.Join(e.Root, "missing.toml"))
	if got := in(run(), "config"); len(got) != 1 || !strings.HasPrefix(got[0], "fail files: MH_CONFIG: ") {
		t.Errorf("without the $MH_CONFIG file: %q", got)
	}
}

func TestConfigFiles(t *testing.T) {
	e, _ := setup(t, "")
	testutil.NoProfile(t, e)
	testutil.Unsetenv(t, "MH_CONFIG") // that file has to exist
	repos := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "repos.toml")
	sets := []string{"roles.profile=p", "profiles.p.roles.coordinator.harness=claude-code"}
	check := func(want string) {
		t.Helper()
		if got := in(run(sets...), "config")[0]; got != "ok files: "+want {
			t.Errorf("%s\nwant %s", got, want)
		}
	}
	check("~/.config/mh/config.toml is valid")
	write(t, repos, "")
	check("~/.config/mh/config.toml and config.d/ are valid")
	remove(t, e.ConfigFile)
	check("config.d/ is valid; there's no ~/.config/mh/config.toml")
	remove(t, repos)
	check("there are no config files yet; mh init writes them")
}

func TestNoDefaultProfile(t *testing.T) {
	_, bin := setupOwn(t, "[profiles.quick.roles.reviewer]\nharness = \"fx\"\n")
	for _, name := range []string{"claude", "agy", "fx"} {
		remove(t, filepath.Join(bin, name))
	}
	const message = "fail roles.profile: the config has no default profile; run mh init to create one"
	for _, tc := range []struct {
		sets      []string
		from, fix string
	}{
		{nil, "", "mh init"},
		{[]string{"roles.profile="}, " (from --set)", "correct it in --set"}, // mh init doesn't read it
	} {
		findings := run(tc.sets...)
		if got, want := in(findings, "config")[0], message+tc.from+" ["+tc.fix+"]"; got != want {
			t.Errorf("config: %s\nwant    %s", got, want)
		}
		if got, want := in(findings, "roles"), []string{"warn roles: not checked, since there's no default profile [" + tc.fix + "]"}; !slices.Equal(got, want) {
			t.Errorf("roles: %q\nwant   %q", got, want)
		}
		if got := in(findings, "tools"); len(got) != 2 || !strings.HasPrefix(got[0], "ok git: ") || !strings.HasPrefix(got[1], "ok tmux: ") {
			t.Errorf("tools: %q", got)
		}
	}
}

func TestConfigIsInvalid(t *testing.T) {
	e, _ := setup(t, `
bogus = 1
[runner]
kind = "screen"
`, "reviewer.harness=nope")
	more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "more.toml")
	write(t, more, "[tracker]\nkind = \"jira\"\n")
	findings := run("branch.standalone_template=")
	wantIn(t, findings, "config",
		"fail branch.standalone_template: must not be empty (from --set) [correct it in --set]",
		`fail tracker.kind: "jira" must be one of none, linear, github (from `+more+`) [correct it in ~/.config/mh/config.d/more.toml]`,
		`fail runner.kind: "screen" must be one of tmux, terminal (from `+e.ConfigFile+`) [correct it with mh config edit]`,
		`fail profiles.test.roles.reviewer.harness: no harness named "nope" (from `+testutil.ProfileFile(e)+`) [correct it`+inProfile+`]`,
		"warn bogus: "+e.ConfigFile+": unknown key bogus [correct or remove it]",
		"ok aliases: none names another alias",
		"ok task repos: no active tasks")
	// The other groups run on what's valid.
	if got := in(findings, "tools"); len(got) != 2 || !strings.HasPrefix(got[0], "ok git: ") || !strings.HasPrefix(got[1], "ok claude: ") {
		t.Errorf("tools: %q", got)
	}
	if got := in(findings, "prompts"); len(got) != 10 {
		t.Errorf("prompts: %q", got)
	}
}

func TestTrackersAreInvalid(t *testing.T) {
	e, _ := setup(t, `
[trackers.work]
kind = "jira"
id_pattern = "["
url_template = "https://linear.app/<ws>/issue"
[repos.app]
path = "/nonexistent/app"
tracker = "nope"
`)
	more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "more.toml")
	write(t, more, "[trackers.default]\n[trackers.\"a b\"]\nkind = \"none\"\n")
	const byEdit, inMore, inSet = " [correct it with mh config edit]", " [correct it in ~/.config/mh/config.d/more.toml]", " (from --set) [correct it in --set]"
	mine := " (from " + e.ConfigFile + ")" + byEdit
	wantIn(t, run("trackers.-x.kind=none"), "config",
		"fail trackers.-x: invalid tracker name; use letters, digits, '.', '_' and '-'"+inSet,
		`fail trackers."a b": invalid tracker name; use letters, digits, '.', '_' and '-' (from `+more+")"+inMore,
		`fail trackers.default: the name is reserved: "default" stands for [tracker] (from `+more+")"+inMore,
		`fail trackers.work.kind: "jira" must be one of none, linear, github`+mine,
		`fail trackers.work.id_pattern: invalid regular expression "["`+mine,
		"fail trackers.work.url_template: must contain {id}"+mine,
		`fail repos.app.tracker: no tracker named "nope"; the config has default, -x, a b, work`+mine,
		"ok aliases: none names another alias",
		"ok task repos: no active tasks")
}

// A key that the tracker's kind doesn't use is only a warning, and only if it's set.
func TestIgnoredTrackerKeys(t *testing.T) {
	e, _ := setup(t, `
[tracker]
kind = "github"
default_team = "ABC"
id_pattern = "ABC-[0-9]+"
default_repo = "acme/app"
[trackers.gh]
kind = "github"
[trackers.old]
default_repo = "acme/app"
[trackers.work]
kind = "linear"
default_team = "XYZ"
url_template = "https://linear.app/<ws>/issue/{id}"
`)
	more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "more.toml")
	write(t, more, "[tracker]\nurl_template = \"https://linear.app/<ws>/issue/{id}\"\n")
	rest := []string{"ok aliases: none names another alias", "ok task repos: no active tasks"}
	const valid = "ok files: ~/.config/mh/config.toml and config.d/ are valid"
	wantIn(t, run("trackers.work.default_repo=acme/lib"), "config", append([]string{valid,
		`warn tracker: a tracker of kind "github" ignores default_team, id_pattern and url_template ` +
			"[remove tracker.default_team and tracker.id_pattern with mh config edit; tracker.url_template in ~/.config/mh/config.d/more.toml]",
		`warn trackers.old: a tracker of kind "none" ignores default_repo [remove trackers.old.default_repo with mh config edit]`,
		`warn trackers.work: a tracker of kind "linear" ignores default_repo [remove trackers.work.default_repo in --set]`,
	}, rest...)...)

	remove(t, more)
	write(t, e.ConfigFile, "[tracker]\nkind = \"jira\"\ndefault_repo = \"acme/app\"\n")
	for _, line := range in(run(), "config") {
		if strings.Contains(line, "ignores") {
			t.Errorf("an unknown kind: %s", line)
		}
	}
}

func TestSeveralDefaultRepos(t *testing.T) {
	setup(t, `
[tracker]
kind = "github"
default_repo = "acme/app"
[trackers.lib]
kind = "github"
default_repo = "Acme/App"
[trackers.site]
kind = "github"
`)
	warnings := func(sets ...string) []string {
		return slices.DeleteFunc(in(run(sets...), "config"), func(line string) bool { return !strings.HasPrefix(line, "warn ") })
	}
	if got := warnings(); len(got) != 0 {
		t.Errorf("one repo: %q", got)
	}
	const want = "warn default_repo: mh refuses '#12', since it could be acme/app#12 (tracker.default_repo) or acme/site#12 (trackers.site.default_repo) " +
		"[keep only one of these default repos, or write such issues in full, as 'owner/repo#12']"
	if got := warnings("trackers.site.default_repo=acme/site"); !slices.Equal(got, []string{want}) {
		t.Errorf("two repos: %q", got)
	}
	if got := warnings("trackers.site.default_repo=nope"); len(got) != 0 {
		t.Errorf("one of them invalid: %q", got)
	}
}

func TestOldRunnerName(t *testing.T) {
	e, _ := setup(t, "[runner]\nkind = \"foreground\"\n")
	const warning = `warn runner.kind: "foreground" is the old name of "terminal" [set it to "terminal" `
	rest := []string{"ok aliases: none names another alias", "ok task repos: no active tasks"}
	wantIn(t, run(), "config", append([]string{warning + "with mh config edit]"}, rest...)...)
	valid := []string{"ok files: ~/.config/mh/config.toml and config.d/ are valid"}
	wantIn(t, run("runner.kind=terminal"), "config", append(valid, rest...)...)

	more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "more.toml")
	write(t, more, "[runner]\nkind = \"foreground\"\n")
	wantIn(t, run(), "config", append([]string{warning + "in ~/.config/mh/config.d/more.toml]"}, rest...)...)
	t.Setenv("MH_SET", "runner.kind=foreground")
	wantIn(t, run(), "config", append([]string{warning + "in MH_SET]"}, rest...)...)
}

func TestRenamedKeys(t *testing.T) {
	e, _ := setup(t, "[runner]\nsplit = \"stacked\"\n[[runner.pinned]]\nname = \"a\"\n")
	wantIn(t, run("runner.layout=single"), "config",
		"warn runner.split: "+e.ConfigFile+": runner.split is now runner.tmux.split; the old name has no effect [rename or remove it]",
		"warn runner.pinned: "+e.ConfigFile+": runner.pinned is now runner.tmux.pinned; the old name has no effect [rename or remove it]",
		"warn runner.layout: --set: runner.layout is now runner.tmux.layout; the old name has no effect [rename or remove it]",
		"ok aliases: none names another alias",
		"ok task repos: no active tasks")
}

func TestConfigHasAnInvalidProfile(t *testing.T) {
	e, _ := setup(t, "[profiles.p.roles.coordinator]\nharness = \"nope\"\n[profiles.q.roles.explorer]\nmodel = \"flash\"\n")
	findings := run()
	wantIn(t, findings, "config",
		`fail profiles.p.roles.coordinator.harness: "nope" can't run the coordinator; interactive harnesses: agy, claude-code, fx, pi (from `+e.ConfigFile+`) [correct it with mh config edit]`,
		`fail profiles.q: the explorer can't be a subagent, since its model "flash" isn't a Claude model; Claude Code subagents take opus, sonnet, haiku, fable, or an ID like claude-<family>-…; for another model, set profiles.q.roles.explorer.run_as = "process" (roles.explorer.model = "flash" from profile q; roles.coordinator.harness = "claude-code" from profile test) [change profiles.q.roles.explorer.model with mh config edit or profiles.test.roles.coordinator.harness`+inProfile+`]`,
		"ok aliases: none names another alias",
		"ok task repos: no active tasks")
}

func TestTypesAreInvalid(t *testing.T) {
	e, _ := setup(t, "[types.development]\nprofile = \"nope\"\n[types.audit]\nprofile = \"test\"\n")
	from := " (from " + e.ConfigFile + ") [correct it with mh config edit]"
	wantIn(t, run(), "config",
		`fail types.audit: unknown type of task "audit"; the types are: development, review`+from,
		`fail types.development.profile: no profile named "nope"; want one of test`+from,
		"ok aliases: none names another alias",
		"ok task repos: no active tasks")
}

func TestInvalidPathsAreLeftOut(t *testing.T) {
	setup(t, "[paths]\ntasks_dir = \"tasks\"\nroles_dir = \"roles\"\n")
	t.Chdir(t.TempDir())
	write(t, "roles/nobody.md", "x") // a relative path must not be read
	write(t, "tasks", "not a folder")
	findings := run()
	got := in(findings, "config")
	if len(got) != 3 || !strings.HasPrefix(got[0], "fail paths.tasks_dir: ") || !strings.HasPrefix(got[1], "fail paths.roles_dir: ") {
		t.Errorf("config: %q", got)
	}
	wantIn(t, findings, "tasks", "warn tasks: not checked, since mh can't list them [correct paths.tasks_dir]")
	wantIn(t, findings, "prompts", "warn prompts: not checked, since paths.roles_dir isn't valid [correct paths.roles_dir]")
}

func TestAliases(t *testing.T) {
	setup(t, `
[models]
fast = "sonnet"
quick = "fast"
self = "self"
other = "self"
`)
	got := in(run(), "config")
	if len(got) != 3 || got[1] != `warn models.quick: "fast" is an alias too, for "sonnet", but mh resolves only one: it uses "fast" as the model [set models.quick to the name of a model]` {
		t.Errorf("config: %q", got)
	}

	setup(t, "[models]\nfast = {id = \"sonnet\"}\nquick = {id = \"fast\"}\n")
	if got, want := line(t, run(), "config", "models.quick.id"), `warn models.quick.id: "fast" is an alias too, for "sonnet", but mh resolves only one: it uses "fast" as the model [set models.quick.id to the name of a model]`; got != want {
		t.Errorf("alias table: %s\nwant %s", got, want)
	}
}

func TestAliasesOfAliasesWithNeeds(t *testing.T) {
	const services = "[services.a]\ncheck = \"true\"\n[services.b]\ncheck = \"true\"\n[models]\n"
	const one = " is an alias too, but mh resolves only one: it uses "
	for _, tt := range []struct{ name, models, want string }{
		{"default alias", `opus = {id = "opus", needs = ["b", "a"]}`,
			`warn models.strongest: "opus"` + one + `"opus" as the model, without the services that the alias needs: b, a [set models.strongest.id to "opus", and models.strongest.needs to ["b", "a"]]`},
		{"table", "m = {id = \"m\", needs = [\"a\", \"b\"]}\nx = {id = \"m\", needs = [\"b\"]}",
			`warn models.x.id: "m"` + one + `"m" as the model, without the services that the alias needs: a [set models.x.id to "m", and models.x.needs to ["b", "a"]]`},
		{"other model", "m = {id = \"n\", needs = [\"a\"]}\nx = \"m\"",
			`warn models.x: "m" is an alias too, for "n", but mh resolves only one: it uses "m" as the model, without the services that the alias needs: a [set models.x.id to the name of a model, and models.x.needs to ["a"]]`},
		{"other model, table", "m = {id = \"n\", needs = [\"a\"]}\nx = {id = \"m\"}",
			`warn models.x.id: "m" is an alias too, for "n", but mh resolves only one: it uses "m" as the model, without the services that the alias needs: a [set models.x.id to the name of a model, and models.x.needs to ["a"]]`},
		{"same needs", "m = {id = \"m\", needs = [\"a\"]}\nx = {id = \"m\", needs = [\"b\", \"a\"]}", "ok aliases: none names another alias"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setup(t, services+tt.models+"\n")
			if got := in(run(), "config"); len(got) != 3 || got[1] != tt.want {
				t.Errorf("config: %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestTaskRepos(t *testing.T) {
	e, _ := setup(t, "[repos.app]\n")
	newTask(t, e, "a", task.File{Worktrees: []task.Worktree{{Dir: "app", Repo: "app"}}})
	if got := in(run(), "config"); got[len(got)-1] != "ok task repos: every active task's repos are registered" {
		t.Errorf("config: %q", got)
	}

	newTask(t, e, "b", task.File{Worktrees: []task.Worktree{{Dir: "app", Repo: "app"}, {Dir: "lib", Repo: "lib"}, {Dir: "lib-2", Repo: "lib"}}})
	newTask(t, e, "c", task.File{Worktrees: []task.Worktree{{Dir: "lib", Repo: "lib"}}})
	newTask(t, e, ".archived-tasks/d", task.File{Worktrees: []task.Worktree{{Dir: "old", Repo: "old"}}})
	write(t, filepath.Join(e.Home, "Code", "tasks", "broken", ".mh", "task.toml"), "schema = ")
	if got := in(run(), "config"); len(got) != 3 || got[2] != "fail repo lib: not registered, but used by task b and c [mh repo add <path> --name lib]" {
		t.Errorf("config: %q", got)
	}

	tasks := filepath.Join(e.Home, "Code", "tasks")
	if err := os.RemoveAll(tasks); err != nil {
		t.Fatal(err)
	}
	write(t, tasks, "not a folder")
	if got := in(run(), "config"); len(got) != 3 || !strings.HasPrefix(got[2], "fail task repos: can't list the tasks: ") {
		t.Errorf("config: %q", got)
	}
}
