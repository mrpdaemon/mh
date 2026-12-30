package setup

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	bin             string            // the stubs of the harnesses
	path            []string          // the commands on PATH
	broken          map[string]string // harnesses whose stub fails -> what it does instead
	withoutTmux     bool              // --without-tmux
}

// newFixture is a home folder without a config, where tmux, claude and agy are on PATH.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	e := testutil.Env(t)
	testutil.NoProfile(t, e)
	testutil.Unsetenv(t, "MH_CONFIG")
	f := &fixture{
		bin:         t.TempDir(),
		broken:      map[string]string{},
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

// lists has what the stubs of the harnesses print as their models, shortened from
// the real output, and for claude, which has no such command, its version.
var lists = map[string]string{
	"claude": "2.1.400 (Claude Code)\n",
	"agy":    "gemini-4-neon-high\tGemini Neon (High)\ngemini-4-neon-low\tGemini Neon (Low)\n",
	"fx": `{"kind":"models","models":[{"id":"anthropic/claude-sonnet-5.6","name":"Claude Sonnet 5.6","efforts":["low","high"]},` +
		`{"id":"example/plain","name":"Plain","efforts":[]},{"id":"example/some","name":"Some","efforts":["none","high"]}]}` + "\n",
	"pi": "provider   model             context\nanthropic  claude-fable-5-2  1M\nllama.cpp  default           128K\n",
}

// lookPath finds the commands in f.path, as stubs that list their models.
func (f *fixture) lookPath(name string) (string, error) {
	if !slices.Contains(f.path, name) {
		return "", exec.ErrNotFound
	}
	path := filepath.Join(f.bin, name)
	body := cmp.Or(f.broken[name], "case $1 in --version) echo '9.9.9';; *) cat <<'EOF'\n"+lists[name]+"EOF\n;; esac")
	if name == "claude" {
		body = "echo '" + strings.TrimSpace(lists[name]) + "'"
	}
	return path, os.WriteFile(path, []byte("#!/bin/sh\nPATH=/usr/bin:/bin\n"+body+"\n"), 0o755)
}

func (f *fixture) runWith(yes bool, in io.Reader, out io.Writer) error {
	return Run(context.Background(), Options{Yes: yes, WithoutTmux: f.withoutTmux, In: in, Out: out, LookPath: f.lookPath})
}

func (f *fixture) run(yes bool, answers ...string) (string, error) {
	in := ""
	if len(answers) > 0 {
		in = strings.Join(answers, "\n") + "\n"
	}
	var out bytes.Buffer
	err := f.runWith(yes, strings.NewReader(in), &out)
	return out.String(), err
}

// answers maps a question, or the title of its menu, to the answers it gets.
type answers map[string][]string

// user answers the questions in out, with Enter if there's nothing else to say.
type user struct {
	out     bytes.Buffer
	seen    int // how much of out is already answered
	answers answers
	current string // the question that's asked again if there's no other title
	reads   int
}

// roleQuestion matches the questions about the roles, so that one without an answer
// doesn't get another one's.
var roleQuestion = regexp.MustCompile(`(Coordinator|Builder|Explorer|Reviewer)'s (harness|model|effort)|` + regexp.QuoteMeta(changeQ))

func (u *user) Read(p []byte) (int, error) {
	if u.reads++; u.reads > 60 {
		return 0, errors.New("the wizard asks too much")
	}
	text := u.out.String()[u.seen:]
	u.seen = u.out.Len()
	last := -1
	if loc := roleQuestion.FindAllStringIndex(text, -1); loc != nil {
		last, u.current = loc[len(loc)-1][0], ""
	}
	for question := range u.answers {
		if i := strings.LastIndex(text, question); i >= last && i >= 0 {
			last, u.current = i, question
		}
	}
	answer := ""
	if left := u.answers[u.current]; len(left) > 0 {
		answer, u.answers[u.current] = left[0], left[1:]
	}
	return copy(p, answer+"\n"), nil
}

// answer runs the wizard with the answers to some questions, all of which have to be used.
func (f *fixture) answer(t *testing.T, a answers) (string, error) {
	t.Helper()
	u := &user{answers: maps.Clone(a)}
	err := f.runWith(false, u, &u.out)
	for question, left := range u.answers {
		if len(left) > 0 && err == nil {
			t.Errorf("%s: %q wasn't asked for:\n%s", question, left, u.out.String())
		}
	}
	return u.out.String(), err
}

func (f *fixture) mustAnswer(t *testing.T, a answers) string {
	t.Helper()
	out, err := f.answer(t, a)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return out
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

// defaultConfig is what --yes writes.
const defaultConfig = header + defaultPaths + `
[tracker]
kind = "none"

[branch]
standalone_template = "{task}"
` + defaultProfile

// enterConfig is what Enter for every question writes.
const enterConfig = header + defaultPaths + defaultProfile

const defaultPaths = `
[paths]
code_dir = "~/Code"
tasks_dir = "{code_dir}/tasks"
`

const defaultProfile = `
[roles]
profile = "default"

[profiles.default.roles]
coordinator = { harness = "claude-code" }
reviewer = { harness = "agy" }
`

// enter returns n empty answers, which take the defaults.
func enter(n int) []string { return make([]string, n) }

// questions is how many there are with newFixture's harnesses, the confirmation
// included: 2 folders, the roles, the tracker, the branch prefix and the confirmation.
const questions = 6

func TestDefaults(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "app")
	out := f.mustAnswer(t, nil)
	check(t, f.ConfigFile, enterConfig)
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
	contains(t, out, "\n  Files     ~/.config/mh/config.toml (new)\n\nwrote "+f.ConfigFile)
	lacks(t, out, "1/4", "Folders and repos", header, writeQuestion)
	if n := strings.Count(out, "ROLE "); n != 1 {
		t.Errorf("%d tables:\n%s", n, out)
	}

	out = f.mustRun(t, true)
	check(t, f.ConfigFile, defaultConfig)
	contains(t, out, "nothing was changed")
}

// --yes writes what follows from the tracker in config.d.
func TestYesTrackerInDropIn(t *testing.T) {
	for dropIn, want := range map[string]string{
		"kind = \"none\"\n":                                "",
		"kind = \"linear\"\n":                              "\n[tracker]\ndefault_team = \"\"\nid_pattern = \"[A-Z][A-Z0-9]+-[0-9]+\"\n",
		"kind = \"linear\"\ndefault_team = \"XY\"\n":       "\n[tracker]\nid_pattern = \"XY-[0-9]+\"\n",
		"default_team = \"XY\"\n":                          "\n[tracker]\nkind = \"none\"\n",
		"kind = \"linear\"\nid_pattern = \"X-[0-9]\"\n":    "\n[tracker]\ndefault_team = \"\"\n",
		"kind = \"github\"\n":                              "",
		"kind = \"github\"\ndefault_repo = \"acme/app\"\n": "",
	} {
		t.Run(dropIn, func(t *testing.T) {
			f := newFixture(t)
			f.dropIn(t, "[tracker]\n"+dropIn)
			f.mustRun(t, true)
			check(t, f.ConfigFile, strings.Replace(defaultConfig, "\n[tracker]\nkind = \"none\"\n", want, 1))
		})
	}
}

// --yes names the keys of a GitHub tracker that config.d sets.
func TestYesNotesGitHubTracker(t *testing.T) {
	const kind, repo = "tracker.kind is already set in ", "tracker.default_repo is already set in "
	f := newFixture(t)
	mine := f.dropIn(t, "[tracker]\nkind = \"github\"\ndefault_repo = \"acme/app\"\n")
	contains(t, f.mustRun(t, true), "  "+kind+mine+"\n  "+repo+mine+"\n")

	f = newFixture(t)
	mine = f.dropIn(t, "[tracker]\nkind = \"github\"\n")
	out := f.mustRun(t, true)
	contains(t, out, "  "+kind+mine+"\n")
	lacks(t, out, repo)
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
			out := f.mustAnswer(t, answers{"Repos in ": strings.Split(strings.TrimRight(answer, "\n"), "\n")})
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
	out := f.mustAnswer(t, answers{
		"Code folder": {"src", "~/file", "~/src"}, "Tasks folder": {"{nope}/x", "~/tasks"}, "Repos in ": {"app"},
	})
	contains(t, out, `"src" must be an absolute path`, f.Home+"/file isn't a folder", "unknown variable {nope}")
	if c := load(t); c.Paths.CodeDir != src || c.Paths.TasksDir != filepath.Join(f.Home, "tasks") || c.Repos["app"].Path != filepath.Join(src, "app") {
		t.Errorf("paths %+v, repo %+v", c.Paths, c.Repos["app"])
	}
}

func TestNothingWritten(t *testing.T) {
	for name, answers := range map[string][]string{
		"no input":        nil,
		"ends early":      enter(4),
		"ends at the end": enter(questions - 1),
		"no":              append(enter(questions-1), "maybe", "n"),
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
			in := io.MultiReader(strings.NewReader(strings.Repeat("\n", questions-1)+"y"), tc.end)
			err := f.runWith(false, in, new(bytes.Buffer))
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

func TestInvalidConfig(t *testing.T) {
	f := newFixture(t)
	bad := filepath.Join(filepath.Dir(f.reposFile), "a.toml")
	write(t, bad, "[runner]\nkind = \"x\"\n")
	for _, yes := range []bool{false, true} {
		if _, err := f.run(yes, enter(questions)...); err == nil || !strings.Contains(err.Error(), bad) {
			t.Errorf("yes %v: err = %v", yes, err)
		}
	}
	check(t, f.ConfigFile, "")
}

func TestMissingMHConfig(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "app")
	custom := filepath.Join(f.Root, "custom", "mh.toml")
	t.Setenv("MH_CONFIG", custom)
	f.mustAnswer(t, answers{"Repos in ": {"app"}})
	check(t, custom, enterConfig)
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
	in := writeOnRead{strings.NewReader(strings.Repeat("\n", questions)), func() { write(t, f.ConfigFile, "# other\n") }}
	err := f.runWith(false, in, new(bytes.Buffer))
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
		{name: "yes", answers: append([]string{"y"}, enter(questions)...), asks: true},
		{name: "yes, on the second try", answers: append([]string{"sure", "YES"}, enter(questions)...), asks: true},
		{name: "no", answers: append([]string{"n"}, enter(questions)...), err: again, asks: true},
		{name: "Enter", answers: enter(questions), err: again, asks: true},
		{name: "end of input", err: again, asks: true},
		{name: "--yes", yes: true, err: "add --without-tmux; nothing was written"},
		{name: "--yes with answers", yes: true, answers: []string{"y"}, err: "add --without-tmux; nothing was written"},
		{name: "--without-tmux", flag: true, answers: enter(questions)},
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
			want := enterConfig
			if tc.yes {
				want = defaultConfig
			}
			check(t, f.ConfigFile, terminalConfig+strings.TrimPrefix(want, header))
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
		const mine = "# mine\n[roles]\nprofile = \"a\"\n[profiles.a.roles.coordinator]\nharness = \"claude-code\"\n"
		write(t, f.ConfigFile, mine)
		quiet(t, f.mustRun(t, true))
		quiet(t, f.mustRun(t, false, "app", ""))
		check(t, f.ConfigFile, mine)
		check(t, f.reposFile, "[repos.app]\nkind = \"git\"\n")
	})
}
