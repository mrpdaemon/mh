package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// A task from before tasks had types is a development task, and says so once something
// writes its task.toml.
func TestTaskFromBeforeTypes(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	dir := filepath.Join(tasks, "old")
	file := filepath.Join(dir, ".mh", "task.toml")
	const old = "schema = 4\nname = \"old\"\nplaybook = \"coordinated\"\n[roles.coordinator]\nharness = \"claude-code\"\n"
	writeFile(t, file, old)
	writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: implementing\napproved: 2026-12-18\nsteps: [{id: 1, status: done}, {id: 2, status: todo}]\n---\n")

	check := func(when string) {
		t.Helper()
		if out := mustMH(t, e.Root, "task", "status", "old").stdout; !strings.Contains(out, "\ntype:         development\nplaybook:     coordinated\n") ||
			!strings.Contains(out, "\nphase:        implementing (approved 2026-12-18)\n") {
			t.Errorf("%s:\n%s", when, out)
		}
		if out := mustMH(t, e.Root, "task", "list", "--type", "development").stdout; !strings.HasPrefix(out, "TASK  PHASE         STEPS  LAST  ATTENTION\nold   implementing  1/2 ") {
			t.Errorf("%s, listed:\n%s", when, out)
		}
	}
	check("schema 4")
	if b, err := os.ReadFile(file); err != nil || string(b) != old {
		t.Errorf("reading the task changed its file: %v\n%s", err, b)
	}
	mustMH(t, e.Root, "task", "add-issue", "old", "ABC-12")
	if b, err := os.ReadFile(file); err != nil || !strings.HasPrefix(string(b), "schema = 5\n") || !strings.Contains(string(b), "\ntype = \"development\"\n") {
		t.Errorf("after a change: %v\n%s", err, b)
	}
	check("schema 5")
}

// TestUnknownType has audit, which this mh doesn't know, in each place that can name a type.
func TestUnknownType(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	config := "[paths]\ntasks_dir = \"" + tasks + "\"\n"
	writeFile(t, e.ConfigFile, config)
	fails := func(code int, want string, args ...string) {
		t.Helper()
		if r := mh(t, e.Root, nil, args...); r.code != code || r.stdout != "" || !strings.Contains(r.stderr, want) {
			t.Errorf("mh %q: %+v, want exit %d and %q", args, r, code, want)
		}
	}

	writeFile(t, e.ConfigFile, config+"[types.audit]\nprofile = \"test\"\n")
	fails(1, `unknown type of task "audit"; the types are: development, review`, "task", "list")
	writeFile(t, e.ConfigFile, config)

	fails(2, `mh: --type: unknown type "audit"; the types are: development, review`, "task", "list", "--type", "audit")

	folder := filepath.Join(filepath.Dir(e.ConfigFile), "roles", "audit")
	writeFile(t, filepath.Join(folder, "coordinator.d", "x.md"), "Mine.\n")
	r := mustMH(t, e.Root, "role", "coordinator")
	if !strings.HasPrefix(r.stderr, "mh: warning: "+folder+` is ignored: there's no role or type of task "audit"; `) || strings.Contains(r.stdout, "Mine.") {
		t.Errorf("a folder in roles_dir: stderr %q\n%s", r.stderr, r.stdout)
	}
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(tasks, "next", ".mh", "task.toml")
	writeFile(t, file, "schema = 5\ntype = \"audit\"\nname = \"next\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	unknown := file + ` has the unknown type "audit"; this mh knows: development, review`
	fails(1, unknown, "role", "coordinator", "--task", "next")
	fails(1, unknown, "task", "add-issue", "next", "ABC-12")
	r = mh(t, e.Root, nil, "task", "status", "next", "--json")
	var status map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &status); r.code != 1 || err != nil || status["type"] != nil || status["error"] != unknown {
		t.Errorf("status: %v, %+v", err, r)
	}
}
