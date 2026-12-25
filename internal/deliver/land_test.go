package deliver

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func (f *fixture) runLand(ctx context.Context, o Options) (*Result, error) {
	f.Helper()
	c := f.load().Config
	e, err := task.Find(f.Context(), c, "t1", "")
	if err != nil {
		f.Fatal(err)
	}
	o.Repo = "app"
	return Land(ctx, c, e, o)
}

func (f *fixture) remote() string {
	f.Helper()
	return testutil.Git(f, f.origin, "for-each-ref")
}

func TestLandApproval(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(f *fixture) string // after two commits; returns what was approved
		want []string                // the problems, or nil if it lands
	}{
		{"HEAD", func(f *fixture) string { return f.reviewed }, nil},
		{"short ID", func(f *fixture) string { return strings.ToUpper(f.reviewed[:8]) }, nil},
		{"rebased", func(f *fixture) string {
			f.upstream("theirs.txt")
			f.git("fetch", "--quiet", "origin")
			f.git("rebase", "--quiet", "origin/main")
			return f.reviewed
		}, nil},
		{"same tree and messages in new commits", func(f *fixture) string {
			f.git("commit", "--quiet", "--amend", "--no-edit", "--date", "2020-01-01T00:00:00Z")
			return f.reviewed
		}, nil},
		{"squashed", func(f *fixture) string {
			f.git("reset", "--quiet", "--soft", f.base)
			f.git("commit", "--quiet", "-m", "Step 2")
			return f.reviewed
		}, []string{CheckApproval}},
		{"reordered", func(f *fixture) string {
			a := testutil.Commit(f, f.wt, "a.txt", "a\n", "A")
			b := testutil.Commit(f, f.wt, "b.txt", "b\n", "B")
			f.git("reset", "--quiet", "--hard", f.reviewed)
			f.git("cherry-pick", b, a)
			return b
		}, []string{CheckApproval}},
		{"unknown commit", func(*fixture) string { return strings.Repeat("ab", 20) }, []string{CheckApproval}},
		{"tag object", func(f *fixture) string {
			f.git("tag", "-a", "-m", "v1", "v1")
			return f.git("rev-parse", "v1")
		}, []string{CheckApproval}},
		{"tag named like an ID", func(f *fixture) string {
			f.git("tag", "abcdef12")
			return "abcdef12"
		}, []string{CheckApproval}},
		{"rebased, without a default branch to compare with", func(f *fixture) string {
			f.git("commit", "--quiet", "--amend", "-m", "Reworded")
			f.git("config", "remote.origin.fetch", "+refs/heads/other:refs/remotes/origin/other")
			f.git("update-ref", "-d", "refs/remotes/origin/main")
			return f.reviewed
		}, []string{CheckFetch}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.work()
			approved := tc.prep(f)
			head, before := f.git("rev-parse", "HEAD"), f.remote()
			res, err := f.runLand(t.Context(), Options{Approved: approved, Unreviewed: true})
			if tc.want == nil {
				if err != nil || !res.Pushed || res.Record.SHA != head || res.Record.Approved != f.reviewed {
					t.Errorf("got %+v, %v", res, err)
				}
				if got := testutil.Git(t, f.origin, "rev-parse", "main"); got != head {
					t.Errorf("main is at %s, want %s", got, head)
				}
				return
			}
			var re *RefusedError
			if !errors.As(err, &re) || !slices.Equal(checks(&Repo{Problems: re.Problems}), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
			if after := f.remote(); after != before {
				t.Errorf("remote refs before:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// A review that doesn't cover HEAD mustn't be recorded: archive treats its
// whole history as landed.
func TestLandDoesNotRecordOtherReviews(t *testing.T) {
	for name, prep := range map[string]func(f *fixture){
		"other commit": func(f *fixture) { f.reviewHead(f.base, false) },
		"dirty":        func(f *fixture) { f.reviewHead(f.reviewed, true) },
		"failed": func(f *fixture) {
			f.review("final-review.md", "exit status 1", map[string]agentrun.WorktreeHead{"app": {Head: f.reviewed}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.work()
			prep(f)
			res, err := f.runLand(t.Context(), Options{Approved: f.reviewed, Unreviewed: true})
			if err != nil || !res.Pushed || res.Record.Reviewed != "" {
				t.Errorf("got %+v, %v", res, err)
			}
		})
	}
}

func TestLandStopsBeforeThePush(t *testing.T) {
	f := newFixture(t)
	f.work()
	before := f.remote()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.runLand(ctx, Options{Approved: f.reviewed, Unreviewed: true}); !errors.Is(err, context.Canceled) || !strings.HasSuffix(err.Error(), NothingPushed) {
		t.Errorf("cancelled: %v", err)
	}

	c := f.load().Config
	e, err := task.Find(t.Context(), c, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(task.FilePath(f.taskDir)); err != nil {
		t.Fatal(err)
	}
	if _, err := Land(t.Context(), c, e, Options{Repo: "app", Approved: f.reviewed, Unreviewed: true}); err == nil ||
		!strings.Contains(err.Error(), "archived or deleted") || !strings.HasSuffix(err.Error(), NothingPushed) {
		t.Errorf("archived meanwhile: %v", err)
	}
	if after := f.remote(); after != before {
		t.Errorf("remote refs before:\n%s\nafter:\n%s", before, after)
	}
}
