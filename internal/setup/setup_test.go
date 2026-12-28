package setup

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

type fixture struct {
	*testutil.Environment
	code, reposFile string
	path            []string // the commands on PATH
	withoutTmux     bool     // --without-tmux
}

// newFixture is a home folder without a config, where tmux, claude and agy are on PATH.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	e := testutil.Env(t)
	testutil.Unsetenv(t, "MH_CONFIG")
	f := &fixture{
		Environment: e,
		code:        filepath.Join(e.Home, "Code"),
		reposFile:   filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "repos.toml"),
		path:        []string{"tmux", "claude", "agy"},
	}
	if err := os.Remove(e.ConfigFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.code, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// repo creates a repo in the code folder, from GitHub if the name starts with gh.
func (f *fixture) repo(t *testing.T, name string) {
	t.Helper()
	dir := filepath.Join(f.code, name)
	testutil.Git(t, f.Root, "init", "--quiet", dir)
	if strings.HasPrefix(name, "gh") {
		testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:o/"+name+".git")
	}
}

func (f *fixture) run(yes bool, answers ...string) (string, error) {
	in := ""
	if len(answers) > 0 {
		in = strings.Join(answers, "\n") + "\n"
	}
	var out bytes.Buffer
	err := Run(context.Background(), Options{
		Yes: yes, WithoutTmux: f.withoutTmux, In: strings.NewReader(in), Out: &out,
		LookPath: func(name string) (string, error) {
			if slices.Contains(f.path, name) {
				return "/bin/" + name, nil
			}
			return "", exec.ErrNotFound
		},
	})
	return out.String(), err
}

func (f *fixture) mustRun(t *testing.T, yes bool, answers ...string) string {
	t.Helper()
	out, err := f.run(yes, answers...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return out
}

// check compares a file with want, or with being absent if want is empty.
func check(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if want == "" {
		if err == nil {
			t.Errorf("%s exists:\n%s", path, b)
		}
		return
	}
	if err != nil || string(b) != want {
		t.Errorf("%s: %v\n%s\nwant\n%s", path, err, b, want)
	}
}

func contains(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T) *config.Config {
	t.Helper()
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return l.Config
}

const defaultConfig = header + `
[paths]
code_dir = "~/Code"
tasks_dir = "{code_dir}/tasks"

[roles.coordinator]
harness = "claude-code"

[roles.reviewer]
harness = "agy"

[tracker]
kind = "none"

[branch]
standalone_template = "{task}"
`

// enter returns n empty answers, which take the defaults.
func enter(n int) []string { return make([]string, n) }

func TestDefaults(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "app")
	out := f.mustRun(t, false, enter(10)...)
	check(t, f.ConfigFile, defaultConfig)
	check(t, f.reposFile, "")
	contains(t, out, "1) app (git, delivery merge)", f.code+"/tasks doesn't exist yet",
		"mh install claude-code", "mh repo add", "mh task new")
	load(t)
}

func TestYes(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "app")
	t.Setenv("MH_SET", "paths.code_dir=relative")
	out := f.mustRun(t, true)
	check(t, f.ConfigFile, defaultConfig)
	check(t, f.reposFile, "")
	contains(t, out, indent(defaultConfig), "wrote "+f.ConfigFile)

	out = f.mustRun(t, true)
	check(t, f.ConfigFile, defaultConfig)
	contains(t, out, "nothing was changed")
}

func TestRepos(t *testing.T) {
	for answer, want := range map[string]string{
		"all":                "[repos.app]\nkind = \"git\"\n\n[repos.\"b.c\"]\nkind = \"git\"\n\n[repos.gh]\nkind = \"github\"\n",
		"3, app 1":           "[repos.gh]\nkind = \"github\"\n\n[repos.app]\nkind = \"git\"\n",
		"4\n0\nnope\napp":    "[repos.app]\nkind = \"git\"\n",
		"app nope\nnone\n\n": "",
	} {
		t.Run(answer, func(t *testing.T) {
			f := newFixture(t)
			for _, name := range []string{"gh", "app", "b.c", "not valid"} {
				f.repo(t, name)
			}
			answers := slices.Concat(enter(2), strings.Split(answer, "\n"), enter(7))
			out := f.mustRun(t, false, answers...)
			check(t, f.reposFile, want)
			contains(t, out, "3) gh (github, delivery pr)", "left out "+f.code+"/not valid: invalid repo name")
			if n := len(load(t).Repos); n != strings.Count(want, "[repos.") {
				t.Errorf("%d repos", n)
			}
			if strings.Contains(out, "mh repo add <path|url>") != (want == "") {
				t.Errorf("next commands:\n%s", out)
			}
		})
	}
}

func TestPaths(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.Home, "file"), "")
	src := filepath.Join(f.Home, "src")
	testutil.Git(t, f.Root, "init", "--quiet", filepath.Join(src, "app"))
	out := f.mustRun(t, false, slices.Concat([]string{"src", "~/file", "~/src", "{nope}/x", "~/tasks", "app"}, enter(7))...)
	contains(t, out, `"src" must be an absolute path`, f.Home+"/file isn't a folder", "unknown variable {nope}")
	if c := load(t); c.Paths.CodeDir != src || c.Paths.TasksDir != filepath.Join(f.Home, "tasks") || c.Repos["app"].Path != filepath.Join(src, "app") {
		t.Errorf("paths %+v, repo %+v", c.Paths, c.Repos["app"])
	}
}

func TestAgyCoordinator(t *testing.T) {
	f := newFixture(t)
	out := f.mustRun(t, false, "", "", "agy", "", "", "", "", "", "")
	c := load(t)
	if c.Roles.Coordinator.Harness != "agy" || c.Roles.Reviewer.Harness != "claude-code" ||
		c.Roles.Coordinator.Model != "" || c.Roles.Builder.Model != "" || c.Roles.Explorer.Model != "" {
		t.Errorf("roles %+v", c.Roles)
	}
	check(t, f.ConfigFile, strings.NewReplacer(`"claude-code"`, `"agy"`, `"agy"`, `"claude-code"`).Replace(defaultConfig))
	if strings.Contains(out, "mh install") {
		t.Errorf("next commands:\n%s", out)
	}
}

// A role's own harness and model in config.d win over what the coordinator's harness implies.
func TestAgyCoordinatorWithDropIn(t *testing.T) {
	f := newFixture(t)
	mine := filepath.Join(filepath.Dir(f.reposFile), "mine.toml")
	write(t, mine, "[roles.coordinator]\nmodel = \"mine\"\n[roles.builder]\nharness = \"claude-code\"\nmodel = \"sonnet\"\n")
	out := f.mustRun(t, false, "", "", "agy", "", "", "", "", "")
	contains(t, out, "roles.builder.harness is already set in "+mine)
	r := load(t).Roles
	if r.Coordinator.Harness != "agy" || r.Coordinator.Model != "mine" ||
		r.Builder.Harness != "claude-code" || r.Builder.Model != "sonnet" ||
		r.Explorer.Harness != "" || r.Explorer.Model != "" {
		t.Errorf("roles %+v", r)
	}
}

// A coordinator's harness that doesn't work with config.d isn't offered.
func TestCoordinatorThatDoesntFit(t *testing.T) {
	const (
		model    = "[roles.builder]\nmodel = \"haiku\"\n"
		subagent = "[roles.reviewer]\nharness = \"claude-code\"\nrun_as = \"subagent\"\n"
		stays    = "none of the harnesses on PATH that can run the coordinator fits the config files; it stays claude-code, which isn't on PATH"
		alias    = "[services.a]\ncheck = \"true\"\n[models]\nlocal = { id = \"haiku\", needs = [\"a\"] }\n[roles.builder]\nmodel = \"local\"\n"
		noModel  = `left out agy: roles.builder: can't be a subagent, since its model "haiku" isn't a model agy subagents take`
	)
	for _, tc := range []struct {
		name, dropIn string
		path         []string
		answers      int
		menu         []string // of coordinators; nil: not asked
		notes        []string
	}{
		{"only agy", model, []string{"agy"}, 8, nil, []string{noModel, `roles.builder.model = "haiku" from `, stays}},
		{"only agy, reviewer as a subagent", subagent, []string{"agy"}, 7, nil, []string{"left out agy: roles.reviewer: can't be a subagent", stays}},
		{"both", model, []string{"claude", "agy"}, 9, []string{"claude-code"}, []string{noModel}},
		{"both, alias table", alias, []string{"claude", "agy"}, 9, []string{"claude-code"}, []string{noModel, `roles.builder.model = "local" from `, `models.local.id = "haiku" from `}},
		{"none", model, nil, 6, []string{"claude-code", "pi"}, []string{noModel, "is on PATH (agy, claude, fx, pi)"}},
	} {
		for _, yes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, yes %v", tc.name, yes), func(t *testing.T) {
				f := newFixture(t)
				f.path = append(tc.path, "tmux")
				write(t, filepath.Join(filepath.Dir(f.reposFile), "mine.toml"), tc.dropIn)
				out := f.mustRun(t, yes, enter(tc.answers)...)
				contains(t, out, tc.notes...)
				if tc.menu != nil && !yes {
					contains(t, out, menuOf("Coordinator", tc.menu...)+"Number")
				} else if strings.Contains(out, "Coordinator's harness:") {
					t.Errorf("it asked:\n%s", out)
				}
				if tc.menu != nil && strings.Contains(out, "it stays claude-code") {
					t.Errorf("claude-code fits:\n%s", out)
				}
				want := defaultConfig
				if tc.dropIn == subagent {
					want = strings.Replace(want, "[roles.reviewer]\nharness = \"agy\"\n\n", "", 1)
				}
				check(t, f.ConfigFile, want)
				load(t)
			})
		}
	}
}

func menuOf(title string, names ...string) string {
	var b strings.Builder
	b.WriteString(title + "'s harness:\n")
	for i, name := range names {
		fmt.Fprintf(&b, "  %d) %s\n", i+1, name)
	}
	return b.String()
}

func TestRoleHarnesses(t *testing.T) {
	const myagent = "[harnesses.myagent.headless]\nargv = [\"myagent\", \"@access\", \"{prompt}\"]\naccess.full = []\nprompt_via = \"arg\"\noutput.format = \"text\"\n"
	for _, tc := range []struct {
		name, dropIn              string
		path                      []string // on PATH, besides the usual ones
		answers                   []string
		coordinator               string
		builder, explorer         string   // as written, empty if not
		builderMenu, explorerMenu []string // nil: not asked
	}{
		{
			name: "defaults", answers: []string{"", "", ""}, coordinator: "claude-code",
			builderMenu: []string{"agy", "claude-code", "fx", "myagent"}, explorerMenu: []string{"agy", "claude-code", "fx", "myagent"},
		},
		{
			name: "others", answers: []string{"", "nope", "agy", "4"}, coordinator: "claude-code", builder: "agy", explorer: "myagent",
			builderMenu: []string{"agy", "claude-code", "fx", "myagent"}, explorerMenu: []string{"agy", "claude-code", "fx", "myagent"},
		},
		{
			name: "agy coordinator", answers: []string{"agy", "claude-code", "agy"}, coordinator: "agy", builder: "claude-code",
			builderMenu: []string{"agy", "claude-code", "fx", "myagent"}, explorerMenu: []string{"agy", "claude-code", "fx", "myagent"},
		},
		{
			name: "only as a subagent", dropIn: "[roles.builder]\nrun_as = \"subagent\"\n",
			answers: []string{"", "agy"}, coordinator: "claude-code", explorer: "agy",
			explorerMenu: []string{"agy", "claude-code", "fx", "myagent"},
		},
		{
			name: "set elsewhere", dropIn: "[roles.explorer]\nharness = \"agy\"\n",
			answers: []string{"", ""}, coordinator: "claude-code",
			builderMenu: []string{"agy", "claude-code", "fx", "myagent"},
		},
		{
			name:    "a harness that doesn't say what a builder may do",
			dropIn:  "[harnesses.zagent.headless]\nargv = [\"zagent\", \"{prompt}\"]\nprompt_via = \"arg\"\noutput.format = \"text\"\n",
			answers: []string{"", "", ""}, coordinator: "claude-code",
			builderMenu: []string{"agy", "claude-code", "fx", "myagent"}, explorerMenu: []string{"agy", "claude-code", "fx", "myagent", "zagent"},
		},
		{
			name: "pi, by default", path: []string{"pi"}, answers: []string{"", "", ""}, coordinator: "claude-code",
			builderMenu: []string{"agy", "claude-code", "fx", "myagent", "pi"}, explorerMenu: []string{"agy", "claude-code", "fx", "myagent", "pi"},
		},
		{
			name: "pi, chosen", path: []string{"pi"}, answers: []string{"", "pi", "5"}, coordinator: "claude-code", builder: "pi", explorer: "pi",
			builderMenu: []string{"agy", "claude-code", "fx", "myagent", "pi"}, explorerMenu: []string{"agy", "claude-code", "fx", "myagent", "pi"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, append(tc.path, "fx", "myagent", "zagent")...)
			write(t, filepath.Join(filepath.Dir(f.reposFile), "mine.toml"), myagent+tc.dropIn)
			// The folders; after the roles, the reviewer, tracker, branch template and confirmation.
			out := f.mustRun(t, false, slices.Concat(enter(2), tc.answers, enter(4))...)

			for title, menu := range map[string][]string{"Builder": tc.builderMenu, "Explorer": tc.explorerMenu} {
				if menu != nil {
					contains(t, out, menuOf(title, menu...))
				} else if strings.Contains(out, title+"'s harness:") {
					t.Errorf("asked for the %s's harness:\n%s", title, out)
				}
			}
			want := "\n[roles.coordinator]\nharness = \"" + tc.coordinator + "\"\n"
			for _, r := range [][2]string{{"builder", tc.builder}, {"explorer", tc.explorer}} {
				if r[1] != "" {
					want += "\n[roles." + r[0] + "]\nharness = \"" + r[1] + "\"\n"
				}
			}
			b, err := os.ReadFile(f.ConfigFile)
			if err != nil || !strings.Contains(string(b), want+"\n[roles.reviewer]\n") {
				t.Errorf("config.toml: %v\n%s\nlacks\n%s", err, b, want)
			}
			load(t)
		})
	}
}

// A reviewer that must be a subagent can only run in the coordinator's harness.
func TestReviewerAsSubagent(t *testing.T) {
	const none = "no harness that can run the reviewer is on PATH; it stays agy"
	for _, tc := range []struct {
		name string
		path []string
	}{
		{"both", []string{"claude", "agy"}},
		{"none that can", []string{"claude"}},
	} {
		for _, yes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, yes %v", tc.name, yes), func(t *testing.T) {
				f := newFixture(t)
				f.path = append(tc.path, "tmux")
				// The builder and explorer are set so that they aren't asked for.
				write(t, filepath.Join(filepath.Dir(f.reposFile), "mine.toml"),
					"[roles.coordinator]\nharness = \"agy\"\n[roles.builder]\nharness = \"\"\n[roles.explorer]\nharness = \"\"\n[roles.reviewer]\nrun_as = \"subagent\"\n")
				offered := slices.Contains(tc.path, "agy")
				answers := enter(5) // the folders, tracker, branch template and confirmation
				if offered {
					answers = enter(6)
				}
				out := f.mustRun(t, yes, answers...)
				contains(t, out, "reviews won't be independent")
				if strings.Contains(out, none) == offered || !yes && strings.Contains(out, menuOf("Reviewer", "agy")) != offered || strings.Contains(out, ") claude-code") {
					t.Errorf("output:\n%s", out)
				}
				check(t, f.ConfigFile, strings.Replace(defaultConfig, "[roles.coordinator]\nharness = \"claude-code\"\n\n", "", 1))
				load(t)
			})
		}
	}
}

func TestYesWithEveryHarness(t *testing.T) {
	f := newFixture(t)
	f.path = append(f.path, "fx")
	f.mustRun(t, true)
	check(t, f.ConfigFile, defaultConfig)
}

func TestHarnessesOnPath(t *testing.T) {
	for _, tc := range []struct {
		path                  []string
		coordinator, reviewer string
		note                  string
	}{
		{[]string{"claude"}, "claude-code", "claude-code", "reviews won't be independent"},
		{[]string{"agy"}, "agy", "agy", "reviews won't be independent"},
		{[]string{"claude", "fx"}, "claude-code", "fx", "mh has no read-only arguments for fx"},
		{nil, "claude-code", "agy", "is on PATH (agy, claude, fx, pi)"},
		{[]string{"agy", "fx"}, "agy", "fx", ""},
		{[]string{"fx"}, "claude-code", "fx", "of the harnesses on PATH, only fx can run the coordinator, and it's never the default; that stays claude-code, which isn't on PATH"},
		{nil, "claude-code", "agy", "no harness that can run the reviewer is on PATH; it stays agy"},
		// pi offers only full permissions, so it's never the default.
		{[]string{"claude", "pi"}, "claude-code", "claude-code", "reviews won't be independent"},
		{[]string{"agy", "pi"}, "agy", "agy", "reviews won't be independent"},
		{[]string{"claude", "agy", "pi"}, "claude-code", "agy", ""},
		{[]string{"pi"}, "claude-code", "agy", "of the harnesses on PATH, only pi can run the coordinator, and it's never the default; that stays claude-code, which isn't on PATH"},
		{[]string{"pi"}, "claude-code", "agy", "no harness on PATH can run the reviewer with auto permissions; the default stays agy, which isn't on PATH"},
		{[]string{"fx", "pi"}, "claude-code", "fx", "of the harnesses on PATH, only fx and pi can run the coordinator, and they're never the default; that stays claude-code, which isn't on PATH"},
		{[]string{"agy", "fx", "pi"}, "agy", "fx", ""},
	} {
		t.Run(strings.Join(tc.path, ","), func(t *testing.T) {
			f := newFixture(t)
			f.path = append(tc.path, "tmux")
			out := f.mustRun(t, true)
			contains(t, out, tc.note)
			if r := load(t).Roles; r.Coordinator.Harness != tc.coordinator || r.Reviewer.Harness != tc.reviewer || r.Builder.Harness+r.Explorer.Harness != "" {
				t.Errorf("roles %+v", r)
			}
		})
	}
}

func TestCoordinatorMenuWithPi(t *testing.T) {
	for _, tc := range []struct {
		path                  []string
		menu                  []string
		answer, prompt        string
		coordinator, reviewer string
	}{
		{[]string{"claude", "pi"}, []string{"claude-code", "pi"}, "", "[claude-code]", "claude-code", "claude-code"},
		{[]string{"claude", "pi"}, []string{"claude-code", "pi"}, "pi", "[claude-code]", "pi", "claude-code"},
		{[]string{"agy", "pi"}, []string{"agy", "pi"}, "", "[agy]", "agy", "agy"},
		{[]string{"pi"}, []string{"claude-code", "pi"}, "", "[claude-code]", "claude-code", "agy"},
	} {
		t.Run(strings.Join(tc.path, ",")+" "+tc.answer, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(tc.path, "tmux")
			// The folders; then the builder, explorer, reviewer, tracker, branch template and confirmation.
			out := f.mustRun(t, false, slices.Concat(enter(2), []string{tc.answer}, enter(6))...)
			contains(t, out, menuOf("Coordinator", tc.menu...)+"Number or name "+tc.prompt)
			if r := load(t).Roles; r.Coordinator.Harness != tc.coordinator || r.Reviewer.Harness != tc.reviewer || r.Builder.Harness+r.Explorer.Harness != "" {
				t.Errorf("roles %+v", r)
			}
		})
	}
	// Alone on PATH, a chosen pi isn't asked about again for the builder and explorer.
	f := newFixture(t)
	f.path = []string{"pi", "tmux"}
	f.mustRun(t, false, slices.Concat(enter(2), []string{"pi"}, enter(4))...)
	if r := load(t).Roles; r.Coordinator.Harness != "pi" || r.Reviewer.Harness != "pi" || r.Builder.Harness+r.Explorer.Harness != "" {
		t.Errorf("roles %+v", r)
	}
}

// fx is offered as a coordinator, marked as experimental, but never the default.
func TestCoordinatorMenuWithFx(t *testing.T) {
	for _, tc := range []struct {
		path                  []string
		menu                  []string
		answer, prompt        string
		coordinator, reviewer string
	}{
		{[]string{"claude", "fx"}, []string{"claude-code", "fx (experimental)"}, "", "[claude-code]", "claude-code", "fx"},
		{[]string{"claude", "fx"}, []string{"claude-code", "fx (experimental)"}, "fx", "[claude-code]", "fx", "claude-code"},
		{[]string{"agy", "fx"}, []string{"agy", "fx (experimental)"}, "2", "[agy]", "fx", "agy"},
		{[]string{"fx"}, []string{"claude-code", "fx (experimental)"}, "", "[claude-code]", "claude-code", "fx"},
		{[]string{"fx", "pi"}, []string{"claude-code", "fx (experimental)", "pi"}, "", "[claude-code]", "claude-code", "fx"},
		{[]string{"fx", "pi"}, []string{"claude-code", "fx (experimental)", "pi"}, "pi", "[claude-code]", "pi", "fx"},
		{[]string{"fx", "pi"}, []string{"claude-code", "fx (experimental)", "pi"}, "2", "[claude-code]", "fx", "fx"},
	} {
		t.Run(strings.Join(tc.path, ",")+" "+tc.answer, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(tc.path, "tmux")
			// The folders; then the builder, explorer, reviewer, tracker, branch template and confirmation.
			out := f.mustRun(t, false, slices.Concat(enter(2), []string{tc.answer}, enter(6))...)
			contains(t, out, menuOf("Coordinator", tc.menu...)+"Number or name "+tc.prompt)
			if strings.Count(out, "experimental") != 1 {
				t.Errorf("another menu marks fx too:\n%s", out)
			}
			r := load(t).Roles
			if r.Coordinator.Harness != tc.coordinator || r.Reviewer.Harness != tc.reviewer || r.Builder.Harness+r.Explorer.Harness != "" {
				t.Errorf("roles %+v", r)
			}
			if tc.coordinator == "fx" && r.Coordinator.Model+r.Builder.Model+r.Explorer.Model != "" {
				t.Errorf("fx has another harness's models: %+v", r)
			}
		})
	}
	// Alone on PATH, a chosen fx isn't asked about again for the builder and explorer.
	f := newFixture(t)
	f.path = []string{"fx", "tmux"}
	out := f.mustRun(t, false, slices.Concat(enter(2), []string{"fx"}, enter(4))...)
	contains(t, out, "reviews won't be independent")
	if r := load(t).Roles; r.Coordinator.Harness != "fx" || r.Reviewer.Harness != "fx" || r.Builder.Harness+r.Explorer.Harness != "" {
		t.Errorf("roles %+v", r)
	}
}

func TestReviewerMenuWithPi(t *testing.T) {
	for _, tc := range []struct {
		path           []string
		menu           []string
		answer, prompt string
		reviewer       string
	}{
		{[]string{"claude", "pi"}, []string{"claude-code", "pi"}, "", "[claude-code]", "claude-code"},
		{[]string{"claude", "pi"}, []string{"claude-code", "pi"}, "pi", "[claude-code]", "pi"},
		{[]string{"pi"}, []string{"agy", "pi"}, "", "[agy]", "agy"},
		{[]string{"pi"}, []string{"agy", "pi"}, "2", "[agy]", "pi"},
	} {
		t.Run(strings.Join(tc.path, ",")+" "+tc.answer, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(tc.path, "tmux")
			// The folders, coordinator, builder and explorer; then the tracker, branch template and confirmation.
			out := f.mustRun(t, false, slices.Concat(enter(5), []string{tc.answer}, enter(3))...)
			contains(t, out, menuOf("Reviewer", tc.menu...)+"Number or name "+tc.prompt)
			if r := load(t).Roles; r.Reviewer.Harness != tc.reviewer || r.Builder.Harness+r.Explorer.Harness != "" {
				t.Errorf("roles %+v", r)
			}
		})
	}
}

func TestReviewerWithoutReadOnly(t *testing.T) {
	const note = "mh has no read-only arguments for "
	for _, tc := range []struct {
		reviewer string // the answer
		noted    string
	}{
		{"", ""},
		{"claude-code", ""},
		{"fx", "fx"},
		{"myagent", "myagent"},
	} {
		t.Run(tc.reviewer, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "fx", "myagent")
			write(t, filepath.Join(filepath.Dir(f.reposFile), "mine.toml"),
				"[harnesses.myagent.headless]\nargv = [\"myagent\", \"{prompt}\"]\nprompt_via = \"arg\"\noutput.format = \"text\"\n"+
					// It doesn't matter for a subagent.
					"[harnesses.claude-code.headless]\nargv = [\"claude\", \"-p\", \"@access\"]\n")
			// The folders and the other roles; then the tracker, branch template and confirmation.
			out := f.mustRun(t, false, slices.Concat(enter(5), []string{tc.reviewer}, enter(3))...)
			if want := cmp.Or(tc.reviewer, "agy"); load(t).Roles.Reviewer.Harness != want {
				t.Errorf("the reviewer isn't %s:\n%s", want, out)
			}
			if tc.noted != "" {
				contains(t, out, note+tc.noted+",")
			} else if strings.Contains(out, note) {
				t.Errorf("noted for a reviewer that has no edit tools:\n%s", out)
			}
		})
	}
}

func TestLinear(t *testing.T) {
	f := newFixture(t)
	const url = "https://linear.app/acme/issue/{id}"
	out := f.mustRun(t, false, "", "", "", "", "", "", "2", "a b", "1a", "abc", "[", "", "https://linear.app/acme", url, "", "")
	contains(t, out, `"a b" isn't a team key`, `"1a" isn't a team key: a letter, then letters and digits`, "[ABC-[0-9]+]", `invalid regular expression "["`, "must contain {id}")
	want := config.Tracker{Kind: "linear", DefaultTeam: "ABC", IDPattern: "ABC-[0-9]+", URLTemplate: url}
	if c := load(t); c.Tracker != want {
		t.Errorf("tracker %+v", c.Tracker)
	}
}

func TestLinearDefaults(t *testing.T) {
	f := newFixture(t)
	f.mustRun(t, false, slices.Concat(enter(6), []string{"linear"}, enter(5))...)
	check(t, f.ConfigFile, strings.Replace(defaultConfig, `kind = "none"
`, `kind = "linear"
default_team = ""
id_pattern = "[A-Z][A-Z0-9]+-[0-9]+"
`, 1))
}

func TestNothingWritten(t *testing.T) {
	for name, answers := range map[string][]string{
		"no input":        nil,
		"ends early":      enter(4),
		"ends at the end": enter(8),
		"no":              append(enter(8), "maybe", "n"),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			out, err := f.run(false, answers...)
			if err == nil || !strings.Contains(err.Error(), "nothing was written") {
				t.Errorf("err = %v\n%s", err, out)
			}
			check(t, f.ConfigFile, "")
		})
	}
}

func TestPartialLastLine(t *testing.T) {
	broken := errors.New("broken input")
	for _, tc := range []struct {
		name string
		end  io.Reader
		want error
	}{
		{"end of input", strings.NewReader(""), nil},
		{"read error", iotest.ErrReader(broken), broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			in := io.MultiReader(strings.NewReader(strings.Repeat("\n", 8)+"y"), tc.end)
			err := Run(context.Background(), Options{In: in, Out: new(bytes.Buffer), LookPath: exec.LookPath})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want == nil {
				load(t)
				return
			}
			if !strings.Contains(err.Error(), "nothing was written") {
				t.Errorf("err = %v", err)
			}
			check(t, f.ConfigFile, "")
		})
	}
}

func TestExistingConfig(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "app")
	f.repo(t, "old")
	write(t, f.ConfigFile, "")
	const old = "# mine\n[repos.old]\nlabel = \"Old\""
	write(t, f.reposFile, old)

	out := f.mustRun(t, false, "")
	contains(t, out, "mh config edit", "1) app", "Nothing to write")
	check(t, f.reposFile, old)

	if _, err := f.run(false, "app", "n"); err == nil {
		t.Error("no: exit 0")
	}
	check(t, f.reposFile, old)

	out = f.mustRun(t, false, "app", "")
	contains(t, out, f.reposFile+" (added at the end):\n\n  [repos.app]\n  kind = \"git\"\n\nWrite")
	check(t, f.reposFile, old+"\n\n[repos.app]\nkind = \"git\"\n")
	if b, err := os.ReadFile(f.ConfigFile); err != nil || len(b) > 0 {
		t.Errorf("config.toml: %v\n%s", err, b)
	}

	contains(t, f.mustRun(t, false), "No unregistered repos")
}

func TestInvalidConfig(t *testing.T) {
	f := newFixture(t)
	bad := filepath.Join(filepath.Dir(f.reposFile), "a.toml")
	write(t, bad, "[runner]\nkind = \"x\"\n")
	for _, yes := range []bool{false, true} {
		if _, err := f.run(yes, enter(10)...); err == nil || !strings.Contains(err.Error(), bad) {
			t.Errorf("yes %v: err = %v", yes, err)
		}
	}
	check(t, f.ConfigFile, "")
}

// The rest of config.d overrides config.toml, so what it sets isn't asked.
func TestExistingDropIns(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "old")
	f.repo(t, "new")
	write(t, f.reposFile, "[repos.old]\n")
	mine := filepath.Join(filepath.Dir(f.reposFile), "mine.toml")
	write(t, mine, "[paths]\ntasks_dir = \"~/tasks\"\n[tracker]\nkind = \"linear\"\ndefault_team = \"XY\"\n[roles.builder]\nmodel = \"opus\"\n")

	// agy doesn't take the builder's model, so it isn't offered.
	out := f.mustRun(t, false, "", "all", "agy", "", "", "", "", "", "", "", "")
	contains(t, out, "paths.tasks_dir is already set in "+mine, "1) new", `"opus" isn't a model agy subagents take`,
		menuOf("Coordinator", "claude-code"), `"agy" isn't in the list`, "[XY-[0-9]+]")
	check(t, f.ConfigFile, header+`
[paths]
code_dir = "~/Code"

[roles.coordinator]
harness = "claude-code"

[roles.reviewer]
harness = "agy"

[tracker]
id_pattern = "XY-[0-9]+"

[branch]
standalone_template = "{task}"
`)
	check(t, f.reposFile, "[repos.old]\n\n[repos.new]\nkind = \"git\"\n")
	load(t)
}

// Only profiles can set the roles' harnesses then, whichever the default one names.
func TestDefaultProfileInDropIn(t *testing.T) {
	for _, tc := range []struct{ name, profile, next string }{
		{"only the coordinator's", "coordinator.harness = \"agy\"\n", ""},
		{"the coordinator's in fx", "coordinator.harness = \"fx\"\n", ""},
		{"the coordinator's and the reviewer's", "coordinator.harness = \"claude-code\"\nreviewer.harness = \"agy\"\n", "mh install claude-code"},
	} {
		for _, yes := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, yes=%v", tc.name, yes), func(t *testing.T) {
				f := newFixture(t)
				f.path = append(f.path, "fx") // without the profile, it's a choice for the builder too
				mine := filepath.Join(filepath.Dir(f.reposFile), "mine.toml")
				write(t, mine, "[roles]\nprofile = \"main\"\n[profiles.main.roles]\n"+tc.profile)
				var answers []string
				if !yes {
					answers = enter(5) // the folders, the tracker, the branch, and whether to write
				}
				out := f.mustRun(t, yes, answers...)
				contains(t, out, `the default profile "main" decides the roles' harnesses (roles.profile in `+mine+")", tc.next)
				if strings.Contains(out, "'s harness:") || tc.next == "" && strings.Contains(out, "mh install claude-code") {
					t.Errorf("output:\n%s", out)
				}
				check(t, f.ConfigFile, header+`
[paths]
code_dir = "~/Code"
tasks_dir = "{code_dir}/tasks"

[tracker]
kind = "none"

[branch]
standalone_template = "{task}"
`)
				if name := load(t).Roles.Profile; name != "main" {
					t.Errorf("default profile = %q", name)
				}
			})
		}
	}
}

func TestMissingMHConfig(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "app")
	custom := filepath.Join(f.Root, "custom", "mh.toml")
	t.Setenv("MH_CONFIG", custom)
	f.mustRun(t, false, slices.Concat(enter(2), []string{"app"}, enter(7))...)
	check(t, custom, defaultConfig)
	check(t, filepath.Join(f.Root, "custom", "config.d", "repos.toml"), "[repos.app]\nkind = \"git\"\n")
	check(t, f.ConfigFile, "")
}

func TestDanglingConfigLink(t *testing.T) {
	f := newFixture(t)
	if err := os.Symlink(filepath.Join(f.Root, "gone"), f.ConfigFile); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run(true); err == nil || !strings.Contains(err.Error(), "symlink to a missing file") {
		t.Errorf("err = %v", err)
	}
	if fi, err := os.Lstat(f.ConfigFile); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v", err)
	}
}

// writeOnRead creates a file when the wizard reads its first answer.
type writeOnRead struct {
	*strings.Reader
	write func()
}

func (r writeOnRead) Read(p []byte) (int, error) {
	r.write()
	return r.Reader.Read(p)
}

func TestConfigAppearsMeanwhile(t *testing.T) {
	f := newFixture(t)
	in := writeOnRead{strings.NewReader(strings.Repeat("\n", 9)), func() { write(t, f.ConfigFile, "# other\n") }}
	err := Run(context.Background(), Options{In: in, Out: new(bytes.Buffer), LookPath: exec.LookPath})
	if err == nil || !strings.Contains(err.Error(), "changed in the meantime") {
		t.Errorf("err = %v", err)
	}
	check(t, f.ConfigFile, "# other\n")
}

const terminalConfig = header + `
[runner]
kind = "terminal"
`

func TestWithoutTmux(t *testing.T) {
	const (
		warning  = "Please install tmux first"
		question = "Set up mh without tmux? [y/N]: "
		again    = "install tmux, then run mh init again; nothing was written"
	)
	for _, tc := range []struct {
		name    string
		flag    bool // --without-tmux
		yes     bool
		answers []string
		err     string // "" if mh is set up
		asks    bool
	}{
		{name: "yes", answers: append([]string{"y"}, enter(10)...), asks: true},
		{name: "yes, on the second try", answers: append([]string{"sure", "YES"}, enter(10)...), asks: true},
		{name: "no", answers: append([]string{"n"}, enter(10)...), err: again, asks: true},
		{name: "Enter", answers: enter(9), err: again, asks: true},
		{name: "end of input", err: again, asks: true},
		{name: "--yes", yes: true, err: "add --without-tmux; nothing was written"},
		{name: "--yes with answers", yes: true, answers: []string{"y"}, err: "add --without-tmux; nothing was written"},
		{name: "--without-tmux", flag: true, answers: enter(10)},
		{name: "--yes --without-tmux", flag: true, yes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.path, f.withoutTmux = []string{"claude", "agy"}, tc.flag
			out, err := f.run(tc.yes, tc.answers...)
			contains(t, out, warning)
			if strings.Contains(out, question) != tc.asks {
				t.Errorf("want the question: %v\n%s", tc.asks, out)
			}
			if tc.err != "" {
				if err == nil || !strings.HasSuffix(err.Error(), tc.err) {
					t.Errorf("err = %v", err)
				}
				if strings.Contains(out, "Code folder") {
					t.Errorf("it went on:\n%s", out)
				}
				check(t, f.ConfigFile, "")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			check(t, f.ConfigFile, terminalConfig+strings.TrimPrefix(defaultConfig, header))
			load(t)
		})
	}

	t.Run("read error", func(t *testing.T) {
		f := newFixture(t)
		broken := errors.New("broken input")
		err := Run(context.Background(), Options{In: iotest.ErrReader(broken), Out: new(bytes.Buffer), LookPath: func(string) (string, error) { return "", exec.ErrNotFound }})
		if !errors.Is(err, broken) {
			t.Errorf("err = %v", err)
		}
		check(t, f.ConfigFile, "")
	})
}

// TestTmuxIsntAsked covers when mh init asks nothing about tmux.
func TestTmuxIsntAsked(t *testing.T) {
	quiet := func(t *testing.T, out string) {
		t.Helper()
		if strings.Contains(out, "Warning: tmux") || strings.Contains(out, "without tmux?") {
			t.Errorf("it warned or asked:\n%s", out)
		}
	}
	t.Run("installed", func(t *testing.T) {
		f := newFixture(t)
		f.withoutTmux = true
		out := f.mustRun(t, true)
		quiet(t, out)
		contains(t, out, "tmux is installed, so --without-tmux changes nothing")
		check(t, f.ConfigFile, defaultConfig)
	})
	t.Run("set in config.d", func(t *testing.T) {
		for _, kind := range []string{"tmux", "terminal"} {
			f := newFixture(t)
			f.path = []string{"claude", "agy"}
			mine := filepath.Join(filepath.Dir(f.reposFile), "mine.toml")
			write(t, mine, "[runner]\nkind = \""+kind+"\"\n")
			out := f.mustRun(t, true)
			quiet(t, out)
			contains(t, out, "runner.kind is already set in "+mine)
			check(t, f.ConfigFile, defaultConfig)
		}
	})
	t.Run("existing config.toml", func(t *testing.T) {
		f := newFixture(t)
		f.repo(t, "app")
		f.path = nil
		write(t, f.ConfigFile, "# mine\n")
		quiet(t, f.mustRun(t, true))
		quiet(t, f.mustRun(t, false, "app", ""))
		check(t, f.ConfigFile, "# mine\n")
		check(t, f.reposFile, "[repos.app]\nkind = \"git\"\n")
	})
}
