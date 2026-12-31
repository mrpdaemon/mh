package doctor

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestTools(t *testing.T) {
	const agyInstead = ", or change profiles.test.roles.reviewer.harness]"
	for _, tc := range []struct {
		name  string
		cfg   string
		role  string            // a setting of the default profile, if not empty
		tools map[string]string // script bodies; "" removes the tool
		want  []string
	}{
		{"all fine", "", "", nil, []string{
			"ok git: 2.40.1 (needs 2.38)", "ok tmux: 3.4 (needs 3.0)", "ok claude: 2.1.400 (needs 2.1.357)", "ok agy: 1.7.0 (needs 1.6.2)",
		}},
		{"missing", "", "", map[string]string{"git": "", "tmux": "", "agy": ""}, []string{
			"fail git: not found on PATH; needed by every task [install git 2.38 or later]",
			`fail tmux: not found on PATH; needed by the tmux runner [install tmux 3.0 or later, or set runner.kind to "terminal"]`,
			"ok claude: 2.1.400 (needs 2.1.357)",
			"fail agy: not found on PATH; needed by the reviewer [install agy 1.6.2 or later" + agyInstead,
		}},
		{"too old", "", "", map[string]string{"git": "echo git version 2.9.5", "tmux": "echo tmux 2.9a", "claude": "echo 2.1.356", "agy": "echo 1.6.1"}, []string{
			"fail git: 2.9.5 is older than the 2.38 that mh needs; needed by every task [upgrade to git 2.38 or later]",
			`fail tmux: 2.9 is older than the 3.0 that mh needs; needed by the tmux runner [upgrade to tmux 3.0 or later, or set runner.kind to "terminal"]`,
			"fail claude: 2.1.356 is older than the 2.1.357 that mh needs; needed by the coordinator [upgrade to Claude Code 2.1.357 or later, or change profiles.test.roles.coordinator.harness]",
			"fail agy: 1.6.1 is older than the 1.6.2 that mh needs; needed by the reviewer [upgrade to agy 1.6.2 or later" + agyInstead,
		}},
		{"no version, or doesn't run", "", "", map[string]string{"tmux": "echo tmux master", "agy": "echo 1.7.0; echo broken >&2; echo more >&2; exit 3"}, []string{
			"ok git: 2.40.1 (needs 2.38)",
			`warn tmux: can't find a version in what tmux -V prints: "tmux master" [check that it's tmux 3.0 or later]`,
			"ok claude: 2.1.400 (needs 2.1.357)",
			"fail agy: agy --version failed: exit status 3: broken; needed by the reviewer [install a working agy 1.6.2 or later" + agyInstead,
		}},
		{"tools not in use", "runner.kind = \"terminal\"\n", "reviewer.harness=claude-code", map[string]string{"tmux": "", "agy": ""}, []string{
			"ok git: 2.40.1 (needs 2.38)", "ok claude: 2.1.400 (needs 2.1.357)",
		}},
		{"mh itself and a private socket", "runner.tmux.socket = \"s\"\n", "reviewer.harness=fake", map[string]string{"tmux": `[ "$*" = "-L s -V" ] && echo tmux 3.1`}, []string{
			"ok git: 2.40.1 (needs 2.38)", "ok tmux: 3.1 (needs 3.0)", "ok claude: 2.1.400 (needs 2.1.357)",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, bin := setup(t, tc.cfg)
			if tc.role != "" {
				testutil.SetProfile(t, e, tc.role)
			}
			script(t, bin, "git", "echo git version 2.40.1")
			for name, body := range tc.tools {
				if body == "" {
					remove(t, filepath.Join(bin, name))
				} else {
					script(t, bin, name, body)
				}
			}
			wantIn(t, run(), "tools", tc.want...)
		})
	}
}

// fx is ok whatever its version, and says the one the adapter was tested with.
func TestFxTool(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string // "" removes fx
		want string
	}{
		{"same", "echo 0.0.21", "ok fx: 0.0.21 (the adapter was tested with 0.0.21)"},
		{"older", "echo 0.0.20", "ok fx: 0.0.20 (the adapter was tested with 0.0.21)"},
		{"newer", "echo 0.0.23", "ok fx: 0.0.23 (the adapter was tested with 0.0.21)"},
		{"dev", "echo '0.0.21-3653e26 (dev)'", "ok fx: 0.0.21-3653e26 (dev) (the adapter was tested with 0.0.21; its hooks with the dev build 0.0.21-3653e26)"},
		{"missing", "", "fail fx: not found on PATH; needed by the reviewer [install fx, or change profiles.test.roles.reviewer.harness]"},
		{"no version", "echo fx master", `warn fx: can't find a version in what fx --version prints: "fx master" [check that it's fx]`},
		{"doesn't run", "echo broken >&2; exit 3", "fail fx: fx --version failed: exit status 3: broken; needed by the reviewer [install a working fx, or change profiles.test.roles.reviewer.harness]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, bin := setup(t, "", "reviewer.harness=fx")
			if tc.body == "" {
				remove(t, filepath.Join(bin, "fx"))
			} else {
				script(t, bin, "fx", tc.body)
			}
			if got := toolLine(t, "fx"); got != tc.want {
				t.Error(got)
			}
		})
	}
}

// pi fails below its minimum, and says the version its adapter was tested with.
func TestPiTool(t *testing.T) {
	const instead = ", or change profiles.test.roles.reviewer.harness]"
	for _, tc := range []struct {
		name string
		body string // "" removes pi
		want string
	}{
		{"minimum", "echo 1.1.0", "ok pi: 1.1.0 (needs 1.1.0; the adapter was tested with 1.12.0)"},
		{"newer", "echo 1.12.0", "ok pi: 1.12.0 (needs 1.1.0; the adapter was tested with 1.12.0)"},
		{"older", "echo 1.0.0", "fail pi: 1.0.0 is older than the 1.1.0 that mh needs; needed by the reviewer [upgrade to pi 1.1.0 or later" + instead},
		{"missing", "", "fail pi: not found on PATH; needed by the reviewer [install pi 1.1.0 or later" + instead},
		{"no version", "echo pi master", `warn pi: can't find a version in what pi --version prints: "pi master" [check that it's pi 1.1.0 or later]`},
		{"doesn't run", "echo broken >&2; exit 3", "fail pi: pi --version failed: exit status 3: broken; needed by the reviewer [install a working pi 1.1.0 or later" + instead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, bin := setup(t, "", "reviewer.harness=pi")
			if tc.body == "" {
				remove(t, filepath.Join(bin, "pi"))
			} else {
				script(t, bin, "pi", tc.body)
			}
			if got := toolLine(t, "pi"); got != tc.want {
				t.Error(got)
			}
		})
	}
}

// A coordinator needs a later pi than the other roles.
func TestPiToolForACoordinator(t *testing.T) {
	const (
		coordinator = "coordinator.harness=pi"
		reviewer    = "reviewer.harness=pi"
		profile     = "profiles.p.roles.coordinator.harness = \"pi\"\n"
		tested      = "; the adapter was tested with 1.12.0)"
		upgrade     = " [upgrade to pi 1.8.0 or later"
	)
	only := []string{coordinator, "builder.harness=agy", "explorer.harness=agy"}
	both := append(slices.Clone(only), reviewer)
	inTask := config.RoleOverrides{"coordinator": {"harness": "pi"}}
	for _, tc := range []struct {
		name, cfg string
		settings  []string // of the default profile
		task      config.RoleOverrides
		version   string // "" removes pi
		want      string
	}{
		{"minimum", "", only, nil, "1.8.0", "ok pi: 1.8.0 (needs 1.8.0" + tested},
		{"older", "", only, nil, "1.7.9", "fail pi: 1.7.9 is older than the 1.8.0 that mh needs; needed by the coordinator" + upgrade + ", or change profiles.test.roles.coordinator.harness]"},
		{"missing", "", only, nil, "", "fail pi: not found on PATH; needed by the coordinator [install pi 1.8.0 or later, or change profiles.test.roles.coordinator.harness]"},
		{"no version", "", only, nil, "master", `warn pi: can't find a version in what pi --version prints: "master" [check that it's pi 1.8.0 or later]`},
		// Between the two, only the coordinator has a problem.
		{"with a reviewer", "", both, nil, "1.1.0", "fail pi: 1.1.0 is older than the 1.8.0 that mh needs; needed by the coordinator" + upgrade + ", or change profiles.test.roles.coordinator.harness]"},
		{"with a reviewer, too old for both", "", both, nil, "1.0.0", "fail pi: 1.0.0 is older than the 1.8.0 that mh needs; needed by the coordinator and the reviewer" + upgrade + ", or change profiles.test.roles.coordinator.harness and profiles.test.roles.reviewer.harness]"},
		{"in a task", "", []string{reviewer}, inTask, "1.7.9", "fail pi: 1.7.9 is older than the 1.8.0 that mh needs; needed by task fix's coordinator" + upgrade + "]"},
		{"in a profile", profile, nil, nil, "1.7.9", "warn pi: 1.7.9 is older than the 1.8.0 that mh needs; needed by profile p's coordinator" + upgrade + ", or change profiles.p.roles.coordinator.harness]"},
		{"with the others following it", "", []string{coordinator}, nil, "1.7.9", "fail pi: 1.7.9 is older than the 1.8.0 that mh needs; needed by the coordinator" + upgrade + ", or change profiles.test.roles.coordinator.harness]"},
		{"in a profile, with a reviewer", profile, []string{reviewer}, nil, "1.7.9", "warn pi: 1.7.9 is older than the 1.8.0 that mh needs; needed by profile p's coordinator" + upgrade + ", or change profiles.p.roles.coordinator.harness]"},
		{"in a profile, with a reviewer, too old for both", profile, []string{reviewer}, nil, "1.0.0", "fail pi: 1.0.0 is older than the 1.1.0 that mh needs; needed by the reviewer [upgrade to pi 1.1.0 or later, or change profiles.test.roles.reviewer.harness]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, bin := setup(t, tc.cfg, tc.settings...)
			if tc.version != "" {
				prints(t, bin, "pi", tc.version)
			}
			if tc.task != nil {
				newTask(t, e, "fix", task.File{Roles: tc.task})
			}
			if got := toolLine(t, "pi"); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

// toolLine returns the only tools finding about name.
func toolLine(t *testing.T, name string, sets ...string) string {
	t.Helper()
	var found []string
	for _, line := range in(run(sets...), "tools") {
		if _, rest, _ := strings.Cut(line, " "); strings.HasPrefix(rest, name+": ") {
			found = append(found, line)
		}
	}
	if len(found) > 1 {
		t.Errorf("several findings about %s: %q", name, found)
	}
	return strings.Join(found, "\n")
}

func TestWhoNeedsAHarness(t *testing.T) {
	const custom = `
[harnesses.other.headless]
argv = ["@nice", "other", "@model"]
prompt_via = "stdin"
groups = { nice = ["wrapper", "-n10"], model = ["-m", "{model}"] }
output = { format = "text" }
[profiles.p.roles.reviewer]
harness = "agy"
[profiles.q.roles.reviewer]
harness = "other"
[profiles.bad.roles.reviewer]
harness = "nope"
`
	e, bin := setup(t, custom, "reviewer.harness=claude-code")
	remove(t, filepath.Join(bin, "agy"))

	// Only profiles use them.
	if got := toolLine(t, "agy"); got != "warn agy: not found on PATH; needed by profile p's reviewer [install agy 1.6.2 or later, or change profiles.p.roles.reviewer.harness]" {
		t.Error(got)
	}
	if got := toolLine(t, "wrapper"); got != "warn wrapper: not found on PATH; needed by profile q's reviewer [install wrapper, or change profiles.q.roles.reviewer.harness]" {
		t.Error(got)
	}
	prints(t, bin, "agy", "1.0.0")
	if got := toolLine(t, "agy"); !strings.HasPrefix(got, "warn agy: 1.0.0 is older") {
		t.Error(got)
	}

	// A configured role.
	if got := toolLine(t, "wrapper", "roles.reviewer.harness=other"); !strings.HasPrefix(got, "fail wrapper: not found on PATH; needed by the reviewer [") {
		t.Error(got)
	}
	prints(t, bin, "wrapper", "no version")
	if got := toolLine(t, "wrapper"); got != "ok wrapper: found at "+filepath.Join(bin, "wrapper") {
		t.Error(got)
	}

	// An archived task doesn't count, an active one does.
	agy := config.RoleOverrides{"coordinator": {"harness": "agy"}, "builder": {"model": ""}, "explorer": {"model": ""}}
	newTask(t, e, ".archived-tasks/old", task.File{Roles: agy})
	if got := toolLine(t, "agy"); !strings.HasPrefix(got, "warn agy: ") {
		t.Error(got)
	}
	newTask(t, e, "fix", task.File{Roles: agy})
	if got := toolLine(t, "agy"); got != "fail agy: 1.0.0 is older than the 1.6.2 that mh needs; needed by task fix's coordinator [upgrade to agy 1.6.2 or later]" {
		t.Error(got)
	}
}

// A task is only named if it recorded the harness, since then changing the config doesn't help it.
func TestTasksThatPickTheirHarness(t *testing.T) {
	e, bin := setup(t, "")
	remove(t, filepath.Join(bin, "agy"))
	remove(t, filepath.Join(bin, "claude"))
	const reviewerOnly = "fail agy: not found on PATH; needed by the reviewer [install agy 1.6.2 or later, or change "

	newTask(t, e, "plain", task.File{}) // records only the coordinator's
	if got := toolLine(t, "agy"); got != reviewerOnly+"profiles.test.roles.reviewer.harness]" {
		t.Error(got)
	}
	if got := toolLine(t, "claude"); got != "fail claude: not found on PATH; needed by the coordinator and task plain's coordinator [install Claude Code 2.1.357 or later]" {
		t.Error(got)
	}

	newTask(t, e, "own", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "agy"}}})
	if got := toolLine(t, "agy"); got != "fail agy: not found on PATH; needed by the reviewer and task own's reviewer [install agy 1.6.2 or later]" {
		t.Error(got)
	}
	if got := toolLine(t, "agy", "roles.reviewer.harness=claude-code"); got != "" {
		t.Errorf("--set overrides the task's harness: %s", got)
	}
	const agy = "roles.reviewer.harness=agy"
	if got := toolLine(t, "agy", agy); got != reviewerOnly+"roles.reviewer.harness]" {
		t.Errorf("--set: %s", got)
	}
	t.Setenv("MH_SET", agy)
	if got := toolLine(t, "agy"); got != reviewerOnly+"roles.reviewer.harness]" {
		t.Errorf("MH_SET: %s", got)
	}
}

// New tasks of a type run on the profile that it names, so its agent CLIs count like those of
// the default profile, but only for the type's roles.
func TestToolsOfATypesProfile(t *testing.T) {
	const cfg = `
[profiles.a.roles.reviewer]
harness = "agy"
[profiles.p.roles.reviewer]
harness = "agy"
[profiles.q.roles.reviewer]
harness = "pi"
`
	e, bin := setup(t, cfg, "reviewer.harness=claude-code")
	survey := tasktypetest.Register(t)
	remove(t, filepath.Join(bin, "agy"))
	const (
		missing = " agy: not found on PATH; needed by "
		install = " [install agy 1.6.2 or later, or change "
		both    = "warn" + missing + "profile a's reviewer and profile p's reviewer" + install + "profiles.a.roles.reviewer.harness and profiles.p.roles.reviewer.harness]"
		named   = "fail" + missing + "profile p's reviewer" + install + "profiles.p.roles.reviewer.harness]"
	)
	check := func(when, more, want string) {
		t.Helper()
		write(t, e.ConfigFile, cfg+more)
		if got := toolLine(t, "agy"); got != want {
			t.Errorf("%s: %s\nwant %s", when, got, want)
		}
		if got := toolLine(t, "pi"); !strings.HasPrefix(got, "warn pi: not found on PATH; needed by profile q's reviewer ") {
			t.Errorf("%s, another profile: %s", when, got)
		}
	}
	check("no type names one", "", both)
	check("development names p", "[types.development]\nprofile = \"p\"\n", named)
	check("a survey has no reviewer", "[types."+survey.Name+"]\nprofile = \"p\"\n", both)

	prints(t, bin, "agy", "1.6.1")
	if got := toolLine(t, "agy", "types.development.profile=p"); !strings.HasPrefix(got, "fail agy: 1.6.1 is older than the 1.6.2 that mh needs; needed by profile p's reviewer ") {
		t.Errorf("too old: %s", got)
	}
}

// A task needs nothing for a role that its type lacks, whatever it recorded for it.
func TestToolsAndModelsByType(t *testing.T) {
	e, _, _ := setupModels(t, "", "reviewer.harness=claude-code")
	survey := tasktypetest.Register(t)
	roles := config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "pi", "model": "gtp-9"}}
	newTask(t, e, "sur", task.File{Type: survey.Name, Roles: roles})
	if got := toolLine(t, "pi"); got != "" {
		t.Errorf("a survey needs its reviewer's harness: %s", got)
	}
	if got := in(run(), "models"); slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "gtp-9") }) {
		t.Errorf("a survey's reviewer has a model: %q", got)
	}
	newTask(t, e, "dev", task.File{Type: "development", Roles: roles})
	if got := toolLine(t, "pi"); !strings.Contains(got, " pi: ") {
		t.Errorf("a development task: %s", got)
	}
	if got := in(run(), "models"); len(got) == 0 || !strings.Contains(got[len(got)-1], "used by task dev's reviewer") {
		t.Errorf("a development task's models: %q", got)
	}
}

// Other roles than the coordinator need a program only if they run as processes.
func TestProcessesNeedTheirHarness(t *testing.T) {
	e, bin := setup(t, "[profiles.p.roles.builder]\nharness = \"agy\"\n", "reviewer.harness=claude-code")
	remove(t, filepath.Join(bin, "agy"))
	if got := toolLine(t, "agy"); got != "warn agy: not found on PATH; needed by profile p's builder [install agy 1.6.2 or later, or change profiles.p.roles.builder.harness]" {
		t.Errorf("a profile: %s", got)
	}
	if got := toolLine(t, "agy", "roles.explorer.harness=agy"); got != "fail agy: not found on PATH; needed by the explorer [install agy 1.6.2 or later, or change roles.explorer.harness]" {
		t.Errorf("a configured explorer: %s", got)
	}
	newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "builder": {"harness": "agy"}}})
	if got := toolLine(t, "agy"); got != "fail agy: not found on PATH; needed by task fix's builder [install agy 1.6.2 or later]" {
		t.Errorf("a task: %s", got)
	}
	remove(t, filepath.Join(bin, "claude"))
	if got := toolLine(t, "claude"); strings.Contains(got, "builder") || strings.Contains(got, "explorer") || strings.Contains(got, "reviewer") {
		t.Errorf("subagents: %s", got)
	}
	if got := toolLine(t, "claude", "roles.reviewer.run_as=process"); !strings.Contains(got, "needed by the coordinator, the reviewer and ") {
		t.Errorf("a reviewer as a process: %s", got)
	}
}

// A task or profile also decides a role's program if the role follows a
// coordinator's harness because of it.
func TestRolesThatFollowTheCoordinator(t *testing.T) {
	e, _ := setup(t, `
[harnesses.claude-code.headless]
argv = ["wrapper"]
[harnesses.agy.headless]
argv = ["wrapper"]
prompt_via = "stdin"
[profiles.clears.roles.reviewer]
harness = ""
[profiles.other.roles.coordinator]
harness = "agy"
`, "reviewer.harness=fake", "reviewer.run_as=process")
	if got := toolLine(t, "wrapper"); got != "warn wrapper: not found on PATH; needed by profile clears's reviewer [install wrapper, or change profiles.clears.roles.reviewer.harness]" {
		t.Errorf("a profile that clears the harness: %s", got)
	}
	if got := toolLine(t, "wrapper", "roles.reviewer.harness=fake"); got != "" {
		t.Errorf("--set overrides it: %s", got)
	}
	newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": ""}}})
	if got := toolLine(t, "wrapper"); got != "fail wrapper: not found on PATH; needed by task fix's reviewer [install wrapper]" {
		t.Errorf("a task: %s", got)
	}

	// The configured reviewer follows too, so the coordinator's harness decides.
	testutil.SetProfile(t, e, "reviewer.harness=")
	write(t, e.ConfigFile, "[harnesses.agy.headless]\nargv = [\"wrapper\"]\nprompt_via = \"stdin\"\n[profiles.other.roles.coordinator]\nharness = \"agy\"\n")
	if got := toolLine(t, "wrapper"); got != "warn wrapper: not found on PATH; needed by profile other's reviewer [install wrapper, or change profiles.other.roles.reviewer.harness]" {
		t.Errorf("another coordinator: %s", got)
	}
	newTask(t, e, "both", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": ""}}})
	if got := toolLine(t, "wrapper", "roles.coordinator.harness=agy"); got != "fail wrapper: not found on PATH; needed by the reviewer [install wrapper, or change profiles.test.roles.reviewer.harness]" {
		t.Errorf("a coordinator from --set: %s", got)
	}
}

func setFor[T any](t *testing.T, v *T, value T) {
	old := *v
	*v = value
	t.Cleanup(func() { *v = old })
}

func TestToolThatHangs(t *testing.T) {
	_, bin := setup(t, "")
	setFor(t, &versionTimeout, 500*time.Millisecond)
	setFor(t, &versionWait, 100*time.Millisecond)
	pids := filepath.Join(t.TempDir(), "pids")
	t.Cleanup(func() { killAll(t, pids) })
	child := "sleep 1000 & echo $! >> '" + pids + "'"
	start := time.Now()

	script(t, bin, "claude", "exec sleep 1000")
	if got := toolLine(t, "claude"); !strings.HasPrefix(got, "fail claude: claude --version failed: it didn't finish within 500ms; ") {
		t.Error(got)
	}
	script(t, bin, "claude", child+"\nwait")
	if got := toolLine(t, "claude"); !strings.HasPrefix(got, "fail claude: claude --version failed: it didn't finish within 500ms; ") {
		t.Errorf("with a child: %s", got)
	}
	script(t, bin, "claude", child+"\necho 2.1.400")
	if got := toolLine(t, "claude"); got != "ok claude: 2.1.400 (needs 2.1.357)" {
		t.Errorf("exited, with a child: %s", got)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("took %s", d)
	}
}

func killAll(t *testing.T, pids string) {
	b, err := os.ReadFile(pids)
	if err != nil {
		t.Error(err)
	}
	for f := range strings.FieldsSeq(string(b)) {
		if pid, err := strconv.Atoi(f); err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

func TestDebugEcho(t *testing.T) {
	setup(t, "")
	t.Setenv("MH_DEBUG", "1")
	out := captureDebug(t)
	run()
	for _, want := range []string{"+ git --version\n", "+ tmux -V\n", "+ claude --version\n", "+ agy --version\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in %q", want, out)
		}
	}
	testutil.Unsetenv(t, "MH_DEBUG")
	out.Reset()
	if run(); out.String() != "" {
		t.Errorf("without MH_DEBUG: %q", out)
	}
}
