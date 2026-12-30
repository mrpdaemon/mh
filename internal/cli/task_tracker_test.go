package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// trackerSetup is taskSetup with [tracker] on Linear and repo lib on tracker github.
func trackerSetup(t *testing.T) (tasks string) {
	t.Helper()
	e, tasks := taskSetup(t)
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"tracker = \"github\"\n[tracker]\nkind = \"linear\"\n[trackers.github]\n[trackers.other]\nkind = \"linear\"\n")
	return tasks
}

type trackerInfo struct {
	Name, Kind, From, Unknown string
	Mixed                     []string
}

func TestTaskTrackerUsage(t *testing.T) {
	tasks := trackerSetup(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"new", "t1", "--repos", "app", "--no-run", "--tracker", "nope"}, `no tracker named "nope"; the config has default, github, other`},
		{[]string{"new", "t1", "--repos", "app", "--no-run", "--tracker", ""}, "--tracker needs a tracker's name"},
		{[]string{"tracker", "t1", "--use", "nope"}, `no tracker named "nope"; the config has default, github, other`},
		{[]string{"tracker", "t1", "--use", ""}, "--use needs a tracker's name"},
		{[]string{"tracker", "t1", "--use", "github", "--unset"}, "--use and --unset can't be combined"},
		{[]string{"tracker", "t1", "t2"}, "accepts at most 1 arg"},
	} {
		if code, _, errOut := run(t, append([]string{"task"}, tc.args...)...); code != ExitUsage || !strings.Contains(errOut, tc.want) {
			t.Errorf("%q: exit %d, stderr %q, want %q", tc.args, code, errOut, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(tasks, "t1")); !os.IsNotExist(err) {
		t.Error("a refused task new created the folder")
	}
	for _, args := range [][]string{{"new", "t1", "--tracker", ""}, {"tracker", "t1", "--use", ""}} {
		if _, out, _ := run(t, append([]string{"__complete", "task"}, args...)...); !strings.HasPrefix(out, "default\ngithub\nother\n") {
			t.Errorf("completion of %q: %q", args, out)
		}
	}
}

func TestTaskTracker(t *testing.T) {
	tasks := trackerSetup(t)
	const (
		repos  = "github (kind none), from its repos"
		mixed  = "default (kind linear), since its repos' trackers differ (default, github); mh task tracker mixed --use <name> picks one"
		chosen = "other (kind linear), chosen for this task"
		seen   = "a running coordinator sees the change the next time it loads its instructions (mh role coordinator)"
	)
	for _, tc := range []struct {
		name string
		args []string
		text string // "" if only mh task tracker has a line
		want trackerInfo
	}{
		{"plain", []string{"--repos", "app"}, "", trackerInfo{Name: "default", Kind: "linear", From: "default", Mixed: []string{}}},
		{"repos", []string{"--repos", "lib"}, repos, trackerInfo{Name: "github", Kind: "none", From: "repos", Mixed: []string{}}},
		{"mixed", []string{"--repos", "app,lib"}, mixed, trackerInfo{Name: "default", Kind: "linear", From: "default", Mixed: []string{"default", "github"}}},
		{"chosen", []string{"--repos", "app,lib", "--tracker", "other"}, chosen, trackerInfo{Name: "other", Kind: "linear", From: "task", Mixed: []string{}}},
	} {
		code, out, errOut := run(t, append([]string{"task", "new", tc.name, "--no-run"}, tc.args...)...)
		if code != ExitOK || tc.text == "" && strings.Contains(out, "tracker") || tc.text != "" && !strings.Contains(out, "\n  tracker: "+tc.text+"\n") {
			t.Errorf("%s: task new: exit %d, stdout %q, stderr %q", tc.name, code, out, errOut)
		}
		if _, out, _ := run(t, "task", "status", tc.name); tc.text == "" && strings.Contains(out, "tracker") || tc.text != "" && !strings.Contains(out, "\ntracker:      "+tc.text+"\n") {
			t.Errorf("%s: task status:\n%s", tc.name, out)
		}
		text := tc.text
		if text == "" {
			text = "default (kind linear), the config's [tracker]"
		}
		if code, out, errOut := run(t, "task", "tracker", tc.name); code != ExitOK || out != "task "+tc.name+": tracker "+text+"\n" || errOut != "" {
			t.Errorf("%s: task tracker: exit %d, stdout %q, stderr %q", tc.name, code, out, errOut)
		}
		for _, cmd := range []string{"status", "tracker"} {
			_, out, _ := run(t, "task", cmd, tc.name, "--json")
			var got struct{ Tracker trackerInfo }
			if err := json.Unmarshal([]byte(out), &got); err != nil || !reflect.DeepEqual(got.Tracker, tc.want) {
				t.Errorf("%s: task %s --json: %v, %+v, want %+v", tc.name, cmd, err, got.Tracker, tc.want)
			}
		}
	}

	if code, _, errOut := run(t, "task", "new", "mixed", "--repos", "app", "--no-run", "--tracker", "github"); code != ExitFailure ||
		!strings.Contains(errOut, "records no tracker; mh task tracker mixed --use github changes that (nothing was changed)") {
		t.Errorf("--tracker for an existing task: exit %d, stderr %q", code, errOut)
	}

	t.Chdir(filepath.Join(tasks, "mixed", "app"))
	for _, tc := range []struct{ flag, want string }{
		{"--unset", "task mixed: tracker " + mixed + "\nnothing to change\n"},
		{"--use=other", "task mixed: tracker " + chosen + "\n" + seen + "\n"},
		{"--use=other", "task mixed: tracker " + chosen + "\nnothing to change\n"},
		{"--unset", "task mixed: tracker " + mixed + "\n" + seen + "\n"},
	} {
		if code, out, errOut := run(t, "task", "tracker", tc.flag); code != ExitOK || out != tc.want || errOut != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q\nwant %q", tc.flag, code, out, errOut, tc.want)
		}
	}
	// The global --set still overrides the config.
	if _, out, _ := run(t, "task", "tracker", "--set", "repos.app.tracker=github"); out != "task mixed: tracker "+repos+"\n" {
		t.Errorf("with --set: %q", out)
	}
	code, out, errOut := run(t, "task", "tracker", "--use", "github", "--json")
	var got struct {
		Task    string
		Tracker trackerInfo
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != ExitOK || got.Task != "mixed" || got.Tracker.Name != "github" || got.Tracker.From != "task" ||
		errOut != "mh: note: "+seen+"\n" {
		t.Errorf("--use --json: exit %d, %v, stdout %q, stderr %q", code, err, out, errOut)
	}
}

func TestTaskTrackerNotInConfig(t *testing.T) {
	tasks := trackerSetup(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "lib", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	if err := task.Update(filepath.Join(tasks, "t1"), func(f *task.File) error { f.Tracker = "old"; return nil }); err != nil {
		t.Fatal(err)
	}
	const want = `github (kind none), from its repos; the one chosen for this task, "old", isn't in the config (mh task tracker t1 --unset drops it)`
	if code, out, _ := run(t, "task", "tracker", "t1"); code != ExitOK || out != "task t1: tracker "+want+"\n" {
		t.Errorf("task tracker: exit %d, %q", code, out)
	}
	if _, out, _ := run(t, "task", "status", "t1"); !strings.Contains(out, "\ntracker:      "+want+"\n") {
		t.Errorf("task status:\n%s", out)
	}
	if code, out, _ := run(t, "task", "tracker", "t1", "--unset"); code != ExitOK || !strings.HasPrefix(out, "task t1: tracker github (kind none), from its repos\n") {
		t.Errorf("--unset: exit %d, %q", code, out)
	}

	writeTestFile(t, filepath.Join(tasks, "t1", ".mh", "task.toml"), "schema = ")
	if code, out, errOut := run(t, "task", "tracker", "t1"); code != ExitFailure || out != "" || !strings.Contains(errOut, "task.toml: toml: ") {
		t.Errorf("a broken task.toml: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, out, _ := run(t, "task", "status", "t1", "--json"); !strings.Contains(out, `"tracker": null`) {
		t.Errorf("status with a broken task.toml:\n%s", out)
	}
}

func TestTrackerAfterWorktreeChanges(t *testing.T) {
	e, tasks := taskSetup(t)
	extra := testutil.Clone(t, testutil.Origin(t))
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"tracker = \"github\"\n[repos.more]\npath = \""+extra+"\"\ntracker = \"github\"\n[tracker]\nkind = \"linear\"\n[trackers.github]\n")
	mixed := func(name string) string {
		return "default (kind linear), since its repos' trackers differ (default, github); mh task tracker " + name + " --use <name> picks one"
	}
	const repos, plain = "github (kind none), from its repos", "default (kind linear), the config's [tracker]"
	// step runs a command and checks its tracker line; "" means none.
	step := func(want string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"task"}, args...)...)
		if code != ExitOK || want == "" && strings.Contains(out, "tracker") || want != "" && !strings.Contains(out, "tracker: "+want+"\n") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q, want the tracker line %q", args, code, out, errOut, want)
		}
	}
	jsonStep := func(name string, isMixed bool, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append(append([]string{"task"}, args...), "--json")...)
		var got struct{ Tracker *trackerInfo }
		if err := json.Unmarshal([]byte(out), &got); err != nil || code != ExitOK || got.Tracker == nil || got.Tracker.Name != name || (len(got.Tracker.Mixed) > 0) != isMixed {
			t.Errorf("%q --json: exit %d, %v, stdout %q, stderr %q", args, code, err, out, errOut)
		}
	}

	step("", "new", "t1", "--repos", "app", "--no-run")
	step("", "add-worktree", "t1", "app", "--name", "x")
	step(mixed("t1"), "add-worktree", "t1", "more", "--name", "x")
	step("", "add-repo", "t1", "lib") // they differed already
	step("", "rm-worktree", "t1", "app-x")

	step(repos, "new", "t2", "--repos", "lib", "--no-run")
	step("", "add-repo", "t2", "more")
	step(mixed("t2"), "add-repo", "t2", "app")
	step("", "add-repo", "t2", "app") // set up already

	step("", "new", "t3", "--repos", "app", "--no-run")
	step(mixed("t3"), "add-worktree", "t3", "more", "--name", "x")
	step(plain, "rm-worktree", "t3", "more-x")
	jsonStep("default", true, "add-worktree", "t3", "more", "--name", "x")
	jsonStep("default", false, "rm-worktree", "t3", "more-x")

	// The task's own choice stays, whatever its repos are.
	step("github (kind none), chosen for this task", "new", "t4", "--repos", "app", "--tracker", "github", "--no-run")
	step("", "add-repo", "t4", "lib")

	// The worktree counts even if its init fails.
	step("", "new", "t5", "--repos", "app", "--no-run")
	code, out, _ := run(t, "task", "add-repo", "t5", "more", "--set", `repos.more.init=["exit 3"]`)
	if code != ExitFailure || !strings.Contains(out, "more (init): FAILED") || !strings.HasSuffix(out, "  tracker: "+mixed("t5")+"\n") {
		t.Errorf("a failed init: exit %d, %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(tasks, "t5", "more")); err != nil {
		t.Error(err)
	}
}
