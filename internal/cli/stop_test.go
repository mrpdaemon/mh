package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestTaskStop(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "t1")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\n")
	writeTestFile(t, filepath.Join(tasks, "plain", "app", ".git"), "gitdir: /nonexistent\n")
	t.Chdir(e.Root)
	check := func(wantCode int, wantOut, wantErr string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"task", "stop"}, args...)...)
		if code != wantCode || out != wantOut || errOut != wantErr {
			t.Errorf("%v: exit %d, want %d\nstdout %q\n  want %q\nstderr %q\n  want %q", args, code, wantCode, out, wantOut, errOut, wantErr)
		}
	}

	for _, args := range [][]string{{"task", "stop"}, {"task", "stop", "t1", "t2"}} {
		if code, _, _ := run(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	if code, _, errOut := run(t, "task", "stop", "plain"); code != ExitFailure || !strings.Contains(errOut, "isn't managed by mh") {
		t.Errorf("unmanaged: exit %d, stderr %q", code, errOut)
	}
	none := "no running session of t1 on record\n"
	check(ExitOK, none, "", "t1")

	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s", "coordinator", pid)
	check(ExitOK, fmt.Sprintf("stopped session s (coordinator, process %d)\n", pid), "", "t1")
	if _, err := procx.Get(pid); err == nil {
		t.Error("it still runs")
	}
	check(ExitOK, none, "", "t1")

	// An fx that has restarted itself for an update.
	pid = sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "fx1", "coordinator", pid)
	err := session.Update(dir, "fx1", func(r *session.Record, _ bool) (bool, error) {
		r.Harness = config.HarnessFx
		return r.End("exit", time.Now()), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	check(ExitOK, fmt.Sprintf("stopped session fx1 (coordinator, process %d)\n", pid), "", "t1")
	check(ExitOK, none, "", "t1")

	// A broken task.toml doesn't matter.
	writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"), "not toml [")
	sessiontest.Put(t, dir, "x", "", 0)
	check(ExitFailure, "", "mh: session x (unknown process) wasn't stopped: mh can't tell which process it is\n"+
		"mh: if it no longer runs, mark it as ended with: mh task stop --force t1\n", "t1")
	check(ExitOK, "marked session x (unknown process) as ended, without a signal: it may still be running\n", "", "--force", "t1")
	check(ExitOK, none, "", "t1")

	sessiontest.Put(t, dir, "own", "coordinator", os.Getpid())
	if code, out, errOut := run(t, "task", "stop", "--force", "t1"); code != ExitFailure || out != "" || !strings.Contains(errOut, "runs inside session own") {
		t.Errorf("own session: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
