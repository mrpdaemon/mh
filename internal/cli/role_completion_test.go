package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

const (
	partial = ":6\n" // no space after it, and no file names
	last    = ":4\n" // no file names
)

// roleCommands are the commands with the flags of addRoleFlags.
var roleCommands = [][]string{
	{"profile", "new", "x"},
	{"profile", "set", "test"},
	{"task", "new", "x"},
	{"task", "roles", "x"},
	{"task", "run", "x"},
}

// completes checks what mh hands to the shell for the last of args.
func completes(t *testing.T, want string, args ...string) {
	t.Helper()
	code, out, errOut := run(t, append([]string{"__complete"}, args...)...)
	if code != ExitOK || out != want || strings.Contains(errOut, "mh: ") {
		t.Errorf("%q: exit %d, stdout\n%s\nstderr\n%s\nwant\n%s", args, code, out, errOut, want)
	}
}

func TestRoleFlagCompletion(t *testing.T) {
	e := testutil.Env(t)
	writeTestFile(t, e.ConfigFile, `[models]
glm = "zai/glm-5.4"
neon = "gemini-4-neon"
neon-high = "gemini-4-neon-high"
deep = "claude-opus-5-5"
opus = "claude-opus-5-5"
none = ""

[harnesses.bare.headless]
argv = ["bare", "{prompt}"]
prompt_via = "arg"
output.format = "text"

[harnesses.placeholder.headless]
argv = ["{mh}", "{prompt}"]
prompt_via = "arg"
output.format = "text"
`)
	lists := t.TempDir()
	t.Setenv("STUB_MODELS", lists)
	writeTestFile(t, filepath.Join(lists, "fx"), `{"models":[{"id":"zai/glm-5.4","efforts":["low","high"]},{"id":"example/plain"},{"id":"example/a,b"},{"id":"example/free:x=1","efforts":["low","high"]}]}`)
	writeTestFile(t, filepath.Join(lists, "agy"), "gemini-4-neon-high\ngemini-4-neon-low\ngemini-pro-orchestrator\n")
	testutil.StubAgent(t, "agy")
	testutil.StubAgent(t, "pi")
	log := testutil.StubAgent(t, "fx")

	const (
		harnesses     = "agy,\nagy\nbare,\nbare\nclaude-code,\nclaude-code\nfx,\nfx\npi,\npi\n"
		claudeEfforts = "claude-code,opus,low\nclaude-code,opus,medium\nclaude-code,opus,high\nclaude-code,opus,xhigh\nclaude-code,opus,max\n"
	)
	for _, c := range []struct {
		value, want string
		calls       int // of list commands
	}{
		{"", harnesses + partial, 0},
		{"f", harnesses + partial, 0}, // the shell filters

		{"fx,", "fx,zai/glm-5.4\nfx,example/plain\nfx,example/free:x=1\nfx,glm\n" + partial, 1},
		{"fx,zai/g", "fx,zai/glm-5.4\nfx,example/plain\nfx,example/free:x=1\nfx,glm\n" + partial, 1},
		{"agy,", "agy,gemini-4-neon\nagy,gemini-pro-orchestrator\nagy,neon\nagy,neon-high\n" + partial, 1},
		{"pi,", "pi,stub/model\n" + partial, 1},
		{"claude-code,", "claude-code,opus\nclaude-code,sonnet\nclaude-code,haiku\nclaude-code,fable\nclaude-code,deep\nclaude-code,strongest\n" + partial, 0},
		{"bare,", partial, 0},
		{"nope,", partial, 0},
		{",", partial, 0},

		{"fx,zai/glm-5.4,", "fx,zai/glm-5.4,low\nfx,zai/glm-5.4,high\n" + last, 1},
		{"fx,glm,h", "fx,glm,low\nfx,glm,high\n" + last, 1},
		{"fx,example/plain,", last, 1},
		{"fx,,", last, 0},
		{"agy,neon,", "agy,neon,low\nagy,neon,high\n" + last, 1},
		{"agy,neon-high,", last, 1},
		{"agy,gemini-pro-orchestrator,", last, 1},
		{"agy,,", "agy,,minimal\nagy,,low\nagy,,medium\nagy,,high\nagy,,xhigh\nagy,,max\n" + last, 0},
		{"agy,other,", "agy,other,minimal\nagy,other,low\nagy,other,medium\nagy,other,high\nagy,other,xhigh\nagy,other,max\n" + last, 1},
		{"claude-code,opus,", claudeEfforts + last, 0},
		{"pi,stub/model,", "pi,stub/model,off\npi,stub/model,minimal\npi,stub/model,low\npi,stub/model,medium\npi,stub/model,high\npi,stub/model,xhigh\npi,stub/model,max\n" + last, 0},
		{"bare,x,", last, 0},
		{",,", last, 0},

		{"fx,glm,high,", partial, 0},

		// bash garbles these.
		{"fx,example/free:", last, 0},
		{"fx,example/free:x=1,", last, 0},
		{"fx,x=", last, 0},
		{"claude-code,a:b,", last, 0},
	} {
		if err := os.RemoveAll(log); err != nil {
			t.Fatal(err)
		}
		completes(t, c.want, "profile", "new", "x", "--reviewer", c.value)
		b, _ := os.ReadFile(log)
		if n := strings.Count(string(b), "ARGS"); n != c.calls {
			t.Errorf("%q: %d list commands, want %d:\n%s", c.value, n, c.calls, b)
		}
	}

	for _, cmd := range roleCommands {
		for _, role := range []string{"coordinator", "builder", "explorer", "reviewer"} {
			completes(t, "fx,glm,low\nfx,glm,high\n"+last, slices.Concat(cmd, []string{"--" + role, "fx,glm,"})...)
		}
	}
	completes(t, "fx,glm,low\nfx,glm,high\n"+last, "profile", "new", "x", "--reviewer=fx,glm,")

	writeTestFile(t, filepath.Join(lists, "fx.fail"), "not logged in\n")
	completes(t, partial, "profile", "new", "x", "--reviewer", "fx,")
	completes(t, last, "profile", "new", "x", "--reviewer", "fx,glm,")

	writeTestFile(t, e.ConfigFile, "[harnesses.empty.headless]\nargv = []\n") // invalid, but loaded
	completes(t, strings.ReplaceAll(harnesses, "bare,\nbare\n", "")+partial, "profile", "new", "x", "--reviewer", "")
	writeTestFile(t, e.ConfigFile, "not TOML")
	completes(t, last, "profile", "new", "x", "--reviewer", "")
}

func TestRoleFlagCompletionTimeout(t *testing.T) {
	testutil.Env(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "fx"), []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	defer func(d time.Duration) { completionTimeout = d }(completionTimeout)
	completionTimeout = 50 * time.Millisecond
	start := time.Now()
	completes(t, partial, "profile", "new", "x", "--reviewer", "fx,")
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestRoleCompletion(t *testing.T) {
	testutil.Env(t)
	const keys = "reviewer.harness=\nreviewer.model=\nreviewer.effort=\nreviewer.run_as=\nreviewer.permissions=\n"
	for value, want := range map[string]string{
		"":                 "coordinator.\nbuilder.\nexplorer.\nreviewer.\n",
		"re":               "coordinator.\nbuilder.\nexplorer.\nreviewer.\n",
		"coordinator.":     "coordinator.harness=\ncoordinator.model=\ncoordinator.effort=\n",
		"reviewer.":        keys,
		"reviewer.m":       keys,
		"reviewer.model=":  "",
		"reviewer.model=a": "",
		"nope.":            "",
	} {
		for _, cmd := range roleCommands {
			completes(t, want+partial, slices.Concat(cmd, []string{"--role", value})...)
		}
	}
}
