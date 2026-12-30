package landing

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const (
	work  = "refs/heads/work"
	lower = "refs/heads/lower"
)

var missing = strings.Repeat("1", 40) // the ID of no commit

// forge plays GitHub in a second clone, with plain git. So repo, the user's
// clone, lacks what was merged or rebased there until it fetches.
type forge struct {
	*testing.T
	repo, dir string
}

func newForge(t *testing.T) *forge {
	t.Helper()
	repo := setup(t)
	return &forge{t, repo, testutil.Clone(t, testutil.Git(t, repo, "remote", "get-url", "origin"))}
}

func (f *forge) git(args ...string) string { f.Helper(); return testutil.Git(f, f.repo, args...) }
func (f *forge) hub(args ...string) string { f.Helper(); return testutil.Git(f, f.dir, args...) }

// layer commits twice to a new branch of the user's, on HEAD, and pushes it. Both
// commits change the same line, so a squash of them has the patch of neither.
func (f *forge) layer(branch, file string) string {
	f.Helper()
	f.git("checkout", "--quiet", "-b", branch)
	testutil.Commit(f, f.repo, file, lines(map[int]string{5: "one\n"}), branch+" one")
	head := testutil.Commit(f, f.repo, file, lines(map[int]string{5: "two\n"}), branch+" two")
	f.git("push", "--quiet", "origin", branch)
	return head
}

// stack is two layers: lower, and work on top of it.
func (f *forge) stack() (low, up string) {
	f.Helper()
	low = f.layer("lower", "base.txt")
	return low, f.layer("work", "upper.txt")
}

// on puts the forge's clone on a branch as it is on the origin.
func (f *forge) on(branch string) {
	f.Helper()
	f.hub("fetch", "--quiet", "origin")
	f.hub("checkout", "--quiet", "--detach", "refs/remotes/origin/"+branch)
}

// squash merges a head into a branch.
func (f *forge) squash(head, into string) string {
	f.Helper()
	f.on(into)
	f.hub("merge", "--quiet", "--squash", head)
	f.hub("commit", "--quiet", "-m", "Squash")
	f.hub("push", "--quiet", "origin", "HEAD:"+into)
	return f.hub("rev-parse", "HEAD")
}

// upstream commits an edit to the default branch.
func (f *forge) upstream(e edit) {
	f.Helper()
	f.on("main")
	e(f.T, f.dir)
	f.hub("add", "-A")
	f.hub("commit", "--quiet", "-m", "Upstream")
	f.hub("push", "--quiet", "origin", "HEAD:main")
}

// later changes the merged lines on the default branch again, after which only
// the PR shows that the work was merged.
func (f *forge) later() {
	f.Helper()
	f.upstream(func(t *testing.T, dir string) {
		base(map[int]string{5: "later\n"})(t, dir)
		write(t, dir, "upper.txt", "later\n")
	})
}

// restack rebases the commits in from..head onto the default branch, and moves
// the origin's work there. In a conflict, the commits' own lines win.
func (f *forge) restack(from, head string) string {
	f.Helper()
	f.on("main")
	f.hub("checkout", "--quiet", "--detach", head)
	f.hub("rebase", "--quiet", "-X", "theirs", "--onto", target, from)
	f.hub("push", "--quiet", "--force", "origin", "HEAD:work")
	return f.hub("rev-parse", "HEAD")
}

// amend replaces the user's last commit with one that has e instead.
func (f *forge) amend(e edit) {
	f.Helper()
	f.git("reset", "--quiet", "--hard", "HEAD~1")
	e(f.T, f.repo)
	f.git("commit", "--quiet", "-am", "Amended")
}

// replace makes head, with e committed on top if there is one, the origin's work.
func (f *forge) replace(head string, e edit, commit ...string) string {
	f.Helper()
	f.hub("fetch", "--quiet", "origin")
	f.hub("checkout", "--quiet", "--detach", head)
	if e != nil {
		e(f.T, f.dir)
		f.hub("add", "-A")
		f.hub(append([]string{"commit", "--quiet", "-m", "Replaced"}, commit...)...)
	}
	f.hub("push", "--quiet", "--force", "origin", "HEAD:work")
	return f.hub("rev-parse", "HEAD")
}

// fetch gets what a check that may fetch gets: the default branch, and the PRs'
// heads, by ID since the origin here has no refs/pull.
func (f *forge) fetch(prs []MergedPR) {
	f.Helper()
	if err := gitx.Fetch(ctx, f.repo, "main"); err != nil {
		f.Fatal(err)
	}
	for _, p := range prs {
		if !commitID.MatchString(p.Head) || p.Head == missing {
			continue
		}
		if err := gitx.FetchCommit(ctx, f.repo, "origin", p.Head); err != nil {
			f.Fatal(err)
		}
	}
}

// TestSafeMerged checks each history before the user's clone fetches, with
// GitHub's word, and after, without it (strict) and with it (reported). Without
// the PRs all of them are unique.
func TestSafeMerged(t *testing.T) {
	one := func(p MergedPR) []MergedPR { return []MergedPR{p} }
	other := put("other.txt", "x\n")
	// merged is a layer whose PR was squash-merged, with the same lines changed later.
	merged := func(f *forge) MergedPR {
		f.Helper()
		head := f.layer("work", "base.txt")
		m := f.squash(head, "main")
		f.later()
		return MergedPR{Head: head, MergeCommit: m}
	}
	// restacked is the upper PR of a stack whose lower one, below, was merged first.
	// The user's branch is as it was before the restack. e comes in between.
	restacked := func(f *forge, e edit) (p, below MergedPR) {
		f.Helper()
		low, up := f.stack()
		below = MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
		if e != nil {
			f.upstream(e)
		}
		head := f.restack(low, up)
		p = MergedPR{Head: head, MergeCommit: f.squash(head, "main")}
		f.later()
		return p, below
	}
	conflict := put("upper.txt", lines(map[int]string{5: "theirs\n"}))
	// replaced is a PR whose head was replaced before the merge.
	replaced := func(f *forge, replace func(old string) string) (string, []MergedPR) {
		f.Helper()
		head := replace(f.layer("work", "base.txt"))
		m := f.squash(head, "main")
		f.later()
		return work, one(MergedPR{Head: head, MergeCommit: m})
	}
	// rebased is a PR of its own that was rebased.
	rebased := func(f *forge, e edit) MergedPR {
		f.Helper()
		old := f.layer("work", "base.txt")
		f.upstream(e)
		head := f.restack(old+"~2", old)
		m := f.squash(head, "main")
		f.later()
		return MergedPR{Head: head, MergeCommit: m}
	}
	// amended merges a layer, and then the user amends its last commit.
	amended := func(e edit) func(*forge) (string, []MergedPR) {
		return func(f *forge) (string, []MergedPR) {
			f.Helper()
			head := f.layer("work", "base.txt")
			m := f.squash(head, "main")
			f.later()
			f.amend(e)
			return work, one(MergedPR{Head: head, MergeCommit: m})
		}
	}

	// undone is a stack whose upper PR undoes the lower one's two commits, restacked
	// after the lower one was squash-merged, and merged. The user has the restacked branch.
	undone := func(f *forge) []MergedPR {
		f.Helper()
		low := f.layer("lower", "base.txt")
		f.git("checkout", "--quiet", "-b", "work")
		testutil.Commit(f, f.repo, "base.txt", lines(nil), "Undo both")
		up := testutil.Commit(f, f.repo, "upper.txt", "upper\n", "Upper")
		f.git("push", "--quiet", "origin", "work")
		below := MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
		head := f.restack(low, up)
		p := MergedPR{Head: head, MergeCommit: f.squash(head, "main")}
		f.upstream(put("upper.txt", "later\n"))
		f.git("fetch", "--quiet", "origin", "work")
		f.git("reset", "--quiet", "--hard", "refs/remotes/origin/work")
		return []MergedPR{p, below}
	}

	for _, tc := range []struct {
		name                     string
		build                    func(f *forge) (rev string, prs []MergedPR)
		before, strict, reported Verdict
	}{
		{"squash", func(f *forge) (string, []MergedPR) { return work, one(merged(f)) }, Merged, Merged, Merged},
		{"squash, first commit only", func(f *forge) (string, []MergedPR) { return work + "~1", one(merged(f)) }, Merged, Merged, Merged},
		{"second of two PRs", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			return work, []MergedPR{{Head: missing, MergeCommit: p.MergeCommit}, p}
		}, Merged, Merged, Merged},

		{"restack", func(f *forge) (string, []MergedPR) {
			p, below := restacked(f, nil)
			return work, []MergedPR{p, below}
		}, Merged, Unique, Unique},
		{"restack over other changes", func(f *forge) (string, []MergedPR) {
			p, below := restacked(f, other)
			return work, []MergedPR{below, p}
		}, Merged, Unique, Unique},
		{"restack with a conflict", func(f *forge) (string, []MergedPR) {
			p, below := restacked(f, conflict)
			return work, []MergedPR{p, below}
		}, Merged, Unique, Unique},
		{"restack with a conflict, the restacked branch", func(f *forge) (string, []MergedPR) {
			p, below := restacked(f, conflict)
			f.git("fetch", "--quiet", "origin", "work")
			f.git("reset", "--quiet", "--hard", "refs/remotes/origin/work")
			return work, []MergedPR{p, below}
		}, Merged, Merged, Merged},
		{"undone above the PR below, and done again after the merge", func(f *forge) (string, []MergedPR) {
			line := func(text string) string {
				return testutil.Commit(f, f.repo, "base.txt", lines(map[int]string{5: text}), text)
			}
			f.git("checkout", "--quiet", "-b", "lower")
			low := line("one\n") // the only commit, so its squash has the same patch
			f.git("push", "--quiet", "origin", "lower")
			f.git("checkout", "--quiet", "-b", "work")
			line("le\n")
			up := testutil.Commit(f, f.repo, "upper.txt", "upper\n", "Upper")
			f.git("push", "--quiet", "origin", "work")
			below := MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
			head := f.restack(low, up)
			p := MergedPR{Head: head, MergeCommit: f.squash(head, "main")}
			f.later()
			line("one\n")
			return work, []MergedPR{p, below}
		}, Merged, Unique, Unique},

		// The branch has the merge of the PR below, but not that of its own PR.
		{"restacked branch, and its PR was rebased once more", func(f *forge) (string, []MergedPR) {
			low, up := f.stack()
			below := MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
			first := f.restack(low, up)
			f.git("fetch", "--quiet", "origin", "work")
			f.git("reset", "--quiet", "--hard", "refs/remotes/origin/work")
			f.upstream(other)
			head := f.restack(below.MergeCommit, first)
			p := MergedPR{Head: head, MergeCommit: f.squash(head, "main")}
			f.later()
			return work, []MergedPR{p, below}
		}, Merged, Unique, Unique},
		{"restacked branch that undoes the PR below", func(f *forge) (string, []MergedPR) {
			return work, undone(f)
		}, Merged, Merged, Merged},
		{"two commits undone above the PR below, and done again after the merge", func(f *forge) (string, []MergedPR) {
			prs := undone(f)
			f.git("cherry-pick", "lower~1", "lower")
			return work, prs
		}, Unique, Unique, Unique},
		{"two commits undone by another PR, and done again on top of it", func(f *forge) (string, []MergedPR) {
			low := f.layer("lower", "base.txt")
			first := MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
			f.git("fetch", "--quiet", "origin", "main")
			f.git("checkout", "--quiet", "-b", "work", target)
			f.git("revert", "--no-edit", "HEAD")
			undo := testutil.Commit(f, f.repo, "upper.txt", "upper\n", "Say why")
			f.git("push", "--quiet", "origin", "work")
			second := MergedPR{Head: undo, MergeCommit: f.squash(undo, "main")}
			f.upstream(put("upper.txt", "later\n"))
			f.git("cherry-pick", "lower~1", "lower")
			return work, []MergedPR{first, second}
		}, Unique, Unique, Unique},

		{"rebase", func(f *forge) (string, []MergedPR) { return work, one(rebased(f, other)) }, Merged, Unique, Unique},
		{"rebase, first commit only", func(f *forge) (string, []MergedPR) { return work + "~1", one(rebased(f, other)) }, Merged, Unique, Unique},
		{"rebase with a conflict", func(f *forge) (string, []MergedPR) {
			return work, one(rebased(f, base(map[int]string{5: "theirs\n"})))
		}, Merged, Unique, Unique},

		{"commit force-pushed out of the PR", func(f *forge) (string, []MergedPR) {
			return replaced(f, func(old string) string { return f.replace(old+"~1", nil) })
		}, Unique, Unique, Unique},
		{"commit dropped in a rebase", func(f *forge) (string, []MergedPR) {
			return replaced(f, func(old string) string {
				f.upstream(other)
				return f.restack(old+"~2", old+"~1")
			})
		}, Merged, Unique, Unique},
		{"commit dropped that only undid another", func(f *forge) (string, []MergedPR) {
			f.git("checkout", "--quiet", "-b", "work")
			start := f.git("rev-parse", "HEAD")
			write(f.T, f.repo, "debug.txt", "debug\n")
			f.git("add", "-A")
			testutil.Commit(f, f.repo, "base.txt", lines(map[int]string{5: "one\n"}), "One")
			f.git("rm", "--quiet", "debug.txt")
			f.git("commit", "--quiet", "-m", "Undo")
			f.git("push", "--quiet", "origin", "work")
			old := f.git("rev-parse", "HEAD")
			f.upstream(other)
			head := f.restack(start, old+"~1")
			m := f.squash(head, "main")
			f.later()
			return work, one(MergedPR{Head: head, MergeCommit: m})
		}, Merged, Unique, Unique},
		{"commit amended in the PR", func(f *forge) (string, []MergedPR) {
			return replaced(f, func(old string) string { return f.replace(old+"~1", base(map[int]string{5: "three\n"})) })
		}, Merged, Unique, Unique},
		{"commits squashed in the PR", func(f *forge) (string, []MergedPR) {
			return replaced(f, func(old string) string { return f.replace(old+"~2", base(map[int]string{5: "two\n"})) })
		}, Merged, Unique, Unique},

		{"stack merged at once, upper", func(f *forge) (string, []MergedPR) {
			low, up := f.stack()
			f.squash(low, "main")
			m := f.squash(up, "main")
			f.later()
			return work, one(MergedPR{Head: up, MergeCommit: m})
		}, Merged, Merged, Merged},
		{"stack merged at once, lower", func(f *forge) (string, []MergedPR) {
			low, up := f.stack()
			m := f.squash(low, "main")
			f.squash(up, "main")
			f.later()
			return lower, one(MergedPR{Head: low, MergeCommit: m})
		}, Merged, Merged, Merged},

		{"PR below merged before, and its branch deleted", func(f *forge) (string, []MergedPR) {
			low, up := f.stack()
			below := MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
			f.upstream(other)
			m := f.squash(up, "main") // GitHub changed the base, and not the head
			f.later()
			return work, []MergedPR{below, {Head: up, MergeCommit: m}}
		}, Merged, Merged, Merged},
		{"step branch in the PR of another branch", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			f.git("branch", "step", "work~1")
			return "refs/heads/step", one(p)
		}, Merged, Merged, Merged},

		// The squash is only in the branch below. As long as the repo lacks it, status takes
		// the PR for one that was merged into the default branch.
		{"into the branch below, which isn't merged", func(f *forge) (string, []MergedPR) {
			_, up := f.stack()
			return work, one(MergedPR{Head: up, MergeCommit: f.squash(up, "lower")})
		}, Merged, Unique, Merged},
		{"into the branch below, which was merged then", func(f *forge) (string, []MergedPR) {
			_, up := f.stack()
			m := f.squash(up, "lower")
			below := MergedPR{Head: m, MergeCommit: f.squash(m, "main")}
			f.later()
			return work, []MergedPR{{Head: up, MergeCommit: m}, below}
		}, Merged, Unique, Unique},

		{"commit and its revert after the merge", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			testutil.Commit(f, f.repo, "more.txt", "more\n", "More")
			f.git("revert", "--no-edit", "HEAD")
			return work, one(p)
		}, Unique, Unique, Unique},
		// With one commit, the revert has the patch of the squash of the PR below.
		{"undone above the PR below, and that reverted after the merge", func(f *forge) (string, []MergedPR) {
			low := f.layer("lower", "base.txt")
			f.git("checkout", "--quiet", "-b", "work")
			undo := testutil.Commit(f, f.repo, "base.txt", lines(nil), "Undo both")
			up := testutil.Commit(f, f.repo, "upper.txt", "upper\n", "Upper")
			f.git("push", "--quiet", "origin", "work")
			below := MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
			head := f.restack(low, up)
			p := MergedPR{Head: head, MergeCommit: f.squash(head, "main")}
			f.upstream(put("upper.txt", "later\n"))
			f.git("revert", "--no-edit", undo)
			return work, []MergedPR{p, below}
		}, Merged, Unique, Unique},
		{"undone in the branch below, and done again above a later PR", func(f *forge) (string, []MergedPR) {
			f.git("checkout", "--quiet", "-b", "lower")
			testutil.Commit(f, f.repo, "low.txt", "low\n", "Low")
			f.git("push", "--quiet", "origin", "lower")
			up := f.layer("upper", "base.txt")
			m := f.squash(up, "lower")
			low := testutil.Commit(f, f.dir, "base.txt", lines(nil), "Undo both")
			f.hub("push", "--quiet", "origin", "HEAD:lower")
			below := MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
			f.git("fetch", "--quiet", "origin", "main")
			f.git("checkout", "--quiet", "-b", "work", target)
			head := testutil.Commit(f, f.repo, "upper.txt", "upper\n", "Third")
			f.git("push", "--quiet", "origin", "work")
			third := MergedPR{Head: head, MergeCommit: f.squash(head, "main")}
			f.upstream(put("upper.txt", "later\n"))
			f.git("cherry-pick", "upper~1", "upper")
			return work, []MergedPR{{Head: up, MergeCommit: m}, below, third}
		}, Unique, Unique, Unique},
		{"two commits done again, which a PR that wasn't rebased has too", func(f *forge) (string, []MergedPR) {
			low := f.layer("lower", "base.txt")
			f.git("checkout", "--quiet", "-b", "upper")
			up := testutil.Commit(f, f.repo, "upper.txt", "upper\n", "Upper")
			f.git("push", "--quiet", "origin", "upper")
			below := MergedPR{Head: low, MergeCommit: f.squash(low, "main")}
			f.git("fetch", "--quiet", "origin", "main")
			f.git("checkout", "--quiet", "-b", "work", target)
			f.git("revert", "--no-edit", "HEAD")
			undo := testutil.Commit(f, f.repo, "why.txt", "why\n", "Say why")
			f.git("push", "--quiet", "origin", "work")
			second := MergedPR{Head: undo, MergeCommit: f.squash(undo, "main")}
			third := MergedPR{Head: up, MergeCommit: f.squash(up, "main")}
			f.upstream(put("why.txt", "later\n"))
			f.git("cherry-pick", "lower~1", "lower")
			return work, []MergedPR{below, second, third}
		}, Unique, Unique, Unique},

		{"commit added after the merge", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			testutil.Commit(f, f.repo, "more.txt", "more\n", "More")
			return work, one(p)
		}, Unique, Unique, Unique},
		{"commit added after a restack was merged", func(f *forge) (string, []MergedPR) {
			p, below := restacked(f, nil)
			testutil.Commit(f, f.repo, "more.txt", "more\n", "More")
			return work, []MergedPR{p, below}
		}, Merged, Unique, Unique},
		{"undone in the PR, and done again after the merge", func(f *forge) (string, []MergedPR) {
			f.git("checkout", "--quiet", "-b", "work")
			start := f.git("rev-parse", "HEAD")
			for _, text := range []string{"one\n", "le\n"} {
				testutil.Commit(f, f.repo, "base.txt", lines(map[int]string{5: text}), text)
			}
			old := testutil.Commit(f, f.repo, "kept.txt", "kept\n", "Kept")
			f.git("push", "--quiet", "origin", "work")
			f.upstream(other)
			head := f.restack(start, old)
			m := f.squash(head, "main")
			f.later()
			testutil.Commit(f, f.repo, "base.txt", lines(map[int]string{5: "one\n"}), "Again")
			return work, one(MergedPR{Head: head, MergeCommit: m})
		}, Merged, Unique, Unique},
		{"merge added after the merge", func(f *forge) (string, []MergedPR) {
			head := f.layer("work", "base.txt")
			f.upstream(other)
			f.git("fetch", "--quiet", "origin", "main")
			f.git("merge", "--quiet", "--no-edit", target)
			m := f.squash(head, "main")
			f.later()
			return work, one(MergedPR{Head: head, MergeCommit: m})
		}, Unique, Unique, Unique},

		{"reworded after the merge", amended(base(map[int]string{5: "two\n"})), Unique, Unique, Unique},
		{"same edit elsewhere after the merge", func(f *forge) (string, []MergedPR) {
			block := func(text string) string { return "a\nb\nc\n" + text + "\nd\ne\nf\n" }
			f.git("checkout", "--quiet", "-b", "work")
			testutil.Commit(f, f.repo, "blocks.txt", block("old")+block("old"), "Blocks")
			head := testutil.Commit(f, f.repo, "blocks.txt", block("new")+block("old"), "First")
			f.git("push", "--quiet", "origin", "work")
			m := f.squash(head, "main")
			f.upstream(put("blocks.txt", "later\n"))
			f.amend(put("blocks.txt", block("old")+block("new")))
			return work, one(MergedPR{Head: head, MergeCommit: m})
		}, Unique, Unique, Unique},

		{"same edit elsewhere after a rebase over changes to the file", func(f *forge) (string, []MergedPR) {
			block := func(text string) string { return "a\nb\nc\n" + text + "\nd\ne\nf\n" }
			f.upstream(put("blocks.txt", block("old")+block("old")))
			f.git("fetch", "--quiet", "origin", "main")
			f.git("checkout", "--quiet", "-b", "work", target)
			old := testutil.Commit(f, f.repo, "blocks.txt", block("new")+block("old"), "First")
			f.git("push", "--quiet", "origin", "work")
			f.upstream(put("blocks.txt", block("old")+block("old")+"more\nand\nmore\nand\nmore\n"))
			head := f.restack(old+"~1", old)
			m := f.squash(head, "main")
			f.upstream(put("blocks.txt", "later\n"))
			f.amend(put("blocks.txt", block("old")+block("new")))
			return work, one(MergedPR{Head: head, MergeCommit: m})
		}, Merged, Unique, Unique},

		{"reused branch name", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			f.git("fetch", "--quiet", "origin", "main")
			f.git("checkout", "--quiet", "--detach", target)
			f.git("branch", "--quiet", "-D", "work")
			f.git("push", "--quiet", "origin", ":work")
			f.layer("work", "new.txt")
			return work, one(p)
		}, Unique, Unique, Unique},
		{"reused branch name, and the old head is missing", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			p.Head = missing
			f.git("fetch", "--quiet", "origin", "main")
			f.git("checkout", "--quiet", "--detach", target)
			f.git("branch", "--quiet", "-D", "work")
			f.git("push", "--quiet", "origin", ":work")
			f.layer("work", "new.txt")
			return work, one(p)
		}, Unique, Unique, Unique},
		{"default branch reset", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			f.git("fetch", "--quiet", "origin", "main")
			f.hub("push", "--quiet", "--force", "origin", p.MergeCommit+"~1:main")
			f.git("fetch", "--quiet", "origin", "main")
			return work, one(p)
		}, Unique, Unique, Unique},
		{"default branch reset before a fetch", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			f.hub("push", "--quiet", "--force", "origin", p.MergeCommit+"~1:main")
			return work, one(p)
		}, Merged, Unique, Merged},

		{"head missing", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			p.Head = missing
			return work, one(p)
		}, Merged, Unique, Merged},
		{"merge commit missing", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			p.MergeCommit = missing
			return work, one(p)
		}, Merged, Unique, Merged},
		{"no merge commit", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			p.MergeCommit = ""
			return work, one(p)
		}, Unique, Unique, Unique},
		{"names instead of commit IDs", func(f *forge) (string, []MergedPR) {
			p := merged(f)
			return work, []MergedPR{
				{Head: work, MergeCommit: p.MergeCommit},
				{Head: p.Head, MergeCommit: target},
			}
		}, Unique, Unique, Unique},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newForge(t)
			rev, prs := tc.build(f)
			check := func(when string, prs PRs, want Verdict) {
				t.Helper()
				if got, err := Safe(ctx, f.repo, rev, "", target, nil, prs); err != nil || got != want {
					t.Errorf("%s: Safe = %s, %v; want %s", when, got, err, want)
				}
			}
			strict := func(context.Context) ([]MergedPR, error) { return prs, nil }
			check("before the fetch, without PRs", nil, Unique)
			check("before the fetch, strict", strict, Unique)
			check("before the fetch, reported", Reported(prs), tc.before)
			f.fetch(prs)
			check("without PRs", nil, Unique)
			check("strict", strict, tc.strict)
			check("reported", Reported(prs), tc.reported)
			if t.Failed() {
				t.Logf("%+v\n%s", prs, f.git("log", "--graph", "--oneline", "--all"))
			}
		})
	}
}

// TestSafeMergedLast has the rules that come first: they don't ask for PRs.
func TestSafeMergedLast(t *testing.T) {
	f := newForge(t)
	head := f.layer("work", "base.txt")
	asked := 0
	prs := func(context.Context) ([]MergedPR, error) { asked++; return nil, nil }
	check := func(rev, pushed string, landings []Record, want Verdict, wantAsked int) {
		t.Helper()
		asked = 0
		if got, err := Safe(ctx, f.repo, rev, pushed, target, landings, prs); err != nil || got != want || asked != wantAsked {
			t.Errorf("Safe(%s) = %s, %v, asked %d times; want %s, asked %d times", rev, got, err, asked, want, wantAsked)
		}
	}
	check("refs/heads/main", "", nil, Landed, 0)
	check(work, "refs/remotes/origin/work", nil, Pushed, 0)
	check(work, "", nil, Unique, 1)
	m := f.squash(head, "main")
	f.fetch(nil)
	check(work, "", nil, Contained, 0)
	f.later()
	f.fetch(nil)
	check(work, "", []Record{{Repo: "app", SHA: m, Approved: head}}, Landed, 0)

	failed := errors.New("failed")
	if got, err := Safe(ctx, f.repo, work, "", target, nil, func(context.Context) ([]MergedPR, error) {
		return []MergedPR{{Head: head, MergeCommit: m}}, failed
	}); got != Unique || !errors.Is(err, failed) {
		t.Errorf("failed check: %s, %v", got, err)
	}
}

func TestReportedCopies(t *testing.T) {
	prs := []MergedPR{{Number: 1}}
	got, err := Reported(prs)(ctx)
	if err != nil || len(got) != 1 || !got[0].reported || prs[0].reported {
		t.Errorf("got %+v, %v from %+v", got, err, prs)
	}
}
