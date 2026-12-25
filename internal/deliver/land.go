package deliver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
)

// NothingPushed ends every message about a landing that didn't touch the remote.
const NothingPushed = "(nothing was pushed)"

// Options are the settings of Land.
type Options struct {
	Repo       string
	Worktree   string // its folder name, or "" for the repo's main worktree
	Approved   string // the approved commit's ID, at least 7 hex digits
	Unreviewed bool   // don't require the final review
}

// RefusedError is a landing that the checks stopped. Nothing was pushed.
type RefusedError struct {
	Repo     string
	Problems []Problem
}

func (e *RefusedError) Error() string {
	var msgs []string
	for _, p := range e.Problems {
		msgs = append(msgs, p.Check+": "+p.Message)
	}
	return fmt.Sprintf("can't land %s: %s %s", e.Repo, strings.Join(msgs, "; "), NothingPushed)
}

// Result is what Land did.
type Result struct {
	Record    landing.Record // of the commit that landed, now or earlier
	Pushed    bool           // by this call
	Recovered bool           // the commit had landed, and only its record was missing
	Sync      repo.SyncResult
	Warnings  []string
}

// Check describes a landing with these options, without the approval's check.
// Like Preview, it only fetches.
func Check(ctx context.Context, c *config.Config, e *task.Entry, o Options) (*Repo, error) {
	in := task.Describe(ctx, c, e)
	r, err := inspect(ctx, c, in, o.Repo, o.Worktree)
	if err == nil {
		r.checkReview(ctx, in.Dir, r.Required && !o.Unreviewed)
		err = ctx.Err()
	}
	return r, err
}

// Land runs every check, pushes HEAD of the repo's worktree to the default
// branch, records the landing and syncs the main checkout (design M2 §5.4).
func Land(ctx context.Context, c *config.Config, e *task.Entry, o Options) (*Result, error) {
	res := &Result{}
	stop := func() {}
	defer func() { stop() }()
	locked := func() error {
		// Not before, since a signal couldn't end the wait for the lock then.
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		return land(ctx, c, e, o, res)
	}
	var err error
	if e.Managed() {
		err = fsx.WithLock(filepath.Join(e.Dir, task.MetaDir, task.LockName), locked)
	} else {
		err = locked()
	}
	if err != nil {
		// Errors from after the push starts are *pushError, and say what is known.
		var pe *pushError
		var re *RefusedError
		if !errors.As(err, &pe) && !errors.As(err, &re) {
			err = fmt.Errorf("%w %s", err, NothingPushed)
		}
		return nil, err
	}

	res.Sync.Repo = o.Repo
	if synced, err := repo.Sync(ctx, c, []string{o.Repo}); err != nil {
		res.Sync.Err = err
	} else {
		res.Sync = synced[0]
	}
	if res.Sync.Err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("the main checkout of %s wasn't synced, but the landing stands; fix this, then run mh repo sync %s: %v",
			o.Repo, o.Repo, res.Sync.Err))
	}
	return res, nil
}

// land is the part of Land that holds the task's lock.
func land(ctx context.Context, c *config.Config, e *task.Entry, o Options, res *Result) error {
	if e.File != nil {
		// Read again under the lock, in case the task changed meanwhile.
		f, err := task.Load(e.Dir)
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s was archived or deleted meanwhile", e.FullName())
		}
		e = &task.Entry{Name: e.Name, Dir: e.Dir, File: f, Err: err}
	}
	in := task.Describe(ctx, c, e)
	r, err := inspect(ctx, c, in, o.Repo, o.Worktree)
	if err != nil {
		return err
	}
	approved, err := r.checkApproval(ctx, o.Approved)
	if err != nil {
		return err
	}
	r.checkReview(ctx, in.Dir, r.Required && !o.Unreviewed)
	// After a Ctrl-C, failed git calls look like problems.
	if err := ctx.Err(); err != nil {
		return err
	}
	res.Warnings = append(res.Warnings, r.Warnings...)
	if len(r.Problems) > 0 {
		return &RefusedError{Repo: r.Repo, Problems: r.Problems}
	}
	if l := r.Recorded(); l != nil {
		res.Record = *l
		return nil
	}

	rec := landing.Record{Repo: r.Repo, Worktree: r.Worktree, Branch: r.Branch, DefaultBranch: r.DefaultBranch, SHA: r.Head, Approved: approved}
	if r.Review != nil && r.Review.CoversHead {
		rec.Reviewed = r.Review.Head
	}
	if r.AlreadyLanded {
		res.Recovered = true
	} else {
		rec.Before, rec.Commits = r.Target, len(r.Commits)
		warning, err := r.push(ctx)
		if err != nil {
			return err
		}
		if warning != "" {
			res.Warnings = append(res.Warnings, warning)
		}
		res.Pushed = true
	}

	// Nothing from here on may depend on ctx: the push is through.
	rec.Landed = time.Now().UTC().Truncate(time.Second)
	if err := landing.Append(in.Dir, rec); err != nil {
		return &pushError{fmt.Errorf("%s is on origin/%s, but the landing couldn't be recorded; fix this, then run mh task land again with --approved %s: %w",
			short(r.Head), r.DefaultBranch, r.Head, err)}
	}
	res.Record = rec
	if err := task.LogEvent(in.Dir, in.Name, events.Landed, events.LandedData{Repo: rec.Repo, Worktree: rec.Worktree, Branch: rec.Branch,
		DefaultBranch: rec.DefaultBranch, Before: rec.Before, SHA: rec.SHA, Commits: rec.Commits, Approved: rec.Approved, Reviewed: rec.Reviewed}); err != nil {
		res.Warnings = append(res.Warnings, err.Error())
	}
	return nil
}

// Recorded returns the record of HEAD's landing, or nil if it has none or isn't
// in the default branch any more.
func (r *Repo) Recorded() *landing.Record {
	i := slices.IndexFunc(r.Landings, func(l landing.Record) bool { return l.SHA == r.Head })
	if !r.AlreadyLanded || i < 0 {
		return nil
	}
	return &r.Landings[i]
}

// checkApproval checks that HEAD is the approved commit or, after a rebase, the
// same change with the same messages. It returns the approved commit's full ID.
func (r *Repo) checkApproval(ctx context.Context, approved string) (string, error) {
	if r.Head == "" || r.inTarget && !r.AlreadyLanded || r.Recorded() != nil {
		return "", nil
	}
	id, err := gitx.RevParse(ctx, r.path, approved)
	// A branch or tag can have a name that looks like a short ID.
	if err != nil || !strings.HasPrefix(id, strings.ToLower(approved)) {
		r.problem(CheckApproval, "--approved %s isn't a commit of %s, or is ambiguous; pass the full ID of the commit the user approved", approved, r.Repo)
		return "", nil
	}
	switch {
	case id == r.Head:
		return id, nil
	case r.AlreadyLanded:
		r.problem(CheckNothing, "HEAD is already in origin/%s without a recorded landing, and it isn't the approved commit %s; if this is the landed work, record it with --approved %s",
			r.DefaultBranch, short(id), r.Head)
		return id, nil
	case r.Target == "":
		return id, nil // the fetch problem is enough
	}
	const advice = "show the user the preview, and pass the commit they approve"
	same, err := landing.SameChange(ctx, r.path, id, r.Head, r.Target)
	if err != nil {
		return "", err
	}
	if !same {
		r.problem(CheckApproval, "HEAD (%s) isn't the approved commit %s, nor the same change; %s", short(r.Head), short(id), advice)
		return id, nil
	}
	commits, err := gitx.Log(ctx, r.path, r.Target, id)
	if err != nil {
		return "", err
	}
	if !slices.EqualFunc(commits, r.Commits, func(a, b gitx.Commit) bool { return a.Message == b.Message }) {
		r.problem(CheckApproval, "HEAD (%s) is the same change as the approved commit %s, but its commits or their messages differ; %s", short(r.Head), short(id), advice)
	}
	return id, nil
}

// pushError is an error from after the push started.
type pushError struct{ err error }

func (e *pushError) Error() string { return e.err.Error() }
func (e *pushError) Unwrap() error { return e.err }

// push pushes HEAD. If git says that failed, the remote decides: the warning is
// for a commit that arrived anyway.
func (r *Repo) push(ctx context.Context) (warning string, err error) {
	pushErr := gitx.PushCommit(ctx, r.path, r.Head, r.DefaultBranch)
	if pushErr == nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	head, branch := short(r.Head), "origin/"+r.DefaultBranch
	ref := "refs/remotes/" + branch
	err = gitx.Fetch(ctx, r.path, "refs/heads/"+r.DefaultBranch)
	arrived := false
	if err == nil {
		arrived, err = gitx.IsAncestor(ctx, r.path, r.Head, ref)
	}
	var pe *gitx.PushError
	switch {
	case arrived:
		return fmt.Sprintf("git push failed, but %s is on %s, so this counts as landed: %v", head, branch, pushErr), nil
	case err != nil:
		return "", &pushError{fmt.Errorf("the push failed, and so did checking %s afterwards, so mh can't tell whether %s arrived; "+
			"once the remote can be reached, run the same command again: %w\n%w", branch, head, pushErr, err)}
	case !errors.As(pushErr, &pe) || !pe.Rejected:
		return "", &pushError{fmt.Errorf("the push failed; %s doesn't have %s so far, but mh can't tell whether it may still arrive; "+
			"fix what git reports, if anything, then run the same command again: %w", branch, head, pushErr)}
	}
	next := "fix this, then land again"
	if ok, err := gitx.IsAncestor(ctx, r.path, ref, r.Head); err == nil && !ok {
		next = fmt.Sprintf("%s moved meanwhile; rebase, run the checks, then land again with the same --approved", r.DefaultBranch)
	}
	return "", &pushError{fmt.Errorf("the push was rejected; %s: %w\n%s", next, pushErr, NothingPushed)}
}
