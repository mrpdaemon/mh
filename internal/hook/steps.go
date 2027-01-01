package hook

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

const (
	sourceCompact       = "compact"
	permissionPrompt    = "permission_prompt"
	pendingApprovalFile = "pending-approval"
	pendingApprovalLock = "pending-approval.lock"

	maxMessage   = 1 << 10 // of permission.requested
	maxDiffLines = 150     // of surfaced user-edit diffs

	reloadLine = "Your context was compacted. Run `mh role coordinator` to load your instructions again before you go on."

	promptTimeout = 5 * time.Second // of rendering a phase, well within the Stop hook's 30 s

	// Limits of frontmatter.invalid, which keep it under events.MaxLine.
	maxErrors   = 10
	maxErrorLen = 500
)

// endStale ends the sessions this one replaces or outlived.
func endStale(r *run) error {
	return session.EndStale(r.taskDir, r.taskName(), r.payload.SessionID, r.harness())
}

// replaceStale is endStale for a harness that announces only new sessions, not
// resumed ones. A session can also have moved to another process unnoticed.
func replaceStale(r *run) error {
	moved := func(rec *session.Record) bool {
		return running(rec) && r.harness().PID != 0 && session.ByProcess([]*session.Record{rec}, r.harness()) == nil
	}
	if r.record != nil && running(r.record) && !moved(r.record) {
		return nil
	}
	err := endStale(r)
	if rec, loadErr := session.Load(r.taskDir, r.payload.SessionID); loadErr == nil {
		r.record = rec
	}
	r.change(func(rec *session.Record) error {
		if moved(rec) {
			return r.start(rec, "")
		}
		return nil
	})
	return err
}

// replacement returns the session that took over from rec's in the same
// process, if this call is only background work waking rec's. Coming back with
// /resume looks the same, but for a new prompt.
func (r *run) replacement(rec *session.Record) *session.Record {
	if rec == nil || rec.Ended.IsZero() || r.payload.LastInput == "" || rec.LastInput != r.payload.LastInput {
		return nil
	}
	recs, err := session.All(r.taskDir)
	r.fail(err)
	return session.ByProcess(recs, r.harness())
}

func (r *run) noteReplaced(by *session.Record) {
	if r.in.Event == "model-call" && by.Role == session.RoleCoordinator {
		r.addContext(session.ReplacedNotice(r.taskName()))
	}
}

func startSession(r *run) error {
	r.change(func(rec *session.Record) error { return r.start(rec, r.payload.Source) })
	return nil
}

// reloadAfterCompact tells the coordinator that its instructions are now only
// part of a summary, and repeats the notice of a wind-down.
func reloadAfterCompact(r *run) error {
	if r.payload.Source != sourceCompact || !r.coordinator() {
		return nil
	}
	r.addContext(reloadLine)
	notice, err := r.takeWindDown(false, true)
	if notice != "" {
		r.addContext(notice)
	}
	return err
}

// start creates or refreshes rec, claims the coordinator role if it can, and
// logs session.started. The source is "" when mh missed the real start.
func (r *run) start(rec *session.Record, source string) error {
	role, holder, err := r.role(rec, source)
	if err != nil {
		return err
	}
	hadRole := goesOn(rec) && rec.Role == role
	if rec.Started.IsZero() {
		rec.Started = r.now()
	}
	rec.Ended, rec.EndReason = time.Time{}, ""
	proc := r.harness()
	rec.Harness, rec.Role, rec.MHLaunched = r.dialect.harness, role, r.in.Getenv("MH_ROLE") != ""
	rec.Source, rec.Transcript, rec.Cwd = source, r.payload.Transcript, r.payload.Cwd
	rec.PID, rec.PIDStart, rec.TmuxPane = proc.PID, proc.Start, r.in.Getenv("TMUX_PANE")
	// An automatic compaction happens in the middle of a turn.
	if source != sourceCompact || rec.Activity == "" {
		rec.Activity, rec.ActivitySince = session.Idle, r.now()
		rec.InTurn = false
		rec.ForgetPrompt()
		rec.ForgetSubagents()
		rec.Commands = 0
	}
	ev, err := events.New("", events.SessionStarted, events.SessionStartedData{
		Harness: rec.Harness, Role: rec.Role, Source: source, Transcript: rec.Transcript, PID: rec.PID, Pane: rec.TmuxPane,
	})
	if err != nil {
		return err
	}
	r.started = &ev
	if role == session.RoleCoordinator && !hadRole {
		ev, err := events.New("", events.SessionClaimed, events.SessionClaimedData{Role: role})
		if err != nil {
			return err
		}
		// Ahead of what the call's other steps logged, so right after session.started.
		r.events = slices.Concat([]events.Event{ev}, r.events)
		// After the commit, so that it's logged after the claim.
		r.after = append(r.after, func() error {
			_, err := task.LiftWindDown(r.taskDir, r.taskName(), events.LiftedBySession)
			return err
		})
	}
	if role == session.RoleExtra && slices.Contains([]string{"session-start", "prompt-submit", "model-call"}, r.in.Event) {
		r.addContext(session.Notice(r.taskName(), holder))
	}
	return nil
}

// role decides the role of a session that starts, with the lock held. For an
// extra session, holder is the live coordinator, or nil if it has ended since.
func (r *run) role(rec *session.Record, source string) (role string, holder *session.Record, err error) {
	holder, previous, err := r.otherSessions()
	if err != nil {
		return "", nil, err
	}
	switch {
	case running(rec) && rec.Role == session.RoleCoordinator:
		return session.RoleCoordinator, nil, nil
	case holder != nil, running(rec) && rec.Role == session.RoleExtra && source == sourceCompact:
		return session.RoleExtra, holder, nil
	case r.in.Getenv("MH_ROLE") == session.RoleCoordinator, rec.Role == session.RoleCoordinator,
		previous != nil && previous.Role == session.RoleCoordinator:
		return session.RoleCoordinator, nil, nil
	}
	return "", nil, nil
}

// otherSessions finds the live coordinator in another process, and the session
// this one's process ran before, such as the one that /clear ended. That one
// never counts as the holder, even if mh missed its end.
func (r *run) otherSessions() (holder, previous *session.Record, err error) {
	recs, err := session.All(r.taskDir)
	if err != nil {
		return nil, nil, err
	}
	proc := r.harness()
	var others []*session.Record
	for _, o := range recs {
		switch {
		case o.ID == r.payload.SessionID:
		case proc.PID == 0 || o.PID != proc.PID || !procx.SameStart(o.PIDStart, proc.Start):
			others = append(others, o)
		case previous == nil || o.ActivitySince.After(previous.ActivitySince):
			previous = o
		}
	}
	return session.Holder(others, r.payload.SessionID), previous, nil
}

func endSession(r *run) error {
	r.change(func(rec *session.Record) error {
		if rec.Started.IsZero() || !rec.End(r.payload.Reason, r.now()) {
			return nil
		}
		return r.emit(events.SessionEnded, events.SessionEndedData{Reason: r.payload.Reason})
	})
	return nil
}

// startTurn also runs when background work ends or an agent sends a message,
// which are prompts too. They leave another subagent's permission prompt open.
func startTurn(r *run) error {
	r.change(func(rec *session.Record) error {
		if rec.Started.IsZero() || !rec.Ended.IsZero() {
			if err := r.start(rec, ""); err != nil {
				return err
			}
		}
		if !rec.SubagentPrompt() || !r.payload.fromOther(rec.PromptAgent) {
			rec.SetActivity(session.Working, r.now())
		}
		rec.InTurn = true
		r.noteInput(rec)
		return nil
	})
	return nil
}

func (r *run) noteInput(rec *session.Record) {
	if r.payload.LastInput != "" {
		rec.LastInput = r.payload.LastInput
	}
}

// startsNoTurn also passes a prompt that the user typed in mid-turn, so that
// the record has it.
func startsNoTurn(r *run) bool {
	noted := r.record != nil && (r.payload.LastInput == "" || r.payload.LastInput == r.record.LastInput)
	if r.payload.MidTurn {
		return noted && running(r.record) && r.record.InTurn
	}
	// The call that compacts. Once noteCompaction has run, it's a wake-up.
	return r.payload.Compact && !noted
}

// noteCompaction leaves the reminder to a later turn: agy and fx report a
// compaction when it's done, agy as a turn of its own.
func noteCompaction(r *run) error {
	r.change(func(rec *session.Record) error {
		if !running(rec) {
			if err := r.start(rec, ""); err != nil {
				return err
			}
		}
		rec.SetActivity(session.Idle, r.now())
		rec.InTurn, rec.Reload = false, true
		// Esc ends a turn without a Stop, so the last count can be outdated.
		rec.Subagents, rec.SubagentsKnown = r.payload.BackgroundTasks.subagents()
		r.noteInput(rec)
		return nil
	})
	return nil
}

// remindReload is reloadAfterCompact for the turn after noteCompaction, where
// remindWindDown repeats the notice.
func remindReload(r *run) error {
	if r.record == nil || !r.record.Reload || r.frozen() {
		return nil
	}
	if r.coordinator() {
		r.addContext(reloadLine)
	}
	r.change(func(rec *session.Record) error { rec.Reload = false; return nil })
	return nil
}

// remindRoles tells the coordinator at a prompt that the task's roles changed.
func remindRoles(r *run) error {
	if r.takeRolesChanged() {
		r.addContext(session.RolesNotice)
	}
	return nil
}

// blockForRoles is remindRoles for the end of a turn. One that a hook already
// continued can't be blocked again, which leaves it to the next prompt.
func blockForRoles(r *run) error {
	if !r.payload.StopHookActive && r.takeRolesChanged() {
		r.block(session.RolesNotice)
	}
	return nil
}

// takeRolesChanged reports whether the coordinator has to be told that the
// task's roles changed, and clears the mark if so.
func (r *run) takeRolesChanged() bool {
	if r.record == nil || !r.record.RolesChanged || !r.coordinator() || r.frozen() {
		return false
	}
	r.change(func(rec *session.Record) error { rec.RolesChanged = false; return nil })
	return true
}

// remindWindDown tells the coordinator at a prompt that the task winds down, or
// that this was called off.
func remindWindDown(r *run) error {
	notice, err := r.takeWindDown(true, r.record != nil && r.record.Reload)
	if notice != "" {
		r.addContext(notice)
	}
	return err
}

// blockForWindDown is remindWindDown for the end of a turn, with the same limit
// as blockForRoles. A turn that ends anyway isn't continued for a call-off.
func blockForWindDown(r *run) error {
	if r.payload.StopHookActive {
		return nil
	}
	notice, err := r.takeWindDown(false, false)
	if notice != "" {
		r.block(notice)
	}
	return err
}

// remindFrozen tells the coordinator at every prompt that the task is frozen.
func remindFrozen(r *run) error {
	if !r.coordinator() {
		return nil
	}
	mark, err := task.ReadFrozen(r.taskDir)
	if mark != nil || err != nil {
		r.addContext(session.FrozenNotice(r.taskName(), r.taskType()))
	}
	return err
}

// frozen reports whether the task is frozen, also if mh can't tell. What would send
// the coordinator back to work, or to mh role coordinator, then waits until it isn't.
func (r *run) frozen() bool {
	mark, err := task.ReadFrozen(r.taskDir)
	return mark != nil || err != nil
}

// takeWindDown returns what the coordinator has to be told about the task's
// wind-down, or "", and notes in the record that it was. A call-off is left for
// later unless calledOff is set. repeat gives the notice again if it was told.
func (r *run) takeWindDown(calledOff, repeat bool) (notice string, err error) {
	if !r.coordinator() || r.frozen() {
		return "", nil
	}
	mark, err := task.ReadWindDown(r.taskDir)
	if err != nil {
		return "", err
	}
	var since, told time.Time
	// A session that becomes the coordinator in this call lifts the mark after the commit.
	if mark != nil && r.record != nil && goesOn(r.record) {
		since = mark.Since
	}
	if r.record != nil {
		told = r.record.WindDown
	}
	switch {
	case since.IsZero() && (told.IsZero() || !calledOff), since.Equal(told) && !repeat:
		return "", nil
	case since.IsZero():
		notice = session.WindDownLiftedNotice
	default:
		notice = session.WindDownNotice(r.taskType())
	}
	r.change(func(rec *session.Record) error { rec.WindDown = since; return nil })
	return notice, nil
}

// surfaceEdits checks whether the user edited task.md, design.md or what the task's
// type has in their place since the last snapshot, surfaces the diff as added context,
// logs docs.edited, and snapshots those edits as "user-edit".
func surfaceEdits(r *run) error {
	if !r.coordinator() {
		return nil
	}
	// Skip mid-turn notifications and agents' messages so the coordinator's
	// in-progress edits aren't attributed to the user; when the coordinator is
	// idle (even if a subagent's permission prompt left Activity == permission),
	// surface edits before the notification turn's Stop commits them.
	_, ok := r.payload.sender()
	// A user's prompt is no sign of an open turn in a session whose start mh missed.
	missedStart := r.in.Event == "prompt-submit" && !ok && (r.record == nil || !running(r.record))
	if (ok || r.payload.MidTurn) && !missedStart && !coordinatorIdle(r.record) {
		return nil
	}
	// A conversation replaced meanwhile leaves the edits to the new one. That
	// can still happen during the git calls, which mustn't hold the session lock.
	if r.payload.LastInput != "" {
		if rec, err := session.Load(r.taskDir, r.payload.SessionID); err == nil && r.replacement(rec) != nil {
			return nil
		}
	}
	t := r.taskType()
	if t == nil {
		return nil
	}
	edits, err := history.CheckUserEdits(r.ctx, r.taskDir, t, r.in.Now)
	if edits == nil {
		return err
	}
	r.fail(err)
	limit := maxText
	for _, line := range r.context {
		limit -= len(line) + 1
	}
	r.addContext(limitUserEdits(t, edits, limit))
	return r.emit(events.DocsEdited, events.DocsEditedData{Files: edits.Files})
}

func limitUserEdits(t *tasktype.Type, edits *history.UserEdits, limit int) string {
	header := fmt.Sprintf("The user changed %s since your last completed turn:\n\n", strings.Join(edits.Files, ", "))
	body := strings.TrimSuffix(edits.Diff, "\n")
	lines := strings.Split(body, "\n")

	var footer string
	if len(lines) > maxDiffLines {
		more := len(lines) - maxDiffLines
		body = strings.Join(lines[:maxDiffLines], "\n")
		footer = fmt.Sprintf("\n... (%d more lines; run `mh task diff %s --since %s` for the rest)",
			more, selectors(t, edits.Files), edits.BaseCommit)
	}
	if len(header)+len(body)+len(footer) <= limit {
		return header + body + footer
	}
	// Preserve the diff pointer even when long lines push the text past the limit.
	footer = fmt.Sprintf("\n... (truncated; run `mh task diff %s --since %s` for the rest)",
		selectors(t, edits.Files), edits.BaseCommit)
	avail := max(limit-len(header)-len(footer), 0)
	return header + events.Truncate(body, avail) + footer
}

// selectors names the documents as arguments of mh task diff.
func selectors(t *tasktype.Type, files []string) string {
	var out []string
	for _, d := range t.Documents {
		if slices.Contains(files, d.Path) {
			out = append(out, d.Selector)
		}
	}
	return strings.Join(out, " ")
}

// checkFrontmatter blocks on invalid front matter, and logs what changed in
// valid front matter since the last turn.
func checkFrontmatter(r *run) error {
	if !r.coordinator() {
		return nil
	}
	t := r.taskType()
	if t == nil {
		return nil
	}
	res, err := frontmatter.Load(r.taskDir, t)
	if err != nil {
		return err
	}
	switch res.State {
	case frontmatter.Invalid:
		var all, logged []string
		for i, p := range res.Errors {
			all = append(all, p.String())
			if i < maxErrors {
				logged = append(logged, events.Truncate(p.String(), maxErrorLen))
			}
		}
		const fix = "\nFix the front matter in progress.md, then end your turn."
		// blockForRoles and blockForWindDown can add their texts.
		room := maxText - len(fix) - len("\n\n"+session.RolesNotice) - len("\n\n"+session.WindDownNotice(t))
		r.block(events.Truncate(strings.Join(all, "\n"), room) + fix)
		return r.emit(events.FrontmatterInvalid, events.FrontmatterInvalidData{Errors: logged})
	case frontmatter.OK:
		r.phase = res.FrontMatter.Phase
		r.change(func(*session.Record) error { return r.diffFrontmatter(res.FrontMatter) })
	}
	return nil
}

// diffFrontmatter runs under the lock, so that two calls never log one change.
func (r *run) diffFrontmatter(cur *frontmatter.FrontMatter) error {
	prev, err := frontmatter.LoadSnapshot(r.taskDir)
	r.fail(err)
	if reflect.DeepEqual(prev, cur) {
		return nil
	}
	evs, err := frontmatter.Diff(prev, cur)
	if err != nil {
		return err
	}
	approved := r.taskType().ApprovalSnapshot &&
		slices.ContainsFunc(evs, func(ev events.Event) bool { return ev.Type == events.ApprovalRecorded })
	r.events = append(r.events, evs...)
	r.saves = append(r.saves, func() error {
		if err := frontmatter.SaveSnapshot(r.taskDir, cur); err != nil {
			return err
		}
		if approved {
			token := cur.Approved + " " + r.in.Now.UTC().Format(time.RFC3339Nano)
			if err := writePendingApproval(r.taskDir, token); err != nil {
				r.pendingApproval = true
				return err
			}
		} else if cur.Approved == "" {
			if err := removePendingApproval(r.taskDir); err != nil {
				return err
			}
		}
		return nil
	})
	return nil
}

// snapshotHistory snapshots the documents of the task's type after commit, tagging
// approvals whenever a pending approval marker is present (or was flagged in
// memory if writing the marker failed).
func snapshotHistory(r *run) error {
	if !r.coordinator() {
		return nil
	}
	t := r.taskType()
	if t == nil {
		return nil
	}
	r.after = append(r.after, func() error {
		msg := fmt.Sprintf("turn %s %s", r.payload.SessionID, r.in.Now.UTC().Format(time.RFC3339))
		runSnapshot := func(tag bool) (history.SnapshotResult, error) {
			return history.Snapshot(r.ctx, r.taskDir, t, msg, history.SnapshotOptions{
				Now:         r.in.Now,
				TagApproval: tag,
			})
		}
		if r.pendingApproval {
			_, err := runSnapshot(true)
			return err
		}
		if !hasPendingApproval(r.taskDir) {
			_, err := runSnapshot(false)
			return err
		}
		return fsx.WithLock(pendingApprovalLockPath(r.taskDir), func() error {
			marker, ok, err := readPendingApproval(r.taskDir)
			if err != nil {
				return err
			}
			res, snapErr := runSnapshot(ok)
			if ok && res.ApprovalTag != "" {
				if clearErr := clearPendingApproval(r.taskDir, marker); clearErr != nil {
					return errors.Join(snapErr, clearErr)
				}
			}
			return snapErr
		})
	})
	return nil
}

func pendingApprovalPath(taskDir string) string {
	return filepath.Join(taskDir, task.MetaDir, "cache", pendingApprovalFile)
}

func pendingApprovalLockPath(taskDir string) string {
	return filepath.Join(taskDir, task.MetaDir, "cache", pendingApprovalLock)
}

func writePendingApproval(taskDir, token string) error {
	path := pendingApprovalPath(taskDir)
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return fsx.WriteFileNoSync(path, []byte(token+"\n"), 0o644)
}

func hasPendingApproval(taskDir string) bool {
	fi, err := os.Stat(pendingApprovalPath(taskDir))
	return err == nil && !fi.IsDir()
}

func readPendingApproval(taskDir string) (string, bool, error) {
	b, err := os.ReadFile(pendingApprovalPath(taskDir))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(b), true, nil
}

func clearPendingApproval(taskDir, want string) error {
	cur, ok, err := readPendingApproval(taskDir)
	if err != nil || !ok || cur != want {
		return err
	}
	return removePendingApproval(taskDir)
}

func removePendingApproval(taskDir string) error {
	err := os.Remove(pendingApprovalPath(taskDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// remindPhase blocks once when the coordinator changed the phase without
// loading its instructions. A session that never loaded any is left alone.
func remindPhase(r *run) error {
	if r.phase == "" {
		return nil
	}
	loaded, err := prompt.LoadLoaded(r.taskDir)
	if err != nil || loaded == nil || loaded.Session != r.payload.SessionID {
		return err
	}
	remind := func(phase string) {
		r.change(func(rec *session.Record) error { rec.RemindedPhase = phase; return nil })
	}
	t := r.taskType()
	if t == nil {
		return nil
	}
	if prompt.Covers(t, loaded.Phase, r.phase) {
		remind("") // so that coming back to an earlier phase can remind again
		return nil
	}
	// A coordinator that was told to wind down starts nothing in the phase, until it's told of the call-off.
	if r.record != nil && !r.record.WindDown.IsZero() || r.frozen() {
		return nil
	}
	// If blockForRoles just told it to load everything, that includes the phase.
	if r.payload.StopHookActive || r.blocked() || r.record != nil && r.record.RemindedPhase == r.phase {
		return nil
	}
	if fullyReplaced(t) {
		remind("")
		return nil
	}
	remind(r.phase)

	text := fmt.Sprintf("The phase in progress.md is now `%s`, but you haven't loaded its instructions.", r.phase)
	var instructions string
	err = safely(func() (err error) { instructions, err = r.instructions(r.phase); return err })
	if inline := text + " Here they are:\n\n" + instructions; err == nil && len(inline) <= maxText {
		r.block(inline)
		r.after = append(r.after, func() error {
			return prompt.SaveLoaded(r.taskDir, &prompt.Loaded{Phase: r.phase, Session: r.payload.SessionID, At: r.in.Now})
		})
		return nil
	}
	r.block(text + fmt.Sprintf(" Run `mh role coordinator --phase %s` before you go on.", r.phase))
	return err
}

// fullyReplaced reports whether the user has replaced all of the coordinator's
// sections in tasks of type t, perhaps since they were loaded: then no phase has its
// own. When mh can't tell, the reminder goes ahead, and rendering it runs into the same
// error.
func fullyReplaced(t *tasktype.Type) bool {
	paths, err := loadPaths()
	if err != nil {
		return false
	}
	yes, err := prompt.HasReplacement(paths.RolesDir, t, prompt.RoleCoordinator)
	return err == nil && yes
}

// instructions returns what `mh role coordinator --phase` prints: the phase's
// sections, and a note if the generated files are out of date. It loads the whole
// config, which can run git for each repo, so only a reminder that is due may call it.
func (r *run) instructions(phase string) (string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, promptTimeout)
	defer cancel()
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		return "", err
	}
	d, _, err := prompt.Build(ctx, l, prompt.Request{
		Role: prompt.RoleCoordinator, Version: r.in.Version, Phase: phase, TaskDir: r.taskDir,
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := prompt.Render(&b, d); err != nil {
		return "", err
	}
	text := strings.TrimSpace(b.String())
	stale, _, err := launch.CheckTaskFiles(ctx, l, harness.Launch{Task: d.Task.FullName, TaskDir: r.taskDir, Version: r.in.Version, InHook: true})
	if err != nil {
		r.fail(fmt.Errorf("checking the generated files: %w", err))
	}
	if len(stale) > 0 {
		text += "\n\n" + launch.StaleFilesNote
	}
	return text, nil
}

// endTurn does nothing about a blocked turn but keep it working, whichever step
// blocks it. Either way, a subagent's prompt stays open unless the subagent is
// gone. It's the last step so that turn.ended is the last event.
func endTurn(r *run) error {
	r.change(func(rec *session.Record) error {
		if rec.Started.IsZero() {
			if err := r.start(rec, ""); err != nil {
				return err
			}
		}
		rec.InTurn = r.blocked()
		r.noteInput(rec)
		if !rec.SubagentPrompt() || r.payload.BackgroundTasks.lacks(rec.PromptAgent) {
			rec.SetActivity(ownActivity(rec), r.now())
		}
		if rec.InTurn {
			return nil
		}
		rec.Subagents, rec.SubagentsKnown = r.payload.BackgroundTasks.subagents()
		rec.Commands = r.payload.BackgroundTasks.commands()
		return r.emit(events.TurnEnded, nil)
	})
	return nil
}

// rememberPrompt notes who asks for permission. The prompt only counts as open
// once requestPermission runs, since most are answered before that.
func rememberPrompt(r *run) error {
	r.change(func(rec *session.Record) error {
		if goesOn(rec) {
			rec.PromptAgent, rec.PromptAgentType, rec.PromptTool = r.payload.AgentID, r.payload.AgentType, r.payload.ToolName
		}
		return nil
	})
	return nil
}

func requestPermission(r *run) error {
	if t := r.payload.NotificationType; t != "" && t != permissionPrompt {
		return nil
	}
	r.change(func(rec *session.Record) error {
		if rec.Started.IsZero() {
			if err := r.start(rec, ""); err != nil {
				return err
			}
		}
		rec.SetActivity(session.Permission, r.now())
		return r.emit(events.PermissionRequested, events.PermissionRequestedData{
			Message: events.Truncate(r.payload.Message, maxMessage), Tool: rec.PromptTool, AgentType: rec.PromptAgentType,
		})
	})
	return nil
}

// resumeTurn catches an answered permission prompt, and a turn whose start mh
// missed.
func resumeTurn(r *run) error {
	r.change(func(rec *session.Record) error { r.resume(rec); return nil })
	return nil
}

// resume tells whose prompt was answered by who made the call: another agent's
// call says nothing about it.
func (r *run) resume(rec *session.Record) {
	asker := ""
	if rec.SubagentPrompt() {
		asker = rec.PromptAgent
	}
	caller := r.payload.AgentID
	if !goesOn(rec) || rec.Activity == session.Working || caller != "" && caller != asker {
		return
	}
	if caller == "" {
		rec.InTurn = true
	}
	if caller == asker {
		rec.SetActivity(ownActivity(rec), r.now())
	}
}

// ownActivity is the activity without a prompt.
func ownActivity(rec *session.Record) string {
	if rec.InTurn {
		return session.Working
	}
	return session.Idle
}

func coordinatorIdle(rec *session.Record) bool {
	return rec != nil && running(rec) && !rec.InTurn && rec.Activity != session.Working
}

func nothingToResume(r *run) bool {
	if r.record == nil {
		return true
	}
	rec := *r.record
	r.resume(&rec)
	return rec == *r.record
}

func notRunning(r *run) bool { return r.record == nil || !running(r.record) }

func running(rec *session.Record) bool { return !rec.Started.IsZero() && rec.Ended.IsZero() }

// goesOn is running, but also counts a session whose harness has only restarted itself.
func goesOn(rec *session.Record) bool { return running(rec) || rec.Restarted() }

// abortTurn is for turns that the user interrupted, or that ended in an error.
// Claude Code sends no Stop for them. agy does, according to its docs, and pi
// does for an error.
func abortTurn(r *run) error {
	r.change(func(rec *session.Record) error {
		if goesOn(rec) {
			rec.SetActivity(session.Idle, r.now())
			rec.InTurn = false
			rec.ForgetSubagents()
		}
		return nil
	})
	return nil
}
