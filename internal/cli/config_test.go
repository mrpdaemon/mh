package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestConfigShow(t *testing.T) {
	e := testutil.Env(t)
	if err := os.WriteFile(e.ConfigFile, []byte("[tracker]\nkind = \"linear\"\nbogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MH_SET", "runner.kind=foreground")

	code, out, errOut := run(t, "config", "show", "--set", "runner.tmux.session=s1")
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
	t.Setenv("MH_SET", "runner.tmux.session=from env")

	for _, tt := range []struct{ key, value, source string }{
		{"runner.kind", "tmux", "default"},
		{"runner.tmux.session", "from env", "MH_SET"},
		{"runner.tmux.home_session", "flag", "--set"},
		{`repos."my.repo".path`, "/nonexistent/r", e.ConfigFile},
		{`repos.'my.repo'.init`, `["make", "echo \"hi\""]`, e.ConfigFile},
		{`repos."my.repo".scoping`, "true", "default"},
		{"harnesses.agy.headless.max_arg_bytes", "100000", "default"},
		{"runner.tmux.pinned", "[]", "default"},
		{"roles.builder.harness", "", "default"}, // config show leaves it out
	} {
		code, out, errOut := run(t, "config", "get", tt.key, "--set", "runner.tmux.home_session=flag")
		if code != ExitOK || out != tt.value+"\n" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", tt.key, code, out, errOut)
		}
		code, out, _ = run(t, "config", "get", "--source", tt.key, "--set", "runner.tmux.home_session=flag")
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
repos.a.stacking = "manual"  # default
repos.a.default_branch = ""  # default
repos.a.init = []  # default
repos.a.slow_init = true  # MH_SET
repos.a.scoping = false  # --set
repos.a.branch_template = ""  # default
repos.a.tracker = ""  # default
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
	const valid, invalid, broken = "[runner.tmux]\nsession = \"new\"\n", "[runner]\nkind = \"screen\"\n", "[runner\n"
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
	if code, _, errOut := run(t, "config", "edit"); code != ExitFailure || errOut != "mh: invalid config:\n"+noDefault {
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
	profile, err := os.ReadFile(testutil.ProfileFile(e))
	if err != nil {
		t.Fatal(err)
	}
	c.files["config.d/"+filepath.Base(testutil.ProfileFile(e))] = string(profile)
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
	c := newConfigSet(t, map[string]string{"config.toml": "# mine\n[runner.tmux]\nsession = \"a\" # why\n"})
	c.set(t, "config.toml", "# mine\n[runner.tmux]\nsession = \"b c\" # why\n", `runner.tmux.session = "b c"`, "runner.tmux.session", " b c ")
	text := "# mine\n[runner.tmux]\nsession = \"b c\" # why\nlayout = \"single\"\n"
	c.set(t, "config.toml", text, `runner.tmux.layout = "single"`, "runner.tmux.layout", "single")
	text += "zoom = true\n"
	c.set(t, "config.toml", text, "runner.tmux.zoom = true", "runner.tmux.zoom", "true")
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
	c.files["config.toml"] = strings.Replace(text, "[runner.tmux]\nsession = \"b c\" # why\nlayout = \"single\"\nzoom = true\n",
		"[runner.tmux]\nsession = \"b c\" # why\nlayout = \"single\"\nzoom = true\npinned = [{dir = \"/\", name = \"x\", panes = [\"\", \"top\"]}]\n", 1)
	c.set(t, "config.toml", c.files["config.toml"], `runner.tmux.pinned = [{dir = "/", name = "x", panes = ["", "top"]}]`,
		"runner.tmux.pinned", `[{panes = ["", "top"], name = "x", dir = "/"}]`)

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

func TestConfigSetServicesAndAliases(t *testing.T) {
	const head = "[models]\nlocal = \"p/m\"\n"
	c := newConfigSet(t, map[string]string{"config.toml": head})
	c.refuses(t, ExitFailure, "models.local isn't a table; use mh config edit (nothing was changed)", "models.local.needs", `["stub"]`)
	c.refuses(t, ExitFailure, `harnesses.agy.needs (from `+c.path("config.toml")+`): no service named "stub"`, "harnesses.agy.needs", `["stub"]`)
	c.refuses(t, ExitFailure, "models.new.id (from default): must be set", "models.new.needs", "[]")
	c.refuses(t, ExitFailure, "services.stub is a table; set its keys instead", "services.stub", "x")
	c.refuses(t, ExitFailure, "unknown key models.local.need", "models.local.need", "[]")

	text := head + "\n[services.stub]\ncheck = \"true\"\n"
	c.set(t, "config.toml", text, `services.stub.check = "true"`, "services.stub.check", "true")
	text += "max_parallel = 0\n"
	c.set(t, "config.toml", text, "services.stub.max_parallel = 0", "services.stub.max_parallel", "0")
	text += "\n[harnesses.agy]\nneeds = [\"stub\"]\n"
	c.set(t, "config.toml", text, `harnesses.agy.needs = ["stub"]`, "harnesses.agy.needs", `["stub"]`)
	text += "\n[models.coder]\nid = \"p/c\"\n"
	c.set(t, "config.toml", text, `models.coder.id = "p/c"`, "models.coder.id", "p/c")
	text += "needs = [\"stub\"]\n"
	c.set(t, "config.toml", text, `models.coder.needs = ["stub"]`, "models.coder.needs", `["stub"]`)
	text = strings.Replace(text, `"p/m"`, `"p/n"`, 1)
	c.set(t, "config.toml", text, `models.local = "p/n"`, "models.local", "p/n")

	for key, want := range map[string]string{"models.local": "p/n", "models.coder.id": "p/c", "models.coder.needs": `["stub"]`} {
		if code, out, errOut := run(t, "config", "get", key); code != ExitOK || out != want+"\n" {
			t.Errorf("get %s: exit %d, stdout %q, stderr %q", key, code, out, errOut)
		}
	}
	if code, _, errOut := run(t, "config", "get", "models.coder"); code != ExitFailure || !strings.Contains(errOut, "models.coder is a table; see mh config list models.coder") {
		t.Errorf("get models.coder: exit %d, stderr %q", code, errOut)
	}
}

func TestConfigSetTrackers(t *testing.T) {
	const head = "[tracker]\nkind = \"linear\"\n"
	const repos = "[repos.app]\npath = \"/nonexistent/app\"\n"
	c := newConfigSet(t, map[string]string{"config.toml": head, "config.d/repos.toml": repos})
	c.refuses(t, ExitFailure, `repos.app.tracker (from `+c.path("config.d/repos.toml")+`): no tracker named "github"; the config has default`,
		"repos.app.tracker", "github")
	c.refuses(t, ExitFailure, `trackers.default (from `+c.path("config.toml")+`): the name is reserved`, "trackers.default.kind", "none")
	c.refuses(t, ExitFailure, `trackers.x.kind (from `+c.path("config.toml")+`): "jira" must be one of none, linear, github`, "trackers.x.kind", "jira")
	c.refuses(t, ExitFailure, "trackers.github is a table; set its keys instead", "trackers.github", "none")
	c.refuses(t, ExitFailure, "unknown key trackers.github.team", "trackers.github.team", "ABC")

	text := head + "\n[trackers.github]\nkind = \"none\"\n"
	c.set(t, "config.toml", text, `trackers.github.kind = "none"`, "trackers.github.kind", "none")
	text += "\n[trackers.\"other.ws\"]\nurl_template = \"https://linear.app/<ws>/issue/{id}\"\n"
	c.set(t, "config.toml", text, `trackers."other.ws".url_template = "https://linear.app/<ws>/issue/{id}"`,
		`trackers."other.ws".url_template`, "https://linear.app/<ws>/issue/{id}")
	c.set(t, "config.d/repos.toml", repos+"tracker = \"github\"\n", `repos.app.tracker = "github"`, "repos.app.tracker", "github")
	c.set(t, "config.d/repos.toml", repos+"tracker = \"default\"\n", `repos.app.tracker = "default"`, "repos.app.tracker", "default")

	for key, want := range map[string]string{"repos.app.tracker": "default", "trackers.github.kind": "none", "trackers.github.default_team": ""} {
		if code, out, errOut := run(t, "config", "get", key); code != ExitOK || out != want+"\n" {
			t.Errorf("get %s: exit %d, stdout %q, stderr %q", key, code, out, errOut)
		}
	}
	code, out, errOut := run(t, "config", "show")
	want := "\n[trackers.github]\nkind = \"none\"  # " + c.path("config.toml") + `
default_team = ""  # default
id_pattern = "[A-Z][A-Z0-9]+-[0-9]+"  # default
url_template = ""  # default
default_repo = ""  # default
`
	if code != ExitOK || !strings.Contains(out, want) || !strings.Contains(out, "\ntracker = \"default\"  # "+c.path("config.d/repos.toml")+"\n") {
		t.Errorf("show: exit %d, stderr %q\n%s", code, errOut, out)
	}
	code, out, errOut = run(t, "config", "list", "trackers.github", "--set", "trackers.github.kind=linear")
	want = `trackers.github.kind = "linear"  # --set
trackers.github.default_team = ""  # default
trackers.github.id_pattern = "[A-Z][A-Z0-9]+-[0-9]+"  # default
trackers.github.url_template = ""  # default
trackers.github.default_repo = ""  # default
`
	if code != ExitOK || out != want {
		t.Errorf("list: exit %d, stderr %q\n%s", code, errOut, out)
	}
}

func TestConfigSetTypeProfile(t *testing.T) {
	const quick = "[profiles.quick.roles]\nbuilder = { effort = \"low\" }\n"
	c := newConfigSet(t, map[string]string{"config.toml": quick})
	const key = "types.development.profile"
	from := " (from " + c.path("config.toml") + "): "
	c.refuses(t, ExitFailure, key+from+`no profile named "nope"; want one of quick, test`, key, "nope")
	c.refuses(t, ExitFailure, "types.audit"+from+`unknown type of task "audit"; the types are: development, review`, "types.audit.profile", "quick")
	c.refuses(t, ExitFailure, "types.development is a table; set its keys instead", "types.development", "quick")
	if code, out, _ := run(t, "config", "show"); code != ExitOK || strings.Contains(out, "types") {
		t.Errorf("show without the key: exit %d\n%s", code, out)
	}

	c.set(t, "config.toml", quick+"\n[types.development]\nprofile = \"quick\"\n", key+` = "quick"`, key, "quick")
	if code, out, errOut := run(t, "config", "get", "--source", key); code != ExitOK || out != "quick  # "+c.path("config.toml")+"\n" {
		t.Errorf("get: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, out, _ := run(t, "config", "show"); code != ExitOK || !strings.Contains(out, "\n[types.development]\nprofile = \"quick\"  # "+c.path("config.toml")+"\n") {
		t.Errorf("show: exit %d\n%s", code, out)
	}
	profileChange(t, ExitFailure, "", "mh: quick is the profile for new tasks in "+key+"; change that first, with mh config set "+key+" <name> (nothing was changed)\n", "rm", "quick")
	c.check(t)
	c.set(t, "config.toml", quick+"\n[types.development]\nprofile = \"\"\n", key+` = ""`, key, "")
	profileChange(t, ExitOK, "removed profile quick from "+c.path("config.toml")+"\n", "", "rm", "quick")
}

func TestConfigSetAliasTable(t *testing.T) {
	const services = "[services.a]\ncheck = \"true\"\n"
	for _, text := range []string{
		"[models.m]\nid = \"one\"\nneeds = [\"a\"]\n",
		"[models]\nm.id = \"one\"\nm.needs = [\"a\"]\n",
		"models.m.id = \"one\"\n",
	} {
		c := newConfigSet(t, map[string]string{"config.toml": text + services})
		c.refuses(t, ExitFailure, "models.m is a table in "+c.path("config.toml")+"; set models.m.id instead (nothing was changed)", "models.m", "two")
		c.set(t, "config.toml", strings.Replace(text, "one", "two", 1)+services, `models.m.id = "two"`, "models.m.id", "two")
	}
	c := newConfigSet(t, map[string]string{"config.toml": "[models]\nm = {id = \"one\", needs = [\"a\"]} # why\n" + services})
	c.refuses(t, ExitFailure, "can't set models.m in "+c.path("config.toml")+": models.m is an inline table; use mh config edit (nothing was changed)", "models.m", "two")
	c.set(t, "config.toml", "[models]\nm = {id = \"two\", needs = [\"a\"]} # why\n"+services, `models.m.id = "two"`, "models.m.id", "two")

	c = newConfigSet(t, map[string]string{"config.toml": "models = {fast = \"haiku\", m = \"one\"} # why\n"})
	c.set(t, "config.toml", "models = {fast = \"opus\", m = \"one\"} # why\n", `models.fast = "opus"`, "models.fast", "opus")
}

// A string replaces an alias table from an earlier file, and the other way round.
func TestConfigSetAliasForms(t *testing.T) {
	const (
		services = "[services.a]\ncheck = \"true\"\n"
		str      = "[models]\nm = \"two\"\n"
		inline   = "[models]\nm = {id = \"two\"}\n"
		header   = "[models.m]\nid = \"two\"\n"
	)
	effective := func(t *testing.T, key, want string) {
		t.Helper()
		if code, out, errOut := run(t, "config", "get", key); code != ExitOK || out != want+"\n" {
			t.Errorf("get %s: exit %d, stdout %q, stderr %q", key, code, out, errOut)
		}
	}

	t.Run("table below a string", func(t *testing.T) {
		config := "[models.m]\nid = \"one\"\nneeds = [\"a\"]\n" + services
		c := newConfigSet(t, map[string]string{"config.toml": config, "config.d/m.toml": str})
		for _, kv := range [][]string{{"models.m.id", "three"}, {"models.m.needs", "[]"}} {
			c.refuses(t, ExitFailure, "can't set "+kv[0]+" in "+c.path("config.d/m.toml")+": models.m isn't a table; edit it by hand", kv...)
			for _, file := range []string{"config.toml", "config.d/a.toml"} {
				c.refuses(t, ExitFailure, c.path("config.d/m.toml")+" sets models.m to a value that isn't a table, which would override "+
					kv[0]+" in "+c.path(file)+"; change it there (nothing was changed)", append(kv, "--file", file)...)
			}
		}
		c.refuses(t, ExitFailure, "models.m isn't a table", "models.m.id", "three", "--file", "config.d/m.toml")
		c.set(t, "config.d/z.toml", "[models.m]\nid = \"three\"\n", `models.m.id = "three"`, "models.m.id", "three", "--file", "config.d/z.toml")
		effective(t, "models.m.id", "three")
	})
	t.Run("nothing below a string", func(t *testing.T) {
		c := newConfigSet(t, map[string]string{"config.d/m.toml": str})
		c.refuses(t, ExitFailure, "models.m isn't a table", "models.m.id", "three")
		c.refuses(t, ExitFailure, "would override models.m.id", "models.m.id", "three", "--file", "config.toml")
	})
	t.Run("string below an inline table", func(t *testing.T) {
		c := newConfigSet(t, map[string]string{"config.toml": strings.Replace(str, "two", "one", 1), "config.d/m.toml": inline})
		c.refuses(t, ExitFailure, c.path("config.d/m.toml")+" also sets models.m and would override "+c.path("config.toml"), "models.m", "three", "--file", "config.toml")
		c.refuses(t, ExitFailure, "models.m is an inline table; edit it by hand (nothing was changed)", "models.m", "three")
		effective(t, "models.m.id", "two")
	})
	t.Run("string below a table", func(t *testing.T) {
		c := newConfigSet(t, map[string]string{"config.toml": strings.Replace(str, "two", "one", 1), "config.d/m.toml": header})
		c.refuses(t, ExitFailure, "models.m is a table in "+c.path("config.d/m.toml")+"; set models.m.id instead", "models.m", "three")
		c.refuses(t, ExitFailure, "also sets models.m and would override", "models.m", "three", "--file", "config.toml")
		c.set(t, "config.d/m.toml", strings.Replace(header, "two", "three", 1), `models.m.id = "three"`, "models.m.id", "three")
		effective(t, "models.m.id", "three")
	})
	t.Run("tables that merge", func(t *testing.T) {
		c := newConfigSet(t, map[string]string{"config.toml": header + services, "config.d/m.toml": "[models.m]\nneeds = [\"a\"]\n"})
		c.set(t, "config.toml", strings.Replace(header, "two", "three", 1)+services, `models.m.id = "three"`, "models.m.id", "three")
		effective(t, "models.m.id", "three")
	})
	t.Run("MH_SET", func(t *testing.T) {
		for _, tt := range []struct{ text, env, key, want string }{
			{header, "models.m=env", "models.m.id", "MH_SET sets models.m, which overrides models.m.id in "},
			{str, "models.m.id=env", "models.m", "MH_SET sets models.m.id, which overrides models.m in "},
			{header, "models.m.needs=[]", "models.m.id", ""},
			{header, "models.mm=env", "models.m.id", ""},
		} {
			c := newConfigSet(t, map[string]string{"config.toml": tt.text})
			t.Setenv("MH_SET", tt.env)
			code, _, errOut := run(t, "config", "set", tt.key, "three")
			if tt.want != "" {
				tt.want = "mh: warning: " + tt.want + c.path("config.toml") + "\n"
			}
			if code != ExitOK || errOut != tt.want {
				t.Errorf("%s: exit %d, stderr %q, want %q", tt.env, code, errOut, tt.want)
			}
		}
	})
}

func TestConfigSetRefuses(t *testing.T) {
	c := newConfigSet(t, map[string]string{
		"config.toml":        "models = {fast = {id = \"haiku\"}}\n[repos.a]\ninit = [\n  \"make\",\n]\n[[runner.tmux.pinned]]\nname = \"x\"\n",
		"config.d/more.toml": "[repos.b]\ninit = [\n]\n",
	})
	for _, tt := range []struct{ key, value, want string }{
		{"runner.knd", "x", "unknown key runner.knd"},
		{"bogus", "x", "unknown key bogus"},
		{"runner.kind.x", "x", "unknown key runner.kind.x: runner.kind is not a table"},
		{"runner.tmux.pinned", "[{name = \"y\", bogus = 1}]", "unknown key runner.tmux.pinned.bogus"},
		{"runner", "x", "runner is a table; set its keys instead"},
		{"repos.a", "{}", "repos.a is a table; set its keys instead"},
		{"repos.a.slow_init", "maybe", `repos.a.slow_init: "maybe" is not a valid boolean`},
		{"repos.a.slow_init", "true\nscoping = false", "is not a valid boolean"},
		{"repos.a.init", "[]", "the value of repos.a.init spans several lines; use mh config edit"},
		{"repos.b.init", `["x"]`, "the value of repos.b.init spans several lines; edit it by hand"},
		{"models.fast", "opus", "models.fast is an inline table; use mh config edit"},
		{"runner.tmux.pinned", "[]", "[[runner.tmux.pinned]] is an array of tables; use mh config edit"},
		{"tracker.kind", "jira", "the config is invalid:\ntracker.kind (from " + c.path("config.toml") + "): \"jira\""},
		{"roles.builder.model", "flash", "To change several keys at once, use mh config edit"},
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

func TestConfigRenamedKeys(t *testing.T) {
	c := newConfigSet(t, map[string]string{"config.toml": "[runner]\nkind = \"terminal\"\n"})
	for _, tt := range []struct{ key, want string }{
		{"runner.layout", "runner.layout is now runner.tmux.layout"},
		{"runner.home_session", "runner.home_session is now runner.tmux.home_session"},
		{"runner.session", "runner.session is now runner.tmux.session"},
		{"runner.split", "runner.split is now runner.tmux.split"},
		{"runner.pinned", "runner.pinned is now runner.tmux.pinned"},
		{"runner.pinned.name", "runner.pinned is now runner.tmux.pinned"},
		{"runner.tmux_socket", "runner.tmux_socket is now runner.tmux.socket"},
	} {
		c.refuses(t, ExitFailure, "mh: "+tt.want+"\n", tt.key, "x")
		for _, cmd := range []string{"get", "list"} {
			if code, out, errOut := run(t, "config", cmd, tt.key); code != ExitFailure || out != "" || errOut != "mh: "+tt.want+"\n" {
				t.Errorf("%s %s: exit %d, stdout %q, stderr %q", cmd, tt.key, code, out, errOut)
			}
		}
	}
}

func TestConfigSetFixesInvalidConfig(t *testing.T) {
	c := newConfigSet(t, map[string]string{"config.toml": "[runner]\nkind = \"screen\"\n"})
	c.refuses(t, ExitFailure, "runner.kind", "runner.tmux.session", "x")
	c.set(t, "config.toml", "[runner]\nkind = \"tmux\"\n", `runner.kind = "tmux"`, "runner.kind", "tmux")
}

func TestConfigSetFile(t *testing.T) {
	c := newConfigSet(t, map[string]string{
		"config.toml":     "[runner]\nkind = \"tmux\"\n[runner.tmux]\nsession = \"main\"\n",
		"config.d/a.toml": "[runner.tmux]\nsession = \"a\"\n",
		"config.d/c.toml": "[runner.tmux]\nsession = \"c\"\n",
	})
	c.set(t, "config.d/c.toml", "[runner.tmux]\nsession = \"c2\"\n", `runner.tmux.session = "c2"`, "runner.tmux.session", "c2")
	c.set(t, "config.toml", "[runner]\nkind = \"terminal\"\n[runner.tmux]\nsession = \"main\"\n", `runner.kind = "terminal"`, "runner.kind", "terminal")
	c.set(t, "config.d/c.toml", "[runner.tmux]\nsession = \"c3\"\n", `runner.tmux.session = "c3"`, "runner.tmux.session", "c3", "--file", "config.d/c.toml")
	c.set(t, "config.d/a.toml", "[runner.tmux]\nsession = \"a\"\n\n[runner]\nkind = \"tmux\"\n", `runner.kind = "tmux"`, "runner.kind", "tmux", "--file", "./config.d/a.toml")
	c.set(t, "config.d/d.toml", "[runner.tmux]\nsession = \"d\"\n", `runner.tmux.session = "d"`, "runner.tmux.session", "d", "--file", c.path("config.d/d.toml"))

	later := c.path("config.d/d.toml") + " also sets runner.tmux.session and would override "
	c.refuses(t, ExitFailure, later+c.path("config.toml"), "runner.tmux.session", "x", "--file", "config.toml")
	c.refuses(t, ExitFailure, later+c.path("config.d/c.toml"), "runner.tmux.session", "x", "--file", "config.d/c.toml")
	c.refuses(t, ExitFailure, later+c.path("config.d/b.toml"), "runner.tmux.session", "x", "--file", "config.d/b.toml")
	for _, f := range []string{"other.toml", "config.d/x.txt", "config.d/sub/x.toml", "config.d", "../config.toml", "/nonexistent/x.toml", "~/x.toml"} {
		c.refuses(t, ExitUsage, "isn't a config file mh reads", "runner.tmux.session", "x", "--file", f)
	}
}

func TestConfigSetAddsRunnerTmux(t *testing.T) {
	c := newConfigSet(t, map[string]string{"config.toml": "[runner]\nkind = \"tmux\" # mine\n"})
	c.set(t, "config.toml", "[runner]\nkind = \"tmux\" # mine\n\n[runner.tmux]\nsplit = \"stacked\"\n",
		`runner.tmux.split = "stacked"`, "runner.tmux.split", "stacked")
}

func TestConfigSetNewFolder(t *testing.T) {
	e := testutil.Env(t)
	testutil.Unsetenv(t, "MH_CONFIG")
	c := configSet{dir: filepath.Dir(e.ConfigFile), files: map[string]string{}}
	if err := os.RemoveAll(c.dir); err != nil {
		t.Fatal(err)
	}
	c.set(t, "config.toml", "[runner.tmux]\nsession = \"x\"\n", `runner.tmux.session = "x"`, "runner.tmux.session", "x")
	rel, err := filepath.Rel(e.Home, c.dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		t.Skipf("the config folder isn't in HOME: %s", c.dir)
	}
	c.set(t, "config.d/a.toml", "[runner.tmux]\nsession = \"y\"\n", `runner.tmux.session = "y"`, "runner.tmux.session", "y", "--file", "~/"+rel+"/config.d/a.toml")
}

func TestConfigSetEnv(t *testing.T) {
	c := newConfigSet(t, nil)
	t.Setenv("MH_SET", "tracker.kind=jira; broken; runner.tmux.session=env; runner . tmux . session=env2")
	const text = "[runner.tmux]\nsession = \"x\"\n"
	warning := "mh: warning: MH_SET also sets runner.tmux.session and overrides " + c.path("config.toml") + "\n"
	for _, printed := range []string{"set runner.tmux.session = \"x\"", "runner.tmux.session is already \"x\""} {
		code, out, errOut := run(t, "config", "set", "runner.tmux.session", "x")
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
	if err := os.WriteFile(real, []byte("[runner.tmux]\nsession = \"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(c.path("config.toml")), os.Symlink(real, c.path("config.toml"))); err != nil {
		t.Fatal(err)
	}
	c.set(t, "config.toml", "[runner.tmux]\nsession = \"b\"\n", `runner.tmux.session = "b"`, "runner.tmux.session", "b")
	if target, err := os.Readlink(c.path("config.toml")); err != nil || target != real {
		t.Errorf("the link is now %q, %v", target, err)
	}
	if fi, err := os.Stat(real); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}
}

func TestLoadConfigCancelled(t *testing.T) {
	e := testutil.Env(t)
	writeTestFile(t, e.ConfigFile, "[repos.r]\npath = \""+e.Root+"\"\n")
	cmd := &cobra.Command{}
	ctx, cancel := context.WithCancel(context.Background())
	cmd.SetContext(ctx)
	if _, err := loadConfigWith(cmd, config.Options{}); err == nil || !strings.HasPrefix(err.Error(), "invalid config:\n") {
		t.Errorf("error %v", err)
	}
	cancel()
	_, err := loadConfigWith(cmd, config.Options{})
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "the config wasn't fully checked:\n") {
		t.Errorf("cancelled: error %v", err)
	}
}
