package agentrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// The harness is a script that pushes and fetches, and answers with what happened.
func TestPushBlock(t *testing.T) {
	f := newFixture(t, "")
	origin := testutil.Git(t, f.app, "config", "remote.origin.url")
	scratch := filepath.Join(f.root, "scratch.git")
	testutil.Git(t, f.root, "init", "--quiet", "--bare", scratch)
	script := filepath.Join(f.root, "harness.sh")
	write(t, script, `cd app
try() { "$@" >&2 && echo "ok" || echo "failed"; }
try git push origin HEAD:refs/heads/x
try git push `+origin+` HEAD:refs/heads/x
try git push `+scratch+` HEAD:refs/heads/x
try git fetch origin
git config mh.kept || echo "not kept"
`)
	write(t, os.Getenv("MH_CONFIG"), read(t, os.Getenv("MH_CONFIG"))+`
[harnesses.script.headless]
argv = ["sh", "`+script+`"]
prompt_via = "stdin"
output.format = "text"
`)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "mh.kept")
	t.Setenv("GIT_CONFIG_VALUE_0", "kept")

	for _, c := range []struct{ unset, kept string }{
		{"[]", "kept"},
		{`["GIT_CONFIG_COUNT"]`, "not kept"},
	} {
		f.set("roles.reviewer.harness=script;harnesses.script.unset_env=" + c.unset)
		if o := f.mustRun("{}", false); o.Failure != "" {
			t.Fatalf("unset_env %s: %+v", c.unset, o)
		}
		if got, want := read(t, f.out()), "failed\nfailed\nok\nok\n"+c.kept+"\n"; got != want {
			t.Errorf("unset_env %s: %q, want %q", c.unset, got, want)
		}
		if log := read(t, f.paths().Log); strings.Count(log, "fatal: '/mh blocks pushes to this repo; only the coordinator pushes: ") != 2 {
			t.Errorf("unset_env %s: log:\n%s", c.unset, log)
		}
	}
}

func TestNoRunWithoutPushBlock(t *testing.T) {
	f := newFixture(t, "")
	write(t, filepath.Join(f.taskDir, "app", ".git"), "gitdir: /nowhere\n")
	if o, err := f.run("{}", false); err == nil || !strings.Contains(err.Error(), "can't block pushes, since the remotes of "+filepath.Join(f.taskDir, "app")+" can't be read: ") {
		t.Fatalf("outcome %+v, %v", o, err)
	}
	if _, err := os.Stat(f.record); !os.IsNotExist(err) {
		t.Error("the harness ran")
	}
	if _, err := os.Stat(f.paths().Record); !os.IsNotExist(err) {
		t.Error("a run was recorded")
	}
}
