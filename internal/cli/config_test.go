package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestConfigShow(t *testing.T) {
	e := testutil.Env(t)
	if err := os.WriteFile(e.ConfigFile, []byte("[tracker]\nkind = \"linear\"\nbogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MH_SET", "runner.kind=foreground")

	code, out, errOut := run(t, "config", "show", "--set", "runner.session=s1")
	if code != ExitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		"kind = \"linear\"  # " + e.ConfigFile,
		"kind = \"foreground\"  # MH_SET",
		"session = \"s1\"  # --set",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "mh: warning: "+e.ConfigFile+": unknown key tracker.bogus") {
		t.Errorf("stderr %q", errOut)
	}

	code, out, _ = run(t, "config", "show", "--json")
	var j struct {
		Config  map[string]any    `json:"config"`
		Sources map[string]string `json:"sources"`
	}
	if code != ExitOK || json.Unmarshal([]byte(out), &j) != nil || j.Sources["runner.kind"] != "MH_SET" {
		t.Errorf("exit %d, json %s", code, out)
	}
}

func TestConfigShowTask(t *testing.T) {
	_, tasks := taskSetup(t)
	taskFile := task.FilePath(filepath.Join(tasks, "t1"))
	const head = "schema = 2\nname = \"t1\"\nissues = [\"ABC-1\"]\n[roles.coordinator]\nharness = \"claude-code\"\n[roles.reviewer]\n"
	writeTestFile(t, taskFile, head+"harness = \"fake\"\n")

	for _, hint := range []string{"t1", "ABC-1"} {
		code, out, errOut := run(t, "config", "show", "--task", hint, "--set", "roles.reviewer.effort=low")
		if code != ExitOK || !strings.Contains(out, "harness = \"fake\"  # task t1\n") ||
			!strings.Contains(out, "model = \"\"  # default for fake\n") || !strings.Contains(out, "effort = \"low\"  # --set\n") {
			t.Errorf("--task %s: exit %d, stderr %q\n%s", hint, code, errOut, out)
		}
	}
	code, out, _ := run(t, "config", "show", "--task", "t1", "--json")
	var j struct{ Sources map[string]string }
	if code != ExitOK || json.Unmarshal([]byte(out), &j) != nil || j.Sources["roles.reviewer.harness"] != "task t1" {
		t.Errorf("--json: exit %d, %s", code, out)
	}
	if _, out, _ := run(t, "config", "show"); strings.Contains(out, "# task") {
		t.Errorf("without --task:\n%s", out)
	}

	// Only the base config's validation covers profiles.
	code, out, errOut := run(t, "config", "show", "--task", "t1", "--set", "profiles.p.roles.reviewer.harness=gone")
	if code != ExitFailure || !strings.Contains(out, "# task t1\n") || !strings.Contains(errOut, "profiles.p.roles.reviewer.harness") {
		t.Errorf("broken profile: exit %d, stderr %q\n%s", code, errOut, out)
	}

	writeTestFile(t, taskFile, head+"harness = \"gone\"\n")
	code, out, errOut = run(t, "config", "show", "--task", "t1")
	if code != ExitFailure || !strings.Contains(out, "harness = \"gone\"  # task t1\n") || !strings.Contains(errOut, taskFile) {
		t.Errorf("invalid roles: exit %d, stderr %q\n%s", code, errOut, out)
	}
	code, out, errOut = run(t, "config", "show", "--task", "t1", "--set", "tracker.kind=jira")
	if code != ExitFailure || !strings.Contains(out, "harness = \"gone\"  # task t1\n") || strings.Count(errOut, "tracker.kind") != 1 ||
		!strings.Contains(errOut, taskFile) || !strings.Contains(errOut, `no harness named "gone"`) {
		t.Errorf("invalid config: exit %d, stderr %q\n%s", code, errOut, out)
	}
	writeTestFile(t, taskFile, head+"timeout = \"1m\"\n")
	code, out, errOut = run(t, "config", "show", "--task", "t1")
	if code != ExitFailure || out != "" || !strings.Contains(errOut, taskFile+": roles.reviewer.timeout: can't be overridden") {
		t.Errorf("bad key: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	writeTestFile(t, filepath.Join(tasks, "v2", "app", ".git"), "gitdir: /nonexistent\n")
	for hint, want := range map[string]string{"v2": "isn't managed by mh", "nope": `no task matches "nope"`} {
		if code, out, errOut := run(t, "config", "show", "--task", hint); code != ExitFailure || out != "" || !strings.Contains(errOut, want) {
			t.Errorf("--task %s: exit %d, stdout %q, stderr %q", hint, code, out, errOut)
		}
	}
	if code, _, _ := run(t, "config", "show", "--task", ""); code != ExitUsage {
		t.Errorf("empty --task: exit %d", code)
	}
}

func TestConfigShowErrors(t *testing.T) {
	testutil.Env(t)
	code, out, errOut := run(t, "config", "show", "--set", "tracker.kind=jira")
	if code != ExitFailure {
		t.Fatalf("exit %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(errOut, "invalid config:") || !strings.Contains(errOut, `tracker.kind (from --set): "jira"`) {
		t.Errorf("stderr %q", errOut)
	}
	if !strings.Contains(out, `kind = "jira"  # --set`) {
		t.Errorf("config not printed on validation errors: %q", out)
	}

	code, _, errOut = run(t, "config", "show", "--set", "novalue")
	if code != ExitUsage || !strings.Contains(errOut, "want key=value") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "config", "show", "--set", "a..b=1")
	if code != ExitUsage || !strings.Contains(errOut, "invalid key") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "config", "show", "--set", "repos.r.slow_init=maybe")
	if code != ExitFailure || !strings.Contains(errOut, "not a valid boolean") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	code, _, _ = run(t, "config", "show", "extra")
	if code != ExitUsage {
		t.Errorf("extra arg: exit %d", code)
	}
}

func TestConfigGet(t *testing.T) {
	e := testutil.Env(t)
	writeTestFile(t, e.ConfigFile, "[repos.\"my.repo\"]\npath = \"/nonexistent/r\"\ninit = [\"make\", \"echo \\\"hi\\\"\"]\n")
	t.Setenv("MH_SET", "runner.session=from env")

	for _, tt := range []struct{ key, value, source string }{
		{"runner.kind", "tmux", "default"},
		{"runner.session", "from env", "MH_SET"},
		{"runner.home_session", "flag", "--set"},
		{`repos."my.repo".path`, "/nonexistent/r", e.ConfigFile},
		{`repos.'my.repo'.init`, `["make", "echo \"hi\""]`, e.ConfigFile},
		{`repos."my.repo".scoping`, "true", "default"},
		{"harnesses.agy.headless.max_arg_bytes", "100000", "default"},
		{"runner.pinned", "[]", "default"},
		{"roles.coordinator.timeout", "", "default"}, // config show leaves it out
	} {
		code, out, errOut := run(t, "config", "get", tt.key, "--set", "runner.home_session=flag")
		if code != ExitOK || out != tt.value+"\n" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", tt.key, code, out, errOut)
		}
		code, out, _ = run(t, "config", "get", "--source", tt.key, "--set", "runner.home_session=flag")
		if want := tt.value + "  # " + tt.source + "\n"; code != ExitOK || out != want {
			t.Errorf("--source %s: exit %d, stdout %q, want %q", tt.key, code, out, want)
		}
	}

	for _, tt := range []struct {
		key, want string
		code      int
	}{
		{"runner.knd", "unknown key runner.knd", ExitFailure},
		{"runner.kind.x", "unknown key runner.kind.x: runner.kind is not a table", ExitFailure},
		{"repos.nope.path", "repos.nope.path is not set", ExitFailure},
		{"repos.nope", "repos.nope is not set", ExitFailure},
		{"runner", "runner is a table; see mh config list runner", ExitFailure},
		{`repos."my.repo"`, `is a table; see mh config list repos."my.repo"`, ExitFailure},
		{"runner..kind", "invalid key", ExitUsage},
		{"", "invalid key", ExitUsage},
	} {
		code, out, errOut := run(t, "config", "get", tt.key)
		if code != tt.code || out != "" || !strings.Contains(errOut, tt.want) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tt.key, code, out, errOut)
		}
	}
	if code, _, _ := run(t, "config", "get"); code != ExitUsage {
		t.Errorf("no key: exit %d", code)
	}

	code, out, errOut := run(t, "config", "get", "runner.kind", "--set", "tracker.kind=jira")
	if code != ExitFailure || out != "tmux\n" || !strings.Contains(errOut, "invalid config:\ntracker.kind") {
		t.Errorf("invalid config: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestConfigList(t *testing.T) {
	e := testutil.Env(t)
	repos := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "repos.toml")
	writeTestFile(t, e.ConfigFile, "[tracker]\nkind = \"linear\"\n[repos.a]\nlabel = \"overridden\"\n")
	writeTestFile(t, repos, "[repos.a]\npath = \"/nonexistent/a\"\nlabel = \"A\"\n[repos.ab]\npath = \"/nonexistent/ab\"\n")
	t.Setenv("MH_SET", "repos.a.slow_init=true")

	code, out, errOut := run(t, "config", "list", "repos.a", "--set", "repos.a.scoping=false")
	want := `repos.a.path = "/nonexistent/a"  # ` + repos + `
repos.a.label = "A"  # ` + repos + `
repos.a.kind = "git"  # default
repos.a.delivery = "merge"  # default
repos.a.final_review = true  # default
repos.a.merge_style = "squash"  # default
repos.a.default_branch = ""  # default
repos.a.init = []  # default
repos.a.slow_init = true  # MH_SET
repos.a.scoping = false  # --set
repos.a.branch_template = ""  # default
`
	if code != ExitOK || out != want {
		t.Errorf("exit %d, stderr %q\n%s\nwant\n%s", code, errOut, out, want)
	}

	if code, out, _ := run(t, "config", "list", "tracker.kind"); code != ExitOK || out != "tracker.kind = \"linear\"  # "+e.ConfigFile+"\n" {
		t.Errorf("full key: exit %d, %q", code, out)
	}
	code, out, _ = run(t, "config", "list")
	if code != ExitOK || !strings.HasPrefix(out, "paths.code_dir = ") || !strings.Contains(out, "\nrepos.ab.path = ") || !strings.Contains(out, "\nrunner.kind = ") {
		t.Errorf("no prefix: exit %d\n%s", code, out)
	}
	for _, prefix := range []string{"repo", "repos.nope", "tracker.kind.x"} {
		if code, out, errOut := run(t, "config", "list", prefix); code != ExitFailure || out != "" || !strings.Contains(errOut, "nothing is set at "+prefix) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", prefix, code, out, errOut)
		}
	}
	if code, _, _ := run(t, "config", "list", "a..b"); code != ExitUsage {
		t.Errorf("malformed prefix: exit %d", code)
	}
	code, out, errOut = run(t, "config", "list", "tracker.kind", "--set", "tracker.kind=jira")
	if code != ExitFailure || out != "tracker.kind = \"jira\"  # --set\n" || !strings.Contains(errOut, "invalid config:") {
		t.Errorf("invalid config: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestConfigEdit(t *testing.T) {
	const valid, invalid, broken = "[runner]\nsession = \"new\"\n", "[runner]\nkind = \"screen\"\n", "[runner\n"
	e := testutil.Env(t)
	// The editor replaces the file with its first argument, if that isn't empty.
	editor := filepath.Join(e.Root, "my editor")
	writeTestFile(t, editor, "#!/bin/sh\n[ $# = 2 ] || exit 9\n[ -z \"$1\" ] || printf \"$1\" >\"$2\"\nexit ${STATUS:-0}\n")
	if err := os.Chmod(editor, 0o755); err != nil {
		t.Fatal(err)
	}
	writes := func(text string) string {
		return "'" + editor + "' '" + strings.ReplaceAll(text, "\n", `\n`) + "'"
	}
	t.Setenv("VISUAL", "")

	for _, tt := range []struct {
		name, before, editor, after string
		code                        int
		errOut                      string
	}{
		{"valid", "", writes(valid), valid, ExitOK, ""},
		{"warning", "", writes("bogus = 1\n"), "bogus = 1\n", ExitOK, "unknown key bogus"},
		{"invalid", valid, writes(invalid), invalid, ExitFailure, "invalid config:\nrunner.kind"},
		{"already broken", broken, writes(valid), valid, ExitOK, ""},
		{"still broken", broken, writes(""), broken, ExitFailure, e.ConfigFile + ": "},
		{"editor fails", valid, "false", valid, ExitFailure, `editor "false": exit status 1`},
		{"editor fails after an edit", valid, "STATUS=3 " + writes(invalid), invalid, ExitFailure, "runner.kind"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			writeTestFile(t, e.ConfigFile, tt.before)
			t.Setenv("EDITOR", tt.editor)
			t.Setenv("MH_SET", "runner.kind=tmux") // must not hide an error in the file
			code, out, errOut := run(t, "config", "edit")
			if code != tt.code || out != "" || !strings.Contains(errOut, tt.errOut) || tt.errOut == "" && errOut != "" {
				t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
			}
			if b, err := os.ReadFile(e.ConfigFile); err != nil || string(b) != tt.after {
				t.Errorf("file %q, %v; want %q", b, err, tt.after)
			}
		})
	}

	t.Setenv("VISUAL", writes(valid))
	t.Setenv("EDITOR", "false")
	if code, _, errOut := run(t, "config", "edit"); code != ExitOK {
		t.Errorf("VISUAL doesn't win: exit %d, stderr %q", code, errOut)
	}

	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	code, _, errOut := run(t, "config", "edit")
	if code != ExitFailure || !strings.Contains(errOut, "$VISUAL") || !strings.Contains(errOut, "$EDITOR") || !strings.Contains(errOut, e.ConfigFile) {
		t.Errorf("no editor: exit %d, stderr %q", code, errOut)
	}
}

func TestConfigEditCreatesFolder(t *testing.T) {
	e := testutil.Env(t)
	testutil.Unsetenv(t, "MH_CONFIG")
	if err := os.RemoveAll(filepath.Dir(e.ConfigFile)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "test -d '"+filepath.Dir(e.ConfigFile)+"' && test ! -e")
	if code, _, errOut := run(t, "config", "edit"); code != ExitOK {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(e.ConfigFile); !os.IsNotExist(err) {
		t.Errorf("config.toml: %v, want it missing", err)
	}
}

// configSet is a config folder for the tests of config set.
type configSet struct {
	dir   string
	files map[string]string // the expected files, by name relative to dir
}

func newConfigSet(t *testing.T, files map[string]string) configSet {
	t.Helper()
	e := testutil.Env(t)
	c := configSet{dir: filepath.Dir(e.ConfigFile), files: map[string]string{"config.toml": ""}}
	for name, text := range files {
		writeTestFile(t, c.path(name), text)
		c.files[name] = text
	}
	return c
}

func (c configSet) path(name string) string { return filepath.Join(c.dir, name) }

// check compares all files in the folder with the expected ones, byte for byte.
func (c configSet) check(t *testing.T) {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(c.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		name, _ := filepath.Rel(c.dir, path)
		got[name] = string(b)
		return err
	})
	if err != nil || !maps.Equal(got, c.files) {
		t.Errorf("%v, files\n%q\nwant\n%q", err, got, c.files)
	}
}

// noCheckout matches the warning about a repo whose path doesn't exist.
var noCheckout = regexp.MustCompile(`^mh: warning: repo \S+: \S+ does not exist\n$`)

// set runs config set and expects it to write text to the named file.
func (c configSet) set(t *testing.T, name, text, printed string, args ...string) {
	t.Helper()
	code, out, errOut := run(t, append([]string{"config", "set"}, args...)...)
	if code != ExitOK || out != "set "+printed+" in "+c.path(name)+"\n" || errOut != "" && !noCheckout.MatchString(errOut) {
		t.Errorf("set %q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
	}
	c.files[name] = text
	c.check(t)
}

func (c configSet) refuses(t *testing.T, wantCode int, want string, args ...string) {
	t.Helper()
	code, out, errOut := run(t, append([]string{"config", "set"}, args...)...)
	if code != wantCode || out != "" || !strings.Contains(errOut, want) {
		t.Errorf("set %q: exit %d, stdout %q, stderr %q, want %q", args, code, out, errOut, want)
	}
	c.check(t)
}

func TestConfigSet(t *testing.T) {
	c := newConfigSet(t, map[string]string{"config.toml": "# mine\n[runner]\nsession = \"a\" # why\n"})
	c.set(t, "config.toml", "# mine\n[runner]\nsession = \"b c\" # why\n", `runner.session = "b c"`, "runner.session", " b c ")
	text := "# mine\n[runner]\nsession = \"b c\" # why\nlayout = \"single\"\n"
	c.set(t, "config.toml", text, `runner.layout = "single"`, "runner.layout", "single")
	text += "\n[identity]\ndisplay_name = \"123\"\n"
	c.set(t, "config.toml", text, `identity.display_name = "123"`, "identity.display_name", "123")
	text += "\n[models]\n\"a=b\" = \"say \\\"hi\\\"\\nagain\"\n"
	c.set(t, "config.toml", text, `models."a=b" = "say \"hi\"\nagain"`, `models."a=b"`, "say \"hi\"\nagain")
	text += "\n[repos.\"my.app\"]\n"
	writeTestFile(t, c.path("config.toml"), text)
	text += "init = [\"make\", \"x\"]\n"
	c.set(t, "config.toml", text, `repos."my.app".init = ["make", "x"]`, `repos.'my.app'.init`, "[\n'make', # first\n'x',\n]")
	text += "slow_init = true\n"
	c.set(t, "config.toml", text, `repos."my.app".slow_init = true`, `repos."my.app".slow_init`, "true")
	c.files["config.toml"] = strings.Replace(text, "[runner]\nsession = \"b c\" # why\nlayout = \"single\"\n",
		"[runner]\nsession = \"b c\" # why\nlayout = \"single\"\npinned = [{dir = \"/\", name = \"x\", panes = [\"\", \"top\"]}]\n", 1)
	c.set(t, "config.toml", c.files["config.toml"], `runner.pinned = [{dir = "/", name = "x", panes = ["", "top"]}]`,
		"runner.pinned", `[{panes = ["", "top"], name = "x", dir = "/"}]`)

	code, out, errOut := run(t, "config", "set", `repos."my.app".slow_init`, "true")
	if code != ExitOK || out != `repos."my.app".slow_init is already true in `+c.path("config.toml")+"\n" || errOut != "" {
		t.Errorf("same value: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	c.check(t)

	for _, tt := range []struct {
		want string
		args []string
	}{
		{"accepts 2 arg(s)", []string{"runner.kind"}},
		{"invalid key", []string{"runner..kind", "x"}},
		{"--file needs a file name", []string{"runner.kind", "tmux", "--file", ""}},
	} {
		c.refuses(t, ExitUsage, tt.want, tt.args...)
	}
}

func TestConfigSetRefuses(t *testing.T) {
	c := newConfigSet(t, map[string]string{
		"config.toml":        "models = {fast = \"haiku\"}\n[repos.a]\ninit = [\n  \"make\",\n]\n[[runner.pinned]]\nname = \"x\"\n",
		"config.d/more.toml": "[repos.b]\ninit = [\n]\n",
	})
	for _, tt := range []struct{ key, value, want string }{
		{"runner.knd", "x", "unknown key runner.knd"},
		{"bogus", "x", "unknown key bogus"},
		{"runner.kind.x", "x", "unknown key runner.kind.x: runner.kind is not a table"},
		{"runner.pinned", "[{name = \"y\", bogus = 1}]", "unknown key runner.pinned.bogus"},
		{"runner", "x", "runner is a table; set its keys instead"},
		{"repos.a", "{}", "repos.a is a table; set its keys instead"},
		{"repos.a.slow_init", "maybe", `repos.a.slow_init: "maybe" is not a valid boolean`},
		{"repos.a.slow_init", "true\nscoping = false", "is not a valid boolean"},
		{"repos.a.init", "[]", "the value of repos.a.init spans several lines; use mh config edit"},
		{"repos.b.init", `["x"]`, "the value of repos.b.init spans several lines; edit it by hand"},
		{"models.fast", "opus", "models is an inline table; use mh config edit"},
		{"runner.pinned", "[]", "[[runner.pinned]] is an array of tables; use mh config edit"},
		{"tracker.kind", "jira", "the config is invalid:\ntracker.kind (from " + c.path("config.toml") + "): \"jira\""},
		{"roles.coordinator.harness", "agy", "To change several keys at once, use mh config edit"},
		{"repos.a.path", "relative", "must be an absolute path"},
	} {
		c.refuses(t, ExitFailure, tt.want, tt.key, tt.value)
	}

	if _, _, errOut := run(t, "config", "set", "tracker.kind", "jira"); !strings.HasSuffix(errOut, " (nothing was changed)\n") {
		t.Errorf("stderr %q doesn't say that nothing was changed", errOut)
	}

	writeTestFile(t, c.path("config.d/more.toml"), "[broken\n")
	c.files["config.d/more.toml"] = "[broken\n"
	c.refuses(t, ExitFailure, c.path("config.d/more.toml")+": ", "runner.kind", "tmux")
}

func TestConfigSetFixesInvalidConfig(t *testing.T) {
	c := newConfigSet(t, map[string]string{"config.toml": "[runner]\nkind = \"screen\"\n"})
	c.refuses(t, ExitFailure, "runner.kind", "runner.session", "x")
	c.set(t, "config.toml", "[runner]\nkind = \"tmux\"\n", `runner.kind = "tmux"`, "runner.kind", "tmux")
}

func TestConfigSetFile(t *testing.T) {
	c := newConfigSet(t, map[string]string{
		"config.toml":     "[runner]\nsession = \"main\"\nkind = \"tmux\"\n",
		"config.d/a.toml": "[runner]\nsession = \"a\"\n",
		"config.d/c.toml": "[runner]\nsession = \"c\"\n",
	})
	c.set(t, "config.d/c.toml", "[runner]\nsession = \"c2\"\n", `runner.session = "c2"`, "runner.session", "c2")
	c.set(t, "config.toml", "[runner]\nsession = \"main\"\nkind = \"foreground\"\n", `runner.kind = "foreground"`, "runner.kind", "foreground")
	c.set(t, "config.d/c.toml", "[runner]\nsession = \"c3\"\n", `runner.session = "c3"`, "runner.session", "c3", "--file", "config.d/c.toml")
	c.set(t, "config.d/a.toml", "[runner]\nsession = \"a\"\nkind = \"tmux\"\n", `runner.kind = "tmux"`, "runner.kind", "tmux", "--file", "./config.d/a.toml")
	c.set(t, "config.d/d.toml", "[runner]\nsession = \"d\"\n", `runner.session = "d"`, "runner.session", "d", "--file", c.path("config.d/d.toml"))

	later := c.path("config.d/d.toml") + " also sets runner.session and would override "
	c.refuses(t, ExitFailure, later+c.path("config.toml"), "runner.session", "x", "--file", "config.toml")
	c.refuses(t, ExitFailure, later+c.path("config.d/c.toml"), "runner.session", "x", "--file", "config.d/c.toml")
	c.refuses(t, ExitFailure, later+c.path("config.d/b.toml"), "runner.session", "x", "--file", "config.d/b.toml")
	for _, f := range []string{"other.toml", "config.d/x.txt", "config.d/sub/x.toml", "config.d", "../config.toml", "/nonexistent/x.toml", "~/x.toml"} {
		c.refuses(t, ExitUsage, "isn't a config file mh reads", "runner.session", "x", "--file", f)
	}
}

func TestConfigSetNewFolder(t *testing.T) {
	e := testutil.Env(t)
	testutil.Unsetenv(t, "MH_CONFIG")
	c := configSet{dir: filepath.Dir(e.ConfigFile), files: map[string]string{}}
	if err := os.RemoveAll(c.dir); err != nil {
		t.Fatal(err)
	}
	c.set(t, "config.toml", "[runner]\nsession = \"x\"\n", `runner.session = "x"`, "runner.session", "x")
	rel, err := filepath.Rel(e.Home, c.dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		t.Skipf("the config folder isn't in HOME: %s", c.dir)
	}
	c.set(t, "config.d/a.toml", "[runner]\nsession = \"y\"\n", `runner.session = "y"`, "runner.session", "y", "--file", "~/"+rel+"/config.d/a.toml")
}

func TestConfigSetEnv(t *testing.T) {
	c := newConfigSet(t, nil)
	t.Setenv("MH_SET", "tracker.kind=jira; broken; runner.session=env; runner . session=env2")
	const text = "[runner]\nsession = \"x\"\n"
	warning := "mh: warning: MH_SET also sets runner.session and overrides " + c.path("config.toml") + "\n"
	for _, printed := range []string{"set runner.session = \"x\"", "runner.session is already \"x\""} {
		code, out, errOut := run(t, "config", "set", "runner.session", "x")
		if code != ExitOK || out != printed+" in "+c.path("config.toml")+"\n" || errOut != warning {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		c.files["config.toml"] = text
		c.check(t)
	}
}

func TestConfigSetRepo(t *testing.T) {
	c := newConfigSet(t, nil)
	main := testutil.Clone(t, testutil.Origin(t))
	if code, _, errOut := run(t, "repo", "add", main, "--name", "app"); code != ExitOK {
		t.Fatalf("repo add: exit %d, stderr %q", code, errOut)
	}
	b, err := os.ReadFile(c.path("config.d/repos.toml"))
	if err != nil {
		t.Fatal(err)
	}
	c.set(t, "config.d/repos.toml", string(b)+"label = \"App\"\n", `repos.app.label = "App"`, "repos.app.label", "App")
	if code, _, errOut := run(t, "repo", "rm", "app"); code != ExitOK {
		t.Errorf("repo rm: exit %d, stderr %q", code, errOut)
	}
}

func TestConfigSetUnregisteredRepo(t *testing.T) {
	c := newConfigSet(t, map[string]string{
		"config.toml":         "[repos]\n",
		"config.d/repos.toml": "[repos.app]\npath = \"/nonexistent/app\"\n",
	})
	const want = `no config file defines a repo named "ap"; register it with mh repo add (nothing was changed)`
	c.refuses(t, ExitFailure, want, "repos.ap.label", "App")
	c.refuses(t, ExitFailure, want, "repos.ap.path", "/nonexistent/ap", "--file", "config.toml")
	c.refuses(t, ExitFailure, want, "repos.ap.label", "App", "--file", "config.d/repos.toml")
	c.refuses(t, ExitFailure, want, "repos.ap.label", "App", "--file", "config.d/new.toml")
	c.refuses(t, ExitFailure, want, "repos.ap.label", "App", "--set", "repos.ap.path=/nonexistent/ap")
	c.set(t, "config.d/new.toml", "[repos.app]\nlabel = \"App\"\n", `repos.app.label = "App"`, "repos.app.label", "App", "--file", "config.d/new.toml")
	t.Setenv("MH_SET", "repos.ap.path=/nonexistent/ap")
	c.refuses(t, ExitFailure, want, "repos.ap.label", "App")
}

func TestConfigSetSymlink(t *testing.T) {
	c := newConfigSet(t, nil)
	real := filepath.Join(t.TempDir(), "dotfiles.toml")
	if err := os.WriteFile(real, []byte("[runner]\nsession = \"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(c.path("config.toml")), os.Symlink(real, c.path("config.toml"))); err != nil {
		t.Fatal(err)
	}
	c.set(t, "config.toml", "[runner]\nsession = \"b\"\n", `runner.session = "b"`, "runner.session", "b")
	if target, err := os.Readlink(c.path("config.toml")); err != nil || target != real {
		t.Errorf("the link is now %q, %v", target, err)
	}
	if fi, err := os.Stat(real); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}
}
