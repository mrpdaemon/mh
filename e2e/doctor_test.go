package e2e

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestDoctor checks a task with a coordinator in tmux. That's agy, since for
// Claude Code doctor also reads its system-wide settings.
func TestDoctor(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	bin := filepath.Join(e.Root, "bin")
	writeFile(t, filepath.Join(bin, "agy"), "#!/bin/sh\n[ \"$1\" = --version ] && { echo 1.6.4; exit; }\nexec sleep 1000\n")
	if err := os.Chmod(filepath.Join(bin, "agy"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", strings.Join([]string{bin, filepath.Dir(mhBin), os.Getenv("PATH")}, string(os.PathListSeparator)))
	app := testutil.Clone(t, testutil.Origin(t))
	tasks := filepath.Join(e.Root, "tasks")
	base := "[paths]\ntasks_dir = \"" + tasks + "\"\n[runner]\ntmux_socket = \"" + sock + "\"\n" +
		"[roles]\ncoordinator = { harness = \"agy\", model = \"\" }\nbuilder = { model = \"\" }\nexplorer = { model = \"\" }\n"
	writeFile(t, e.ConfigFile, base+"[repos.app]\npath = \""+app+"\"\n")

	r := mh(t, e.Root, nil, "doctor")
	if r.code != 0 || r.stderr != "" || !strings.HasSuffix(r.stdout, "\n0 failures, 0 warnings, 20 ok\n") {
		t.Fatalf("no tasks: %+v", r)
	}

	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app")
	type finding struct{ Group, Name, Status, Message, Fix string }
	// doctor returns what isn't ok, by group and name.
	doctor := func(code int) map[string]finding {
		t.Helper()
		r := mh(t, e.Root, nil, "doctor", "--json")
		var all []finding
		if err := json.Unmarshal([]byte(r.stdout), &all); err != nil || r.code != code || r.stderr != "" {
			t.Fatalf("doctor --json: %v, want exit %d: %+v", err, code, r)
		}
		problems := map[string]finding{}
		for _, f := range all {
			if f.Status != "ok" {
				problems[f.Group+"/"+f.Name] = f
			}
		}
		return problems
	}
	var problems map[string]finding
	for deadline := time.Now().Add(10 * time.Second); len(problems) == 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		problems = doctor(0) // until the agent pane's shell has started agy
	}
	// The command may still be agy, before its script turns into sleep.
	if f := problems["hooks/task t1"]; len(problems) != 1 || f.Status != "warn" ||
		!strings.Contains(f.Message, " runs in the coordinator's pane, but mh has no record of a running session; agy reports none before the first prompt") {
		t.Errorf("a coordinator without a session: %+v", problems)
	}

	testutil.KillTmux(sock)
	writeFile(t, filepath.Join(tasks, "t1", ".agents", "hooks.json"), "{}")
	before := testutil.Tree(t, e.Root)
	problems = doctor(0)
	if f := problems["tasks/task t1"]; len(problems) != 1 || f.Status != "warn" || f.Message != "missing or out of date: .agents/hooks.json" || !strings.Contains(f.Fix, "/mh-new-task") {
		t.Errorf("an old file: %+v", problems)
	}
	if !maps.Equal(before, testutil.Tree(t, e.Root)) {
		t.Error("doctor changed something")
	}

	writeFile(t, e.ConfigFile, base)
	if f := doctor(1)["config/repo app"]; f.Status != "fail" || f.Fix != "mh repo add <path> --name app" {
		t.Errorf("a repo that isn't registered: %+v", f)
	}
}
