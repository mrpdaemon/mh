package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

func histGit(t testing.TB, f *fixture, args ...string) string {
	t.Helper()
	full := append([]string{"--git-dir=" + f.meta(history.RepoDir)}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = f.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func histTagExists(f *fixture, tag string) bool {
	cmd := exec.Command("git", "--git-dir="+f.meta(history.RepoDir), "rev-parse", "--verify", "--quiet", "refs/tags/"+tag)
	cmd.Dir = f.dir
	return cmd.Run() == nil
}

func histCommitCount(t testing.TB, f *fixture) int {
	t.Helper()
	n, err := strconv.Atoi(histGit(t, f, "rev-list", "--count", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func parseContext(t *testing.T, raw string) string {
	t.Helper()
	if raw == "" {
		t.Fatal("expected JSON output, got empty string")
	}
	var out output
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("unmarshal %q: %v", raw, err)
	}
	if out.Specific == nil {
		t.Fatalf("expected hookSpecificOutput, got %q", raw)
	}
	if out.Specific.HookEventName != "UserPromptSubmit" {
		t.Errorf("hookEventName = %q, want UserPromptSubmit", out.Specific.HookEventName)
	}
	return out.Specific.AdditionalContext
}

func TestStopSnapshotAndSkipEmpty(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")

	// No tracked documents yet: .mh/history must not be created.
	f.quiet("stop", stop)
	if _, err := os.Stat(f.meta(history.RepoDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected no .mh/history yet, got err=%v", err)
	}
	f.wantEvents(f.started("coordinator", ""), claimed, turnEnded)

	// Add tracked docs plus untracked sibling files and a worktree.
	write(t, filepath.Join(f.dir, "task.md"), "# Task\n")
	write(t, filepath.Join(f.dir, "design.md"), "# Design\n")
	f.progress("# Progress\n")
	if err := os.MkdirAll(filepath.Join(f.dir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.dir, "notes", "plan.md"), "plan\n")
	write(t, filepath.Join(f.dir, "scratch.txt"), "ignore me\n")
	if err := os.MkdirAll(filepath.Join(f.dir, "mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.dir, "mh", "code.go"), "package main\n")

	f.quiet("stop", stop)
	f.wantEvents(turnEnded)

	if _, err := os.Stat(filepath.Join(f.dir, ".git")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("unexpected .git in task dir: %v", err)
	}
	if n := histCommitCount(t, f); n != 1 {
		t.Fatalf("commit count = %d, want 1", n)
	}
	wantMsg := "turn " + recordedID + " " + t0.UTC().Format(time.RFC3339)
	if got := histGit(t, f, "log", "-1", "--format=%s"); got != wantMsg {
		t.Errorf("commit message = %q, want %q", got, wantMsg)
	}
	files := strings.Split(histGit(t, f, "ls-tree", "-r", "--name-only", "HEAD"), "\n")
	wantFiles := []string{"design.md", "notes/plan.md", "progress.md", "task.md"}
	if !slices.Equal(files, wantFiles) {
		t.Errorf("tracked files = %v, want %v", files, wantFiles)
	}

	// Unchanged documents produce no new commit.
	f.now = t0.Add(time.Minute)
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)
	if n := histCommitCount(t, f); n != 1 {
		t.Errorf("empty stop created a commit: count = %d", n)
	}

	// Modifying a tracked doc creates commit #2 with the new timestamp.
	f.now = t0.Add(2 * time.Minute)
	write(t, filepath.Join(f.dir, "design.md"), "# Design\nUpdated.\n")
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)
	if n := histCommitCount(t, f); n != 2 {
		t.Fatalf("commit count = %d, want 2", n)
	}
	wantMsg2 := "turn " + recordedID + " " + f.now.UTC().Format(time.RFC3339)
	if got := histGit(t, f, "log", "-1", "--format=%s"); got != wantMsg2 {
		t.Errorf("commit message = %q, want %q", got, wantMsg2)
	}
}

func TestStopApprovalTagging(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")
	f.set(func(*session.Record) {})

	// Turn 1: design phase, no approval yet.
	write(t, filepath.Join(f.dir, "design.md"), "# Design v1\n")
	f.progress("---\nphase: design\n---\n")
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"","to":"design"}`, turnEnded)
	if histTagExists(f, "approval") || histTagExists(f, "approval-1") {
		t.Fatal("unexpected approval tag before approval.recorded")
	}

	// Turn 2: approval recorded -> approval-1 and approval point to HEAD.
	f.now = t0.Add(time.Minute)
	f.progress(validFM)
	f.quiet("stop", stop)
	f.wantEvents(
		`phase.changed {"from":"design","to":"implementing"}`,
		`approval.recorded {"date":"2026-12-18"}`,
		`step.changed {"id":1,"worktree":"mh","from":"","to":"done"}`,
		turnEnded,
	)
	sha1 := histGit(t, f, "rev-parse", "HEAD")
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-1"); got != sha1 {
		t.Errorf("approval-1 = %s, want %s", got, sha1)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != sha1 {
		t.Errorf("approval = %s, want %s", got, sha1)
	}

	// Turn 3: edit design.md without changing approved date -> no new approval tag.
	f.now = t0.Add(2 * time.Minute)
	write(t, filepath.Join(f.dir, "design.md"), "# Design v2\n")
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)
	if histTagExists(f, "approval-2") {
		t.Error("unexpected approval-2 without a new approval.recorded")
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != sha1 {
		t.Errorf("approval moved to %s, want %s", got, sha1)
	}

	// Turn 4: re-approval with a new date -> approval-2 created, approval moves, approval-1 stays.
	f.now = t0.Add(3 * time.Minute)
	f.progress(strings.Replace(validFM, "approved: 2026-12-18", "approved: 2026-12-22", 1))
	f.quiet("stop", stop)
	f.wantEvents(`approval.recorded {"date":"2026-12-22"}`, turnEnded)
	sha2 := histGit(t, f, "rev-parse", "HEAD")
	if sha2 == sha1 {
		t.Fatal("expected a new commit for re-approval")
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-1"); got != sha1 {
		t.Errorf("approval-1 moved to %s, want %s", got, sha1)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-2"); got != sha2 {
		t.Errorf("approval-2 = %s, want %s", got, sha2)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != sha2 {
		t.Errorf("approval = %s, want %s", got, sha2)
	}

	// Turn 5: removing approved logs nothing and creates no tag.
	f.now = t0.Add(4 * time.Minute)
	f.progress("---\nphase: design\nsteps:\n  - {id: 1, worktree: mh, status: done}\n---\n")
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"implementing","to":"design"}`, turnEnded)
	if histTagExists(f, "approval-3") {
		t.Error("unexpected approval-3 after removing approved")
	}

	// Turn 6: if HEAD already matches worktree when approval.recorded fires
	// (e.g. frontmatter snapshot missing), HEAD is still tagged approval-3.
	f.now = t0.Add(5 * time.Minute)
	f.progress(strings.Replace(validFM, "approved: 2026-12-18", "approved: 2026-12-23", 1))
	if _, err := history.Snapshot(t.Context(), f.dir, tasktype.Development, "pre-snapshot", history.SnapshotOptions{Now: f.now}); err != nil {
		t.Fatal(err)
	}
	preSHA := histGit(t, f, "rev-parse", "HEAD")
	f.quiet("stop", stop)
	f.wantEvents(
		`phase.changed {"from":"design","to":"implementing"}`,
		`approval.recorded {"date":"2026-12-23"}`,
		turnEnded,
	)
	if got := histGit(t, f, "rev-parse", "HEAD"); got != preSHA {
		t.Errorf("HEAD changed unexpectedly: %s != %s", got, preSHA)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-3"); got != preSHA {
		t.Errorf("approval-3 = %s, want %s", got, preSHA)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != preSHA {
		t.Errorf("approval = %s, want %s", got, preSHA)
	}
}

func TestStopApprovalWhenLaterStepBlocks(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	blocks := func(r *run) error { r.block("Reload instructions for implementing."); return nil }
	withPipeline(t, "stop", checkFrontmatter, snapshotHistory, blocks, endTurn)

	write(t, filepath.Join(f.dir, "design.md"), "# Approved design\n")
	f.progress(validFM)

	want := `{"decision":"block","reason":"Reload instructions for implementing."}` + "\n"
	if got := f.run("stop", f.payload("Stop")); got != want {
		t.Fatalf("printed %q, want %q", got, want)
	}
	f.wantEvents(validEvents...)
	if got := f.record().Activity; got != session.Working {
		t.Errorf("activity = %s, want working", got)
	}
	sha := histGit(t, f, "rev-parse", "HEAD")
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-1"); got != sha {
		t.Errorf("approval-1 = %s, want %s", got, sha)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != sha {
		t.Errorf("approval = %s, want %s", got, sha)
	}
}

func TestStopNonCoordinatorDoesNotSnapshot(t *testing.T) {
	f := setup(t)
	f.env["MH_ROLE"] = ""
	write(t, filepath.Join(f.dir, "task.md"), "# Task\n")
	f.progress(validFM)
	f.quiet("stop", f.payload("Stop"))
	if _, err := os.Stat(f.meta(history.RepoDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("non-coordinator created .mh/history: %v", err)
	}
}

func TestStopSnapshotWarningLogged(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	// An empty nested git repo under notes/ triggers git add --ignore-errors warning
	// while still committing top-level docs and tagging approval.
	nested := filepath.Join(f.dir, "notes", "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init", "--quiet", nested)
	cmd.Dir = f.dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init nested: %v\n%s", err, out)
	}
	write(t, filepath.Join(f.dir, "design.md"), "# Design\n")
	f.progress(validFM)
	f.log = "stop " + recordedID + ":"

	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(append(slices.Clone(validEvents), turnEnded)...)
	sha := histGit(t, f, "rev-parse", "HEAD")
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-1"); got != sha {
		t.Errorf("approval-1 = %s, want %s", got, sha)
	}
	if hasPendingApproval(f.dir) {
		t.Error("pending-approval marker was not cleared after warning-only snapshot tagged approval-1")
	}
	// A subsequent stop must not create approval-2.
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(turnEnded)
	if histTagExists(f, "approval-2") {
		t.Error("unexpected approval-2 on follow-up stop after warning-only snapshot")
	}
}

func TestStopApprovalRetryAfterTransientFailure(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")
	f.set(func(*session.Record) {})

	write(t, filepath.Join(f.dir, "design.md"), "# Design v1\n")
	f.progress("---\nphase: design\n---\n")
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"","to":"design"}`, turnEnded)

	// Plant a fresh ref lock so the approval stop's history snapshot fails.
	lockFile := filepath.Join(f.meta(history.RepoDir), "refs", "heads", "main.lock")
	if err := os.MkdirAll(filepath.Dir(lockFile), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, lockFile, "")
	t.Cleanup(func() { _ = os.Remove(lockFile) })
	f.log = "stop " + recordedID + ":"

	f.now = t0.Add(time.Minute)
	f.progress(validFM)
	f.quiet("stop", stop)
	f.wantEvents(
		`phase.changed {"from":"design","to":"implementing"}`,
		`approval.recorded {"date":"2026-12-18"}`,
		`step.changed {"id":1,"worktree":"mh","from":"","to":"done"}`,
		turnEnded,
	)
	if histTagExists(f, "approval") || histTagExists(f, "approval-1") {
		t.Fatal("unexpected approval tag while main.lock blocked snapshot")
	}
	if !hasPendingApproval(f.dir) {
		t.Fatal("expected pending-approval marker to remain after failed snapshot")
	}

	// Remove the lock; the next stop retries and creates approval-1/approval even
	// though progress.md front matter didn't change again.
	if err := os.Remove(lockFile); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(2 * time.Minute)
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)
	sha := histGit(t, f, "rev-parse", "HEAD")
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-1"); got != sha {
		t.Errorf("approval-1 = %s, want %s", got, sha)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != sha {
		t.Errorf("approval = %s, want %s", got, sha)
	}
	if hasPendingApproval(f.dir) {
		t.Error("pending-approval marker was not cleared after retry succeeded")
	}

	// Subsequent stop does not tag approval-2.
	f.now = t0.Add(3 * time.Minute)
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)
	if histTagExists(f, "approval-2") {
		t.Error("unexpected approval-2 after pending marker was cleared")
	}
}

func TestStopApprovalNotTaggedOnEventsAppendFailure(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")
	f.set(func(*session.Record) {})

	write(t, filepath.Join(f.dir, "design.md"), "# Design v1\n")
	f.progress("---\nphase: design\n---\n")
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"","to":"design"}`, turnEnded)

	// Make events.jsonl a directory so events.Append fails during the approval stop.
	evPath := f.meta(events.FileName)
	if err := os.Mkdir(evPath, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(evPath) })
	f.log = "stop " + recordedID + ":"

	f.now = t0.Add(time.Minute)
	f.progress(validFM)
	f.quiet("stop", stop)
	if histTagExists(f, "approval") || histTagExists(f, "approval-1") {
		t.Fatal("tagged approval despite events.Append failure")
	}
	if hasPendingApproval(f.dir) {
		t.Fatal("wrote pending-approval marker despite events.Append failure")
	}

	// Restore events.jsonl; the next stop logs approval.recorded and tags once as approval-1.
	if err := os.Remove(evPath); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(2 * time.Minute)
	f.quiet("stop", stop)
	f.wantEvents(
		`phase.changed {"from":"design","to":"implementing"}`,
		`approval.recorded {"date":"2026-12-18"}`,
		`step.changed {"id":1,"worktree":"mh","from":"","to":"done"}`,
		turnEnded,
	)
	sha := histGit(t, f, "rev-parse", "HEAD")
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-1"); got != sha {
		t.Errorf("approval-1 = %s, want %s", got, sha)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != sha {
		t.Errorf("approval = %s, want %s", got, sha)
	}
	if histTagExists(f, "approval-2") {
		t.Error("unexpected approval-2")
	}
}

func TestStopApprovalNotTaggedOnSaveSnapshotFailure(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")
	f.set(func(*session.Record) {})

	write(t, filepath.Join(f.dir, "design.md"), "# Design v1\n")
	f.progress("---\nphase: design\n---\n")
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"","to":"design"}`, turnEnded)

	// Replace frontmatter.json with a directory so SaveSnapshot fails.
	fmPath := f.meta("cache", "frontmatter.json")
	if err := os.Remove(fmPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(fmPath, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(fmPath) })
	f.log = "stop " + recordedID + ":"

	f.now = t0.Add(time.Minute)
	f.progress(validFM)
	f.quiet("stop", stop)
	if histTagExists(f, "approval") || histTagExists(f, "approval-1") {
		t.Fatal("tagged approval despite SaveSnapshot failure")
	}
	if hasPendingApproval(f.dir) {
		t.Fatal("wrote pending-approval marker despite SaveSnapshot failure")
	}

	// Restore frontmatter.json; the next stop saves snapshot and tags once as approval-1.
	if err := os.Remove(fmPath); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(2 * time.Minute)
	f.quiet("stop", stop)
	sha := histGit(t, f, "rev-parse", "HEAD")
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-1"); got != sha {
		t.Errorf("approval-1 = %s, want %s", got, sha)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != sha {
		t.Errorf("approval = %s, want %s", got, sha)
	}
	if histTagExists(f, "approval-2") {
		t.Error("unexpected approval-2")
	}
}

func TestStopApprovalConcurrentSingleTag(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")
	f.progress(validFM)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { f.quiet("stop", stop) })
	}
	wg.Wait()
	if !histTagExists(f, "approval-1") || !histTagExists(f, "approval") {
		t.Fatal("expected approval-1 and approval tags")
	}
	if histTagExists(f, "approval-2") {
		t.Error("concurrent stops duplicated approval tag as approval-2")
	}
	if hasPendingApproval(f.dir) {
		t.Error("pending-approval marker remained after concurrent stops")
	}
}

func TestStopApprovalRetryAtomicOnApprovalLock(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")
	f.set(func(*session.Record) {})

	write(t, filepath.Join(f.dir, "design.md"), "# Design v1\n")
	f.progress("---\nphase: design\n---\n")
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"","to":"design"}`, turnEnded)

	// Plant a fresh refs/tags/approval.lock across multiple stops.
	lockFile := filepath.Join(f.meta(history.RepoDir), "refs", "tags", "approval.lock")
	if err := os.MkdirAll(filepath.Dir(lockFile), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, lockFile, "")
	t.Cleanup(func() { _ = os.Remove(lockFile) })
	f.log = "stop " + recordedID + ":"

	f.now = t0.Add(time.Minute)
	f.progress(validFM)
	f.quiet("stop", stop)
	f.wantEvents(
		`phase.changed {"from":"design","to":"implementing"}`,
		`approval.recorded {"date":"2026-12-18"}`,
		`step.changed {"id":1,"worktree":"mh","from":"","to":"done"}`,
		turnEnded,
	)
	for i := range 2 {
		f.now = t0.Add(time.Duration(i+2) * time.Minute)
		f.quiet("stop", stop)
		f.wantEvents(turnEnded)
	}
	// Atomic update-ref transaction must not leave orphaned approval-<n> tags.
	for _, tag := range []string{"approval", "approval-1", "approval-2", "approval-3"} {
		if histTagExists(f, tag) {
			t.Errorf("unexpected tag %s while approval.lock blocked tagging", tag)
		}
	}
	if !hasPendingApproval(f.dir) {
		t.Fatal("expected pending-approval marker to remain while approval.lock blocked tagging")
	}

	// Remove the lock; the next stop creates only approval-1 and approval.
	if err := os.Remove(lockFile); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(4 * time.Minute)
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)
	sha := histGit(t, f, "rev-parse", "HEAD")
	if got := histGit(t, f, "rev-parse", "refs/tags/approval-1"); got != sha {
		t.Errorf("approval-1 = %s, want %s", got, sha)
	}
	if got := histGit(t, f, "rev-parse", "refs/tags/approval"); got != sha {
		t.Errorf("approval = %s, want %s", got, sha)
	}
	if histTagExists(f, "approval-2") || histTagExists(f, "approval-3") {
		t.Error("unexpected extra approval-2/approval-3 tags")
	}
	if hasPendingApproval(f.dir) {
		t.Error("pending-approval marker remained after retry succeeded")
	}
}

func TestStopApprovalWithdrawnClearsPendingMarker(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")
	f.set(func(*session.Record) {})

	write(t, filepath.Join(f.dir, "design.md"), "# Design v1\n")
	f.progress("---\nphase: design\n---\n")
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"","to":"design"}`, turnEnded)

	// Block the approval stop's snapshot so the pending marker remains.
	lockFile := filepath.Join(f.meta(history.RepoDir), "refs", "heads", "main.lock")
	if err := os.MkdirAll(filepath.Dir(lockFile), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, lockFile, "")
	t.Cleanup(func() { _ = os.Remove(lockFile) })
	f.log = "stop " + recordedID + ":"

	f.now = t0.Add(time.Minute)
	f.progress(validFM)
	f.quiet("stop", stop)
	f.wantEvents(
		`phase.changed {"from":"design","to":"implementing"}`,
		`approval.recorded {"date":"2026-12-18"}`,
		`step.changed {"id":1,"worktree":"mh","from":"","to":"done"}`,
		turnEnded,
	)
	if !hasPendingApproval(f.dir) {
		t.Fatal("expected pending-approval marker after failed snapshot")
	}

	// Remove the lock, withdraw approval, and return to design phase.
	if err := os.Remove(lockFile); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(2 * time.Minute)
	write(t, filepath.Join(f.dir, "design.md"), "# Design v2 (unapproved)\n")
	f.progress("---\nphase: design\nsteps:\n  - {id: 1, worktree: mh, status: done}\n---\n")
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"implementing","to":"design"}`, turnEnded)
	if hasPendingApproval(f.dir) {
		t.Error("pending-approval marker was not cleared when approval was withdrawn")
	}
	if histTagExists(f, "approval") || histTagExists(f, "approval-1") {
		t.Error("withdrawn approval was still tagged")
	}
}

func TestAfterPanicRecovered(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	f.log = "stop " + recordedID + ": panic: after boom"
	panickingAfter := func(r *run) error {
		r.after = append(r.after, func() error { panic("after boom") })
		return nil
	}
	withPipeline(t, "stop", checkFrontmatter, panickingAfter, endTurn)
	f.progress(badFM)
	if got := f.run("stop", f.payload("Stop")); !strings.Contains(got, `"decision":"block"`) {
		t.Errorf("expected block output despite panicking r.after, got %q", got)
	}
}

func TestPromptSubmitBeforeFirstSnapshot(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.dir, "task.md"), "# Task\n")
	write(t, filepath.Join(f.dir, "design.md"), "# Design\n")
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.wantEvents(f.started("coordinator", ""), claimed)
	if _, err := os.Stat(f.meta(history.RepoDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("prompt-submit created .mh/history before first snapshot: %v", err)
	}
}

func TestPromptSubmitSurfacesEdits(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	write(t, filepath.Join(f.dir, "task.md"), "# Task\nline 1\n")
	write(t, filepath.Join(f.dir, "design.md"), "# Design\nline 1\n")
	f.progress("# Progress\n")
	if err := os.MkdirAll(filepath.Join(f.dir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.dir, "notes", "a.md"), "note 1\n")
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(turnEnded)

	// Editing progress.md and notes/ does not trigger surfaceEdits.
	f.progress("# Progress\nupdated\n")
	write(t, filepath.Join(f.dir, "notes", "a.md"), "note 2\n")
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.wantEvents()
	if n := histCommitCount(t, f); n != 1 {
		t.Fatalf("commit count after progress/notes edit = %d, want 1", n)
	}

	// Editing design.md surfaces diff, logs docs.edited, and commits user-edit.
	f.now = t0.Add(time.Minute)
	write(t, filepath.Join(f.dir, "design.md"), "# Design\nline 1\nuser change\n")
	ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
	if !strings.HasPrefix(ctx, "The user changed design.md since your last completed turn:\n\n") {
		t.Errorf("unexpected header:\n%s", ctx)
	}
	if !strings.Contains(ctx, "+user change") {
		t.Errorf("diff missing added line:\n%s", ctx)
	}
	f.wantEvents(`docs.edited {"files":["design.md"]}`)
	if n := histCommitCount(t, f); n != 2 {
		t.Fatalf("commit count = %d, want 2", n)
	}
	if got := histGit(t, f, "log", "-1", "--format=%s"); got != "user-edit" {
		t.Errorf("commit message = %q, want user-edit", got)
	}

	// Next prompt-submit with no further edits prints nothing.
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.wantEvents()
	if n := histCommitCount(t, f); n != 2 {
		t.Errorf("unexpected extra commit: count = %d", n)
	}

	// Editing both design.md and task.md lists them in canonical order: task.md, design.md.
	f.now = t0.Add(2 * time.Minute)
	write(t, filepath.Join(f.dir, "design.md"), "# Design\nline 1\nuser change 2\n")
	write(t, filepath.Join(f.dir, "task.md"), "# Task\nline 1\ntask edit\n")
	ctx = parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
	if !strings.HasPrefix(ctx, "The user changed task.md, design.md since your last completed turn:\n\n") {
		t.Errorf("unexpected header:\n%s", ctx)
	}
	if !strings.Contains(ctx, "+task edit") || !strings.Contains(ctx, "+user change 2") {
		t.Errorf("diff missing expected lines:\n%s", ctx)
	}
	f.wantEvents(`docs.edited {"files":["task.md","design.md"]}`)
}

func TestPromptSubmitTaskNotification(t *testing.T) {
	t.Run("mid-turn skipped", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			setup func(f *fixture)
		}{
			{"working", func(f *fixture) {
				f.set(func(r *session.Record) { r.Activity = session.Working; r.InTurn = true })
			}},
			{"pre-upgrade working without in_turn", func(f *fixture) {
				f.set(func(r *session.Record) { r.Activity = session.Working; r.InTurn = false })
			}},
			{"coordinator permission mid-turn", func(f *fixture) {
				f.set(func(r *session.Record) { r.Activity = session.Permission; r.InTurn = true })
			}},
			{"missing record", func(f *fixture) {
				if err := os.RemoveAll(f.meta("sessions")); err != nil {
					f.t.Fatal(err)
				}
			}},
			{"ended record", func(f *fixture) {
				f.set(func(r *session.Record) { r.End("prompt_input_exit", t0) })
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := setup(t)
				f.set(func(*session.Record) {})
				write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")
				f.quiet("stop", f.payload("Stop"))
				f.wantEvents(turnEnded)

				tc.setup(f)
				write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")

				// Recorded background-command notification and leading-whitespace form are skipped.
				f.quiet("prompt-submit", f.payload("UserPromptSubmit-background-command-finished"))
				if n := histCommitCount(t, f); n != 1 {
					t.Fatalf("notification consumed edit: commit count = %d, want 1", n)
				}
				tc.setup(f)
				f.quiet("prompt-submit", f.payload("UserPromptSubmit", `"Run the tests."`, `"  \n<task-notification>done</task-notification>"`))
				if n := histCommitCount(t, f); n != 1 {
					t.Fatalf("whitespace notification consumed edit: commit count = %d, want 1", n)
				}

				// The next real user prompt still sees the edit.
				ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
				if !strings.Contains(ctx, "+v2") {
					t.Errorf("subsequent user prompt missed edit:\n%s", ctx)
				}
				l, err := events.Read(f.dir, 0)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, ev := range l.Events {
					if ev.Type == events.DocsEdited {
						found = true
					}
				}
				if !found {
					t.Error("missing docs.edited event")
				}
			})
		}
	})

	t.Run("idle surfaces edits before notification turn stops", func(t *testing.T) {
		f := setup(t)
		f.set(func(*session.Record) {})
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")

		// 1. Coordinator ends turn -> activity is idle, v1 is snapshotted.
		f.quiet("stop", f.payload("Stop"))
		f.wantEvents(turnEnded)
		f.wantActivity(session.Idle, t0)
		if f.record().InTurn {
			t.Fatal("expected InTurn=false after stop")
		}

		// 2. User edits design.md while coordinator is idle waiting for background work.
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")

		// 3. Background task notification wakes the idle coordinator -> edit is surfaced,
		//    logged as docs.edited, and committed as user-edit before Stop can swallow it.
		f.now = t0.Add(time.Minute)
		ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit-background-command-finished")))
		if !strings.HasPrefix(ctx, "The user changed design.md since your last completed turn:\n\n") || !strings.Contains(ctx, "+v2") {
			t.Errorf("unexpected context on idle notification:\n%s", ctx)
		}
		f.wantEvents(`docs.edited {"files":["design.md"]}`)
		f.wantActivity(session.Working, f.now)
		if !f.record().InTurn {
			t.Fatal("expected InTurn=true after prompt-submit")
		}
		if n := histCommitCount(t, f); n != 2 {
			t.Fatalf("commit count = %d, want 2", n)
		}
		if got := histGit(t, f, "log", "-1", "--format=%s"); got != "user-edit" {
			t.Errorf("commit message = %q, want user-edit", got)
		}

		// 4. Notification turn finishes (Stop) and 5. subsequent user prompt sees no duplicate edit.
		f.now = t0.Add(2 * time.Minute)
		f.quiet("stop", f.payload("Stop"))
		f.wantEvents(turnEnded)

		f.now = t0.Add(3 * time.Minute)
		f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
		f.wantEvents()
	})

	t.Run("idle after subagent notification surfaces edits", func(t *testing.T) {
		f := setup(t)
		f.set(func(*session.Record) {})
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")

		// 1. Coordinator launches a background subagent and stops -> idle, InTurn=false.
		f.quiet("stop", f.payload("Stop"))
		f.wantEvents(turnEnded)

		// 2. Subagent asks for permission -> Activity becomes permission, InTurn stays false.
		f.now = t0.Add(time.Minute)
		subagentNotif := f.payload("Notification-permission-prompt", `"prompt_id"`, `"agent_id": "a1", "prompt_id"`)
		f.quiet("notification", subagentNotif)
		f.wantEvents(asked)
		if r := f.record(); r.Activity != session.Permission || r.InTurn {
			t.Fatalf("expected Activity=permission, InTurn=false; got %+v", r)
		}

		// 3. User edits design.md while coordinator is still between turns.
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")

		// 4. Subagent finishes -> <task-notification> surfaces the edit before Stop runs.
		f.now = t0.Add(2 * time.Minute)
		ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit-background-command-finished")))
		if !strings.HasPrefix(ctx, "The user changed design.md since your last completed turn:\n\n") || !strings.Contains(ctx, "+v2") {
			t.Errorf("unexpected context after subagent notification:\n%s", ctx)
		}
		f.wantEvents(`docs.edited {"files":["design.md"]}`)
		if n := histCommitCount(t, f); n != 2 {
			t.Fatalf("commit count = %d, want 2", n)
		}

		// 5. Notification turn stops and next user prompt does not duplicate.
		f.now = t0.Add(3 * time.Minute)
		f.quiet("stop", f.payload("Stop"))
		f.wantEvents(turnEnded)
		f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
		f.wantEvents()
	})

	t.Run("mid-turn coordinator notification keeps InTurn true", func(t *testing.T) {
		f := setup(t)
		f.set(func(*session.Record) {})
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")
		f.quiet("stop", f.payload("Stop"))
		f.wantEvents(turnEnded)

		// Start a coordinator turn, then trigger a permission prompt mid-turn.
		f.now = t0.Add(time.Minute)
		f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
		f.quiet("notification", f.payload("Notification-permission-prompt"))
		f.wantEvents(asked)
		if r := f.record(); r.Activity != session.Permission || !r.InTurn {
			t.Fatalf("expected Activity=permission, InTurn=true; got %+v", r)
		}

		// Mid-turn <task-notification> must skip edits.
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")
		f.quiet("prompt-submit", f.payload("UserPromptSubmit-background-command-finished"))
		f.wantEvents()
		if n := histCommitCount(t, f); n != 1 {
			t.Fatalf("mid-turn notification consumed edit: commit count = %d, want 1", n)
		}

		// Mid-turn compact preserves InTurn; abortTurn clears it.
		f.run("session-start", f.payload("SessionStart-compact"))
		if !f.record().InTurn {
			t.Error("mid-turn compact cleared InTurn")
		}
		f.quiet("turn-aborted", f.payload("Interrupt-stop"))
		if f.record().InTurn {
			t.Error("turn-aborted did not clear InTurn")
		}
	})
}

func TestPromptSubmitTruncation(t *testing.T) {
	t.Run("exact 150 lines not truncated", func(t *testing.T) {
		var b strings.Builder
		for i := range maxDiffLines {
			fmt.Fprintf(&b, "+line %03d\n", i+1)
		}
		got := limitUserEdits(tasktype.Development, &history.UserEdits{
			Files:      []string{"design.md"},
			Diff:       b.String(),
			BaseCommit: "abc1234",
		}, maxText)
		if strings.Contains(got, "mh task diff") {
			t.Errorf("150-line diff was unexpectedly truncated:\n%s", got)
		}
		if !strings.Contains(got, "+line 150") {
			t.Errorf("missing line 150:\n%s", got)
		}
	})

	t.Run("over 150 lines uses line cap and pre-edit SHA", func(t *testing.T) {
		f := setup(t)
		f.set(func(*session.Record) {})
		write(t, filepath.Join(f.dir, "task.md"), "# Task\n")
		write(t, filepath.Join(f.dir, "design.md"), "# Design\n")
		f.quiet("stop", f.payload("Stop"))
		f.wantEvents(turnEnded)
		preEditSHA := histGit(t, f, "rev-parse", "--short", "HEAD")

		var b strings.Builder
		b.WriteString("# Design\n")
		for i := range 200 {
			fmt.Fprintf(&b, "line %03d\n", i+1)
		}
		write(t, filepath.Join(f.dir, "design.md"), b.String())

		ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
		wantPointer := fmt.Sprintf("run `mh task diff design --since %s` for the rest)", preEditSHA)
		if !strings.Contains(ctx, "more lines; "+wantPointer) {
			t.Errorf("missing truncation pointer %q in:\n%s", wantPointer, ctx)
		}
		if len(ctx) > maxText {
			t.Errorf("context len = %d > maxText (%d)", len(ctx), maxText)
		}
		// Count body lines between header and footer.
		afterHeader, ok := strings.CutPrefix(ctx, "The user changed design.md since your last completed turn:\n\n")
		if !ok {
			t.Fatalf("missing header:\n%s", ctx)
		}
		bodyAndFooter := strings.Split(afterHeader, "\n")
		if len(bodyAndFooter) != maxDiffLines+1 {
			t.Errorf("lines after header = %d, want %d (150 diff + 1 footer)", len(bodyAndFooter), maxDiffLines+1)
		}
		f.wantEvents(`docs.edited {"files":["design.md"]}`)

		// Both task.md and design.md over 150 lines lists both shorthands in pointer.
		preEditSHA2 := histGit(t, f, "rev-parse", "--short", "HEAD")
		write(t, filepath.Join(f.dir, "task.md"), "# Task\n"+b.String())
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nchanged\n")
		ctx2 := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
		wantPointer2 := fmt.Sprintf("run `mh task diff task design --since %s` for the rest)", preEditSHA2)
		if !strings.Contains(ctx2, wantPointer2) {
			t.Errorf("missing dual-doc pointer %q in:\n%s", wantPointer2, ctx2)
		}
		f.wantEvents(`docs.edited {"files":["task.md","design.md"]}`)
	})

	t.Run("long lines exceeding maxText keep pointer intact", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			lines int
			width int
		}{
			{"few very long lines", 10, 1200},
			{"many long lines", 200, 100},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := setup(t)
				f.set(func(*session.Record) {})
				write(t, filepath.Join(f.dir, "design.md"), "# Design\n")
				f.quiet("stop", f.payload("Stop"))
				f.wantEvents(turnEnded)
				preEditSHA := histGit(t, f, "rev-parse", "--short", "HEAD")

				var b strings.Builder
				b.WriteString("# Design\n")
				chunk := strings.Repeat("é", tc.width)
				for i := range tc.lines {
					fmt.Fprintf(&b, "%03d %s\n", i+1, chunk)
				}
				write(t, filepath.Join(f.dir, "design.md"), b.String())

				ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
				if len(ctx) > maxText {
					t.Errorf("context len = %d, want <= %d", len(ctx), maxText)
				}
				if !utf8.ValidString(ctx) {
					t.Error("context is not valid UTF-8")
				}
				wantSuffix := fmt.Sprintf("\n... (truncated; run `mh task diff design --since %s` for the rest)", preEditSHA)
				if !strings.HasSuffix(ctx, wantSuffix) {
					t.Errorf("context tail = %q, want suffix %q", ctx[max(len(ctx)-120, 0):], wantSuffix)
				}
				f.wantEvents(`docs.edited {"files":["design.md"]}`)
			})
		}
	})
}

func TestPromptSubmitNonCoordinatorDoesNotConsumeEdits(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(turnEnded)

	write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")

	// A separate non-coordinator session (another process, no MH_ROLE) must not surface or consume edits.
	const otherID = "22222222-2222-4333-8444-555555555555"
	other := f.other(false)
	outOther := other.run("prompt-submit", other.payload("UserPromptSubmit", recordedID, otherID))
	if !strings.Contains(outOther, "Another coordinator is live") {
		t.Errorf("expected extra-session notice for separate session, got %q", outOther)
	}
	if strings.Contains(outOther, "The user changed") || strings.Contains(outOther, "+v2") {
		t.Errorf("non-coordinator surfaced edits:\n%s", outOther)
	}
	other.wantRole(otherID, session.RoleExtra)

	if n := histCommitCount(t, f); n != 1 {
		t.Fatalf("non-coordinator consumed edit: commit count = %d, want 1", n)
	}

	// Coordinator's next prompt-submit still sees the edit.
	ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
	if !strings.Contains(ctx, "+v2") {
		t.Errorf("coordinator missed edit:\n%s", ctx)
	}
	l, err := events.Read(f.dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundDocsEdited := false
	for _, ev := range l.Events {
		if ev.Type == events.DocsEdited {
			if ev.Session != recordedID {
				t.Errorf("docs.edited session = %q, want %q", ev.Session, recordedID)
			}
			foundDocsEdited = true
		}
	}
	if !foundDocsEdited {
		t.Error("missing docs.edited event")
	}
}

func TestEndedCoordinatorDoesNotConsumeOrSnapshotEdits(t *testing.T) {
	endRecord := func(t *testing.T, f *fixture, id string) {
		t.Helper()
		err := session.Update(f.dir, id, func(r *session.Record, _ bool) (bool, error) {
			r.End("forced", f.now)
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Run("prompt-submit", func(t *testing.T) {
		f := setup(t)
		f.start("startup", "a")
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")
		f.quiet("stop", f.payload("Stop", recordedID, "a"))
		if n := histCommitCount(t, f); n != 1 {
			t.Fatalf("initial commit count = %d, want 1", n)
		}

		// Force-end A (keeping Role=coordinator, non-zero Ended) and start live coordinator B.
		endRecord(t, f, "a")
		b := f.other(true)
		b.now = f.now
		if out := b.start("startup", "b"); out != "" {
			t.Fatalf("coordinator B start printed %q", out)
		}
		b.wantRole("b", session.RoleCoordinator)

		// User edits design.md.
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")

		// A's prompt-submit must become extra and NOT commit user-edit or log docs.edited.
		f.now = b.now.Add(time.Minute)
		outA := f.run("prompt-submit", f.payload("UserPromptSubmit", recordedID, "a"))
		if !strings.Contains(outA, "Another coordinator is live") {
			t.Errorf("expected extra-session notice for A, got %q", outA)
		}
		if strings.Contains(outA, "The user changed") || strings.Contains(outA, "+v2") {
			t.Errorf("ended coordinator A surfaced edits:\n%s", outA)
		}
		f.wantRole("a", session.RoleExtra)
		if n := histCommitCount(t, f); n != 1 {
			t.Fatalf("ended coordinator A consumed edit: commit count = %d, want 1", n)
		}
		l, err := events.Read(f.dir, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range l.Events {
			if ev.Type == events.DocsEdited {
				t.Errorf("unexpected docs.edited event after A's prompt-submit: %+v", ev)
			}
		}

		// B's next prompt-submit surfaces the edit and logs docs.edited under B.
		b.now = f.now.Add(time.Minute)
		ctxB := parseContext(t, b.run("prompt-submit", b.payload("UserPromptSubmit", recordedID, "b")))
		if !strings.HasPrefix(ctxB, "The user changed design.md since your last completed turn:\n\n") || !strings.Contains(ctxB, "+v2") {
			t.Errorf("coordinator B missed edit:\n%s", ctxB)
		}
		if n := histCommitCount(t, f); n != 2 {
			t.Fatalf("commit count after B prompt-submit = %d, want 2", n)
		}
		if got := histGit(t, f, "log", "-1", "--format=%s"); got != "user-edit" {
			t.Errorf("latest commit = %q, want user-edit", got)
		}
		l, err = events.Read(f.dir, 0)
		if err != nil {
			t.Fatal(err)
		}
		foundB := false
		for _, ev := range l.Events {
			if ev.Type == events.DocsEdited {
				if ev.Session != "b" {
					t.Errorf("docs.edited session = %q, want b", ev.Session)
				}
				foundB = true
			}
		}
		if !foundB {
			t.Error("missing docs.edited event for coordinator B")
		}
	})

	t.Run("stop", func(t *testing.T) {
		f := setup(t)
		f.start("startup", "a")
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")
		f.quiet("stop", f.payload("Stop", recordedID, "a"))
		if n := histCommitCount(t, f); n != 1 {
			t.Fatalf("initial commit count = %d, want 1", n)
		}

		// Force-end A while B is live.
		endRecord(t, f, "a")
		b := f.other(true)
		b.now = f.now
		if out := b.start("startup", "b"); out != "" {
			t.Fatalf("coordinator B start printed %q", out)
		}
		b.wantRole("b", session.RoleCoordinator)

		// User or B edits design.md and progress.md (with approval).
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")
		f.progress(validFM)

		// A's stop must not snapshot edits, check/diff frontmatter, or tag approval.
		f.now = b.now.Add(time.Minute)
		f.quiet("stop", f.payload("Stop", recordedID, "a"))
		if n := histCommitCount(t, f); n != 1 {
			t.Fatalf("ended coordinator A snapshotted edits: commit count = %d, want 1", n)
		}
		if histTagExists(f, "approval") || histTagExists(f, "approval-1") {
			t.Error("ended coordinator A tagged approval")
		}

		// B's prompt-submit still sees the edit to design.md.
		b.now = f.now.Add(time.Minute)
		ctxB := parseContext(t, b.run("prompt-submit", b.payload("UserPromptSubmit", recordedID, "b")))
		if !strings.Contains(ctxB, "+v2") {
			t.Errorf("coordinator B missed edit after A's stop:\n%s", ctxB)
		}
	})

	t.Run("hand-started clear with missed hooks surfaces edits", func(t *testing.T) {
		f := setup(t)
		f.env["MH_ROLE"] = ""
		f.start("startup", "a")
		f.claim("a")
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")
		f.quiet("stop", f.payload("Stop", recordedID, "a"))
		if n := histCommitCount(t, f); n != 1 {
			t.Fatalf("initial commit count = %d, want 1", n)
		}

		// User edits design.md; /clear runs with both hooks missed so session "c"
		// has no record and no MH_ROLE, only previous coordinator "a" in this process.
		write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")
		f.now = f.now.Add(time.Minute)
		ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit", recordedID, "c")))
		if !strings.HasPrefix(ctx, "The user changed design.md since your last completed turn:\n\n") || !strings.Contains(ctx, "+v2") {
			t.Errorf("post-clear coordinator missed edit:\n%s", ctx)
		}
		f.wantRole("c", session.RoleCoordinator)
		if n := histCommitCount(t, f); n != 2 {
			t.Fatalf("commit count = %d, want 2", n)
		}
	})
}

func TestPromptSubmitCommitFailureStillSurfaces(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	write(t, filepath.Join(f.dir, "design.md"), "# Design\nv1\n")
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(turnEnded)

	write(t, filepath.Join(f.dir, "design.md"), "# Design\nv2\n")

	// Plant a fresh ref lock so CheckUserEdits computes the diff but fails to commit user-edit.
	lockFile := filepath.Join(f.meta(history.RepoDir), "refs", "heads", "main.lock")
	if err := os.MkdirAll(filepath.Dir(lockFile), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, lockFile, "")
	t.Cleanup(func() { _ = os.Remove(lockFile) })
	f.log = "prompt-submit " + recordedID + ":"

	ctx := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
	if !strings.Contains(ctx, "+v2") {
		t.Errorf("expected surfaced diff despite commit failure:\n%s", ctx)
	}
	f.wantEvents(`docs.edited {"files":["design.md"]}`)
}

func BenchmarkStopWithHistory(b *testing.B) {
	setupDocs := func(b *testing.B) (*fixture, string) {
		b.Helper()
		f := setup(b)
		f.set(func(*session.Record) {})
		write(b, filepath.Join(f.dir, "task.md"), "# Task\n"+strings.Repeat("Context line.\n", 40))
		write(b, filepath.Join(f.dir, "design.md"), "# Design\n"+strings.Repeat("Design detail.\n", 80))
		f.progress(validFM)
		if err := os.MkdirAll(filepath.Join(f.dir, "notes"), 0o755); err != nil {
			b.Fatal(err)
		}
		write(b, filepath.Join(f.dir, "notes", "step-1.md"), strings.Repeat("Notes.\n", 30))
		stop := f.payload("Stop")
		// Prime the history repo and frontmatter snapshot.
		f.quiet("stop", stop)
		return f, stop
	}

	b.Run("unchanged", func(b *testing.B) {
		f, stop := setupDocs(b)
		b.ResetTimer()
		benchmark(b, "stop", stop, f.env)
	})

	b.Run("changed", func(b *testing.B) {
		f, stop := setupDocs(b)
		var out bytes.Buffer
		i := 0
		b.ResetTimer()
		for b.Loop() {
			i++
			b.StopTimer()
			f.progress(fmt.Sprintf("%s\nTurn %d\n", validFM, i))
			out.Reset()
			b.StartTimer()
			Run(b.Context(), Input{
				Event: "stop", Stdin: strings.NewReader(stop), Stdout: &out, PID: os.Getpid(), Now: t0.Add(time.Duration(i) * time.Second),
				Getenv: func(k string) string { return f.env[k] },
			})
			if out.Len() > 0 {
				b.Fatalf("printed %s", out.String())
			}
		}
	})
}
