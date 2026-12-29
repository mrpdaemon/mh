package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// hook runs `mh <args>` with a payload on stdin. A hook must always exit 0 and
// leave stderr empty.
func hook(t *testing.T, dir string, env []string, stdin string, args ...string) (stdout string) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := exec.Command(mhBin, args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errb
	if err := cmd.Run(); err != nil {
		t.Errorf("mh %q: %v", args, err)
	}
	if errb.Len() > 0 {
		t.Errorf("mh %q: stderr %s", args, &errb)
	}
	return out.String()
}

func TestHookRemindsOfPhase(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "t1")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	env := []string{"MH_ROLE=coordinator", "MH_TASK_DIR=" + dir}
	call := func(event, fields string) string {
		t.Helper()
		return hook(t, dir, env, `{"session_id":"s-1","cwd":"`+dir+`",`+fields+"}\n", "hook", event)
	}
	stop := func(active string) string {
		t.Helper()
		return call("stop", `"hook_event_name":"Stop","stop_hook_active":`+active)
	}
	phase := func(phase string) { writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: "+phase+"\n---\n") }

	call("session-start", `"hook_event_name":"SessionStart","source":"startup"`)
	phase("outline")
	mustMH(t, dir, "role", "coordinator")
	if out := stop("false"); out != "" {
		t.Errorf("reminded of the loaded phase: %s", out)
	}
	phase("design")
	want := `{"decision":"block","reason":"The phase in progress.md is now ` + "`design`, but you haven't loaded its instructions. Here they are:" +
		`\n\n<!-- mh role coordinator, mh ` + testVersion + ` -->`
	if out := stop("false"); !strings.HasPrefix(out, want) || !strings.Contains(out, "## Write `design.md`") {
		t.Errorf("printed %s\nwant %s…", out, want)
	}
	for _, active := range []string{"true", "false"} {
		if out := stop(active); out != "" {
			t.Errorf("reminded again: %s", out)
		}
	}
	if out := call("session-start", `"hook_event_name":"SessionStart","source":"compact"`); !strings.Contains(out, "Run `mh role coordinator` to load") {
		t.Errorf("after compact: %s", out)
	}
	if exists(filepath.Join(dir, ".mh", "hooks.log")) {
		t.Error("hooks.log was written")
	}
}

// A coordinator that's told of a wind-down once, and then that it was called off.
func TestHookWindDown(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "t1")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	env := []string{"MH_ROLE=coordinator", "MH_TASK_DIR=" + dir}
	call := func(event, fields, want string) {
		t.Helper()
		out := hook(t, dir, env, `{"session_id":"s-1","cwd":"`+dir+`",`+fields+"}\n", "hook", event)
		if want == "" && out != "" || !strings.HasPrefix(out, want) {
			t.Errorf("%s printed %s\nwant %s", event, out, want)
		}
	}
	const (
		prompt    = `"hook_event_name":"UserPromptSubmit","prompt":"hi"`
		stop      = `"hook_event_name":"Stop","stop_hook_active":false`
		continued = `"hook_event_name":"Stop","stop_hook_active":true`
	)

	call("session-start", `"hook_event_name":"SessionStart","source":"startup"`, "")
	call("prompt-submit", prompt, "")
	if _, err := task.SetWindDown(dir, "t1", time.Now()); err != nil {
		t.Fatal(err)
	}
	call("stop", stop, `{"decision":"block","reason":"mh is winding this task down (`+"`mh down`"+`): `)
	call("stop", continued, "")
	call("prompt-submit", prompt, "")
	call("stop", stop, "")
	if _, err := task.LiftWindDown(dir, "t1", events.LiftedByUp); err != nil {
		t.Fatal(err)
	}
	call("prompt-submit", prompt, `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":`+
		`"The wind-down was called off. Carry on from `+"`progress.md`"+`."}}`+"\n")
	call("stop", stop, "")
	if exists(filepath.Join(dir, ".mh", "hooks.log")) {
		t.Error("hooks.log was written")
	}
}

func TestHook(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "t1")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	payload := func(fields string) string {
		return `{"session_id":"s-1","transcript_path":"/t/s-1.jsonl","cwd":"` + dir + `",` + fields + "}\n"
	}
	env := []string{"MH_ROLE=coordinator", "MH_TASK_DIR=" + dir}
	quiet := func(stdin string, args ...string) {
		t.Helper()
		if out := hook(t, dir, env, stdin, args...); out != "" {
			t.Errorf("mh %q printed %s", args, out)
		}
	}

	quiet(payload(`"hook_event_name":"SessionStart","source":"startup"`), "hook", "session-start")
	quiet(payload(`"hook_event_name":"UserPromptSubmit","prompt":"hi"`), "hook", "prompt-submit")
	request := payload(`"agent_id":"a1","agent_type":"builder","hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"rm x"}`)
	quiet(request, "hook", "permission-request")
	quiet(payload(`"hook_event_name":"Notification","notification_type":"permission_prompt","message":"May I?"`), "hook", "notification")
	quiet(payload(`"agent_id":"a1","agent_type":"builder","hook_event_name":"PostToolUse","tool_name":"Bash"`), "hook", "post-tool")
	writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: building\n---\n")
	stop := payload(`"hook_event_name":"Stop","stop_hook_active":false`)
	want := `{"decision":"block","reason":"progress.md front matter, line 2: unknown phase \"building\"; use one of outline, design, ` +
		`awaiting-approval, implementing, delivering, rollout, done\nFix the front matter in progress.md, then end your turn."}` + "\n"
	if got := hook(t, dir, env, stop, "hook", "stop"); got != want {
		t.Errorf("printed %s\nwant %s", got, want)
	}
	writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\n---\n")
	quiet(payload(`"hook_event_name":"Stop","stop_hook_active":true`), "hook", "stop")
	quiet(payload(`"hook_event_name":"SessionEnd","reason":"other"`), "hook", "session-end")
	wantTypes := []string{"session.started", "session.claimed", "permission.requested", "frontmatter.invalid", "phase.changed", "turn.ended", "session.ended"}
	if got := eventTypes(readEvents(t, dir)); !slices.Equal(got, wantTypes) {
		t.Errorf("events %q, want %q", got, wantTypes)
	}
	if exists(filepath.Join(dir, ".mh", "hooks.log")) {
		t.Error("hooks.log was written")
	}

	// Mistakes, none of which may reach the harness.
	for _, args := range [][]string{
		{"hook"}, {"hook", "future"}, {"hook", ""}, {"hook", "future", "extra"}, {"hook", "--bogus"}, {"hook", "future", "--help"},
		{"hook", "-h"}, {"hook", "future", "--set"}, {"--set", "x", "hook", "future"},
	} {
		quiet(stop, args...)
	}
	quiet("garbage", "hook", "stop")
	quiet("", "hook", "stop")
	quiet("garbage", "hook", "permission-request")
	quiet(request, "hook", "permission-request", "--bogus")
	env = []string{"MH_TASK_DIR=/nonexistent", "MH_CONFIG=/nonexistent"}
	quiet(stop, "hook", "stop")
	quiet(strings.ReplaceAll(stop, dir, e.Root), "hook", "stop")
	quiet(request, "hook", "permission-request")
}
