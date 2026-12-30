package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestTaskArchiveDelete(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	set := []string{"--set", "runner.tmux.socket=" + sock}
	for _, name := range []string{"t1", "t2", "t3"} {
		if code, _, errOut := run(t, "task", "new", name, "--repos", "app", "--no-run"); code != ExitOK {
			t.Fatalf("task new %s: %s", name, errOut)
		}
	}
	for _, args := range [][]string{{"task", "archive"}, {"task", "delete", "t1", "t2"}} {
		if code, _, _ := run(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	// t1 and t3 have windows mh recorded; t2's only shares its name.
	tmuxOutput(t, sock, "new-session", "-d", "-s", "mh", "-n", "keep")
	for _, name := range []string{"t1", "t2", "t3"} {
		id := tmuxOutput(t, sock, "new-window", "-d", "-P", "-F", "#{window_id}", "-t", "=mh:", "-n", name)
		if name != "t2" {
			writeTestFile(t, filepath.Join(tasks, name, ".mh", "runner.toml"), "session = \"mh\"\nwindow = \""+id+"\"\n")
		}
	}
	windows := func() string { return tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name}") }

	testutil.Commit(t, filepath.Join(tasks, "t2", "app"), "work.txt", "work\n", "Unmerged")
	testutil.Commit(t, filepath.Join(tasks, "t1", "app"), "work.txt", "work\n", "Unmerged")
	code, _, errOut := run(t, append([]string{"task", "archive", "t1"}, set...)...)
	if code != ExitFailure || !strings.Contains(errOut, "mh: problems:\n  app: branch t1 has commits") ||
		!strings.Contains(errOut, "mh: nothing was changed; fix the problems, or re-run with --force to archive anyway") {
		t.Errorf("refused archive: exit %d, stderr %q", code, errOut)
	}
	if got := windows(); got != "keep\nt1\nt2\nt3" {
		t.Errorf("after a refusal, windows = %q", got)
	}
	code, out, errOut := run(t, append([]string{"task", "delete", "--force", "t2"}, set...)...)
	if code != ExitOK || !strings.Contains(errOut, "mh: problems (going ahead because of --force):") ||
		!strings.Contains(out, "  app: removed worktree, deleted branch t2\n") || !strings.Contains(out, "deleted "+filepath.Join(tasks, "t2")) ||
		!strings.Contains(out, "note: left tmux window t2 in session mh open, since mh didn't record it for this task") {
		t.Errorf("delete --force: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(tasks, "t2")); !os.IsNotExist(err) {
		t.Error("delete left the folder")
	}

	testutil.Git(t, filepath.Join(tasks, "t1", "app"), "push", "--quiet", "origin", "HEAD:main")
	t.Chdir(filepath.Join(tasks, "t1", "app"))
	code, out, errOut = run(t, append([]string{"task", "archive", "t1"}, set...)...)
	archived := filepath.Join(tasks, ".archived-tasks", "t1")
	if code != ExitOK || !strings.Contains(out, "archived to "+archived+"\n") ||
		!strings.Contains(out, "note: your working directory was inside the task folder, and it moved to "+archived) {
		t.Errorf("archive: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	t.Chdir(filepath.Join(tasks, "t3"))
	code, out, errOut = run(t, append([]string{"task", "delete", "t3"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "note: your working directory was inside the task folder, and it no longer exists") {
		t.Errorf("delete: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if got := windows(); got != "keep\nt2" {
		t.Errorf("windows = %q, want keep and t2", got)
	}
}

func TestTeardownSessions(t *testing.T) {
	_, tasks := taskSetup(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	dir := filepath.Join(tasks, "t1")
	refused := func(want string, args ...string) {
		t.Helper()
		code, _, errOut := run(t, append([]string{"task", "archive", "t1"}, args...)...)
		if code != ExitFailure || errOut != want {
			t.Errorf("%v: exit %d, stderr:\n%swant:\n%s", args, code, errOut, want)
		}
	}

	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s", "coordinator", pid)
	running := fmt.Sprintf("mh: session s (coordinator, process %d) is still running", pid)
	live := running + "; use --stop to end it\n"
	refused(live + "mh: nothing was changed; re-run with --stop to archive\n")
	refused(live+"mh: nothing was changed; --force doesn't end sessions, so re-run with --stop --force to archive\n", "--force")

	dirty := filepath.Join(dir, "app", "dirty.txt")
	writeTestFile(t, dirty, "dirty\n")
	problems := "mh: problems:\n  app: uncommitted changes\n"
	refused(problems + live + "mh: nothing was changed; fix the problems and re-run with --stop, or with --stop --force to archive anyway\n")
	refused("mh: problems (skipped by --force):\n  app: uncommitted changes\n"+live+
		"mh: nothing was changed; --force doesn't end sessions, so re-run with --stop --force to archive\n", "--force")
	refused(problems+running+"\nmh: nothing was changed; fix the problems and re-run with --stop, or with --stop --force to archive anyway\n", "--stop")
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}

	sessiontest.Put(t, dir, "x", "", 0)
	code, out, errOut := run(t, "task", "archive", "--stop", "t1")
	if want := fmt.Sprintf("stopped session s (coordinator, process %d)\n", pid); code != ExitFailure || !strings.HasSuffix(out, want) {
		t.Errorf("exit %d, stdout:\n%swant the end:\n%s", code, out, want)
	}
	if want := "mh: session x (unknown process) wasn't stopped: mh can't tell which process it is\n" +
		"mh: if it no longer runs, mark it as ended with: mh task stop --force t1\n" +
		"mh: sessions were stopped, but nothing was removed, since a session couldn't be stopped\n"; errOut != want {
		t.Errorf("stderr:\n%swant:\n%s", errOut, want)
	}

	if code, _, errOut := run(t, "task", "stop", "--force", "t1"); code != ExitOK {
		t.Fatal(errOut)
	}
	pid = sessiontest.Start(t, `cd "$1" || exit; trap 'echo x > dirty.txt; exit' TERM; echo ready; while :; do sleep 0.05; done`, filepath.Join(dir, "app"))
	sessiontest.Put(t, dir, "s2", "coordinator", pid)
	refused(problems+"mh: sessions were stopped, but nothing was removed; fix the problems, or re-run with --force to archive anyway\n", "--stop")
	refused(problems+"mh: nothing was changed; fix the problems, or re-run with --force to archive anyway\n", "--stop")

	pid = sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s3", "extra", pid)
	code, out, errOut = run(t, "task", "delete", "--stop", "--force", "t1")
	if code != ExitOK || !strings.Contains(out, fmt.Sprintf("stopped session s3 (extra, process %d)\n", pid)) || !strings.Contains(out, "deleted "+dir+"\n") {
		t.Errorf("delete --stop --force: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestTeardownSessionStartsMeanwhile(t *testing.T) {
	for _, tt := range []struct {
		name, advice string
		dirty        bool // the first session leaves an uncommitted file
		args         []string
	}{
		{"stop", "re-run with --stop to archive", false, []string{"--stop"}},
		{"stop with problems", "fix the problems and re-run with --stop, or with --stop --force to archive anyway", true, []string{"--stop"}},
		{"stop and force", "re-run with --stop --force to archive", false, []string{"--stop", "--force"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, tasks := taskSetup(t)
			t.Setenv("MH_SET", "runner.kind=terminal")
			if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
				t.Fatal(errOut)
			}
			dir := filepath.Join(tasks, "t1")
			next := sessiontest.Start(t, sessiontest.Sleep)
			sessiontest.Put(t, dir, "next", "coordinator", next)
			// The first session puts the other one's record back when it's stopped.
			record, aside := filepath.Join(dir, ".mh", "sessions", "next.toml"), filepath.Join(e.Root, "next.toml")
			if err := os.Rename(record, aside); err != nil {
				t.Fatal(err)
			}
			dirty, problems := "/dev/null", ""
			if tt.dirty {
				dirty, problems = filepath.Join(dir, "app", "dirty.txt"), "mh: problems:\n  app: uncommitted changes\n"
			}
			first := sessiontest.Start(t, `trap 'echo x > "$3"; mv "$1" "$2"; exit' TERM; echo ready; while :; do sleep 0.05; done`, aside, record, dirty)
			sessiontest.Put(t, dir, "first", "coordinator", first)

			code, out, errOut := run(t, append([]string{"task", "archive", "t1"}, tt.args...)...)
			want := problems + fmt.Sprintf("mh: session next (coordinator, process %d) started meanwhile\n", next) +
				"mh: sessions were stopped, but nothing was removed; " + tt.advice + "\n"
			if code != ExitFailure || errOut != want {
				t.Errorf("exit %d, stderr:\n%swant:\n%s", code, errOut, want)
			}
			if !strings.Contains(out, fmt.Sprintf("stopped session first (coordinator, process %d)\n", first)) {
				t.Errorf("stdout %q", out)
			}
			if _, err := procx.Get(next); err != nil {
				t.Errorf("the new session was stopped: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "app", ".git")); err != nil {
				t.Error(err)
			}
			if got := testutil.Git(t, filepath.Join(dir, "app"), "branch", "--show-current"); got != "t1" {
				t.Errorf("branch %q", got)
			}
		})
	}
}

func TestTaskArchiveAbsorbedBy(t *testing.T) {
	_, tasks := taskSetup(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	// A task named like an issue reference: add-issue can't take it as an argument.
	for _, args := range [][]string{{"t1", "--issue", "ABC-1", "--issue", "ABC-2"}, {"t2", "--issue", "ABC-3"}, {"t3"}, {"t4", "--issue", "Acme/Widgets#12"}, {"big"}, {"abc-9"}} {
		if code, _, errOut := run(t, append([]string{"task", "new", "--repos", "app", "--no-run"}, args...)...); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	for _, args := range [][]string{{"archive", "--absorbed-by", "", "t1"}, {"archive", "--absorbed-by=", "t1"}, {"delete", "--absorbed-by", "big", "t1"}} {
		if code, _, _ := run(t, append([]string{"task"}, args...)...); code != ExitUsage {
			t.Errorf("%q: exit %d", args, code)
		}
	}
	code, out, errOut := run(t, "task", "archive", "--force", "--absorbed-by", "nope", "t1")
	if code != ExitFailure || out != "" || errOut != "mh: --absorbed-by: no task matches \"nope\" (nothing was changed)\n" {
		t.Errorf("unknown survivor: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, out, _ := run(t, "__complete", "task", "archive", "--absorbed-by", ""); !strings.Contains(out, "big\n") {
		t.Errorf("completion: %q", out)
	}

	for _, tt := range []struct{ name, survivor, want string }{
		{"t1", "big", "absorbed by task big, which doesn't have these issues yet: ABC-1, ABC-2\n  mh task add-issue big ABC-1 ABC-2\n"},
		{"t2", "abc-9", "absorbed by task abc-9, which doesn't have these issues yet: ABC-3\n  cd " + filepath.Join(tasks, "abc-9") + " && mh task add-issue ABC-3\n"},
		{"t3", "big", "absorbed by task big\n"},
		{"t4", "big", "absorbed by task big, which doesn't have these issues yet: Acme/Widgets#12\n  mh task add-issue big 'Acme/Widgets#12'\n"},
	} {
		code, out, errOut := run(t, "task", "archive", "--absorbed-by", tt.survivor, tt.name)
		if want := "archived to " + filepath.Join(tasks, ".archived-tasks", tt.name) + "\n" + tt.want; code != ExitOK || !strings.HasSuffix(out, want) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want %q", tt.name, code, out, errOut, want)
		}
	}
}

func TestTaskArchiveAbsorbedByWithNamedTracker(t *testing.T) {
	e, tasks := taskSetup(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"[tracker]\nid_pattern = \"ABC-[0-9]+\"\n[trackers.other]\nkind = \"linear\"\nid_pattern = \"XY-[0-9]+\"\n")
	for _, args := range [][]string{{"t1", "--issue", "XY-1"}, {"t2", "--issue", "XY-2"}, {"xy-9"}, {"zz-9"}} {
		if code, _, errOut := run(t, append([]string{"task", "new", "--repos", "app", "--no-run"}, args...)...); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	for _, tt := range []struct{ name, survivor, want string }{
		{"t1", "xy-9", "yet: XY-1\n  cd " + filepath.Join(tasks, "xy-9") + " && mh task add-issue XY-1\n"},
		{"t2", "zz-9", "yet: XY-2\n  mh task add-issue zz-9 XY-2\n"},
	} {
		code, out, errOut := run(t, "task", "archive", "--absorbed-by", tt.survivor, tt.name)
		if code != ExitOK || !strings.HasSuffix(out, tt.want) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want %q", tt.name, code, out, errOut, tt.want)
		}
	}
}
