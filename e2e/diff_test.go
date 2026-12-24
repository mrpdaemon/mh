package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

type hookContextOutput struct {
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

func TestDiffAndHistoryHooks(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+runnerConfig(t))

	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	dir := filepath.Join(tasks, "t1")

	// Before any snapshot: .mh/history doesn't exist, default diff is quiet exit 0,
	// and --since approval exits 1.
	if exists(filepath.Join(dir, ".mh", "history")) {
		t.Fatal(".mh/history created before first snapshot")
	}
	if r := mustMH(t, dir, "task", "diff"); r.stdout != "" || r.stderr != "" {
		t.Errorf("diff before history: %+v", r)
	}
	if r := mh(t, dir, nil, "task", "diff", "--since", "approval"); r.code != 1 || !strings.Contains(r.stderr, "no approval snapshot recorded yet") {
		t.Errorf("--since approval before history: %+v", r)
	}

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

	// Start session and first turn; write task docs with approval recorded plus a
	// file in the worktree and an unrelated file in the task root.
	quiet(payload(`"hook_event_name":"SessionStart","source":"startup"`), "hook", "session-start")
	quiet(payload(`"hook_event_name":"UserPromptSubmit","prompt":"design this"`), "hook", "prompt-submit")
	writeFile(t, filepath.Join(dir, "task.md"), "# Task\ninitial\n")
	writeFile(t, filepath.Join(dir, "design.md"), "# Design\napproved version\n")
	writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: implementing\napproved: 2026-12-22\n---\n")
	writeFile(t, filepath.Join(dir, "notes", "plan.md"), "step 1\n")
	writeFile(t, filepath.Join(dir, "app", "worktree-only.txt"), "not tracked\n")
	writeFile(t, filepath.Join(dir, "scratch.txt"), "also not tracked\n")
	quiet(payload(`"hook_event_name":"Stop","stop_hook_active":false`), "hook", "stop")

	// History repo initialized lazily, no .git in task folder, only tracked docs committed.
	if !exists(filepath.Join(dir, ".mh", "history", "HEAD")) {
		t.Fatal(".mh/history not initialized on stop")
	}
	if exists(filepath.Join(dir, ".git")) {
		t.Fatal(".git created in task folder")
	}
	lsCmd := exec.Command("git", "--git-dir="+filepath.Join(dir, ".mh", "history"), "ls-tree", "-r", "--name-only", "HEAD")
	lsCmd.Dir = dir
	lsOut, err := lsCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git ls-tree: %v: %s", err, lsOut)
	}
	gotTree := strings.Split(strings.TrimSuffix(string(lsOut), "\n"), "\n")
	wantTree := []string{"design.md", "notes/plan.md", "progress.md", "task.md"}
	if !slices.Equal(gotTree, wantTree) {
		t.Errorf("committed tree = %q, want %q", gotTree, wantTree)
	}
	if r := mustMH(t, dir, "task", "diff"); r.stdout != "" {
		t.Errorf("diff right after stop: %q", r.stdout)
	}
	if r := mustMH(t, dir, "task", "diff", "--since", "approval"); r.stdout != "" {
		t.Errorf("diff --since approval right after approval: %q", r.stdout)
	}

	// User edits design.md between turns; prompt-submit surfaces the diff and logs docs.edited.
	writeFile(t, filepath.Join(dir, "design.md"), "# Design\napproved version\nuser addition\n")
	out := hook(t, dir, env, payload(`"hook_event_name":"UserPromptSubmit","prompt":"continue"`), "hook", "prompt-submit")
	var ctxOut hookContextOutput
	if err := json.Unmarshal([]byte(out), &ctxOut); err != nil {
		t.Fatalf("prompt-submit JSON: %v\n%s", err, out)
	}
	if ctxOut.HookSpecificOutput.HookEventName != "UserPromptSubmit" ||
		!strings.Contains(ctxOut.HookSpecificOutput.AdditionalContext, "The user changed design.md since your last completed turn:") ||
		!strings.Contains(ctxOut.HookSpecificOutput.AdditionalContext, "+user addition") {
		t.Errorf("prompt-submit context: %+v", ctxOut)
	}

	// Default diff (--since turn -> HEAD) is now empty because prompt-submit snapshotted user-edit,
	// while --since approval shows the change since approval.
	if r := mustMH(t, dir, "task", "diff"); r.stdout != "" {
		t.Errorf("diff after user-edit snapshot: %q", r.stdout)
	}
	r := mustMH(t, dir, "task", "diff", "design", "--since", "approval")
	if !strings.Contains(r.stdout, "+user addition") {
		t.Errorf("diff design --since approval: %q", r.stdout)
	}
	r = mustMH(t, dir, "task", "diff", "--since", "approval", "--stat")
	if !strings.Contains(r.stdout, "design.md") || strings.Contains(r.stdout, "@@") {
		t.Errorf("diff --since approval --stat: %q", r.stdout)
	}

	// Mid-turn <task-notification> does not consume coordinator edits.
	writeFile(t, filepath.Join(dir, "task.md"), "# Task\nmid-turn edit\n")
	quiet(payload(`"hook_event_name":"UserPromptSubmit","prompt":"<task-notification>done</task-notification>"`), "hook", "prompt-submit")
	quiet(payload(`"hook_event_name":"Stop","stop_hook_active":false`), "hook", "stop")

	// Large user edit (>150 lines) while idle triggers truncation pointer; running the exact
	// command from the pointer shows the full diff.
	var big strings.Builder
	big.WriteString("# Design\napproved version\nuser addition\n")
	for i := 1; i <= 170; i++ {
		fmt.Fprintf(&big, "line %03d\n", i)
	}
	writeFile(t, filepath.Join(dir, "design.md"), big.String())
	out = hook(t, dir, env, payload(`"hook_event_name":"UserPromptSubmit","prompt":"<task-notification>bg finished</task-notification>"`), "hook", "prompt-submit")
	ctxOut = hookContextOutput{}
	if err := json.Unmarshal([]byte(out), &ctxOut); err != nil {
		t.Fatalf("large edit prompt-submit JSON: %v\n%s", err, out)
	}
	re := regexp.MustCompile("run `mh task diff design --since ([0-9a-f]+)` for the rest")
	m := re.FindStringSubmatch(ctxOut.HookSpecificOutput.AdditionalContext)
	if len(m) != 2 {
		t.Fatalf("missing truncation pointer in context:\n%s", ctxOut.HookSpecificOutput.AdditionalContext)
	}
	r = mustMH(t, dir, "task", "diff", "design", "--since", m[1])
	if !strings.Contains(r.stdout, "+line 170") {
		t.Errorf("diff from pointer sha %s missing line 170:\n%s", m[1], r.stdout)
	}

	quiet(payload(`"hook_event_name":"Stop","stop_hook_active":false`), "hook", "stop")
	quiet(payload(`"hook_event_name":"SessionEnd","reason":"other"`), "hook", "session-end")

	evs := readEvents(t, dir)
	types := eventTypes(evs)
	if !slices.Contains(types, "approval.recorded") {
		t.Errorf("missing approval.recorded in %v", types)
	}
	var editedCount int
	for _, ev := range evs {
		if ev.Type != "docs.edited" {
			continue
		}
		editedCount++
		var data struct {
			Files []string `json:"files"`
		}
		if err := json.Unmarshal(ev.Data, &data); err != nil || !slices.Equal(data.Files, []string{"design.md"}) {
			t.Errorf("docs.edited data: %v, %s", err, ev.Data)
		}
	}
	if editedCount != 2 {
		t.Errorf("docs.edited count = %d, want 2 (types: %v)", editedCount, types)
	}
	if exists(filepath.Join(dir, ".mh", "hooks.log")) {
		b, _ := os.ReadFile(filepath.Join(dir, ".mh", "hooks.log"))
		t.Errorf("unexpected hooks.log:\n%s", b)
	}
}

func TestDiffHostileGitConfig(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "t1")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n")

	// Set up hostile global git config: signing, failing hooks, ignores for *.md and notes/,
	// failing template hook, broken external diff, noprefix, and forced color.
	hooksDir := filepath.Join(e.Root, "bad-hooks")
	for _, name := range []string{"pre-commit", "commit-msg"} {
		p := filepath.Join(hooksDir, name)
		writeFile(t, p, "#!/bin/sh\nexit 1\n")
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tmplDir := filepath.Join(e.Root, "bad-template")
	tmplHook := filepath.Join(tmplDir, "hooks", "pre-commit")
	writeFile(t, tmplHook, "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(tmplHook, 0o755); err != nil {
		t.Fatal(err)
	}
	excludes := filepath.Join(e.Root, "bad-excludes")
	writeFile(t, excludes, "*.md\nnotes/\n")
	hostileCfg := filepath.Join(e.Root, "hostile.gitconfig")
	writeFile(t, hostileCfg, fmt.Sprintf(`[commit]
	gpgsign = true
[tag]
	gpgsign = true
[gpg]
	program = /nonexistent/gpg
[core]
	hooksPath = %s
	excludesFile = %s
[init]
	templateDir = %s
[diff]
	external = /bin/false
	noprefix = true
[color]
	ui = always
`, hooksDir, excludes, tmplDir))

	hostileEnv := []string{
		"MH_ROLE=coordinator",
		"MH_TASK_DIR=" + dir,
		"GIT_CONFIG_GLOBAL=" + hostileCfg,
		"GIT_AUTHOR_NAME=hostile",
		"GIT_AUTHOR_EMAIL=hostile@example.com",
		"GIT_COMMITTER_NAME=hostile",
		"GIT_COMMITTER_EMAIL=hostile@example.com",
	}
	payload := func(fields string) string {
		return `{"session_id":"s-1","transcript_path":"/t/s-1.jsonl","cwd":"` + dir + `",` + fields + "}\n"
	}

	writeFile(t, filepath.Join(dir, "design.md"), "# Approved\n")
	writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: implementing\napproved: 2026-12-22\n---\n")
	writeFile(t, filepath.Join(dir, "notes", "n.md"), "note\n")
	if out := hook(t, dir, hostileEnv, payload(`"hook_event_name":"Stop","stop_hook_active":false`), "hook", "stop"); out != "" {
		t.Fatalf("stop printed %s", out)
	}

	writeFile(t, filepath.Join(dir, "design.md"), "# Approved\nedited\n")
	out := hook(t, dir, hostileEnv, payload(`"hook_event_name":"UserPromptSubmit","prompt":"go"`), "hook", "prompt-submit")
	var ctxOut hookContextOutput
	if err := json.Unmarshal([]byte(out), &ctxOut); err != nil {
		t.Fatalf("prompt-submit JSON: %v\n%s", err, out)
	}
	ac := ctxOut.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ac, "a/design.md") || !strings.Contains(ac, "+edited") || strings.Contains(ac, "\x1b[") {
		t.Errorf("hostile prompt-submit context: %q", ac)
	}

	r := mh(t, dir, hostileEnv, "task", "diff", "design", "--since", "approval")
	if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, "a/design.md") || !strings.Contains(r.stdout, "+edited") || strings.Contains(r.stdout, "\x1b[") {
		t.Errorf("hostile task diff: %+v", r)
	}
	writeFile(t, filepath.Join(dir, "notes", "n.md"), "note\nupdated\n")
	r = mh(t, dir, hostileEnv, "task", "diff", "notes")
	if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, "a/notes/n.md") || !strings.Contains(r.stdout, "+updated") {
		t.Errorf("hostile task diff notes: %+v", r)
	}

	// Verify commit author is mh <mh@localhost>, ignoring inherited GIT_AUTHOR_*.
	cmd := exec.Command("git", "--git-dir="+filepath.Join(dir, ".mh", "history"), "log", "-1", "--format=%an <%ae>")
	cmd.Dir = dir
	authorOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git log: %v: %s", err, authorOut)
	}
	if got := strings.TrimSpace(string(authorOut)); got != "mh <mh@localhost>" {
		t.Errorf("commit author = %q, want %q", got, "mh <mh@localhost>")
	}
	if exists(filepath.Join(dir, ".mh", "hooks.log")) {
		b, _ := os.ReadFile(filepath.Join(dir, ".mh", "hooks.log"))
		t.Errorf("unexpected hooks.log:\n%s", b)
	}
}
