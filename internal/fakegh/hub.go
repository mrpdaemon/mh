package fakegh

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/fsx"
)

// TB is the part of testing.TB that a Hub needs. The package is part of mh, which
// shouldn't link testing.
type TB interface {
	Helper()
	Fatalf(format string, args ...any)
}

// Hub is GitHub for a test: it opens and changes the PRs that the fake gh reports.
// Repos are bare ones on disk, and the last two segments of their path are owner and
// name. The PRs, issues and stacks of all repos are numbered together. Every method fails the
// test if it can't do its work. A Hub isn't for use by several goroutines at once.
type Hub struct {
	tb  TB
	dir string
}

// NewHub returns the Hub of the state folder dir, which must exist.
func NewHub(tb TB, dir string) *Hub { return &Hub{tb: tb, dir: dir} }

// Open opens a PR of the user's own for a branch of the bare repo at origin, and returns its
// number. Its title is the subject of the last commit.
func (h *Hub) Open(origin, branch, base string) int {
	h.tb.Helper()
	return h.open(&PR{Origin: origin, Branch: branch, Base: base}, origin)
}

// OpenFork is Open for a branch of fork, another bare repo that shares history with the one
// at origin, such as from testutil.Fork. As on GitHub, the PR's commits are in origin only
// at refs/pull/<n>/head. The author is the fork's owner.
func (h *Hub) OpenFork(origin, fork, branch, base string) int {
	h.tb.Helper()
	owner, _, _ := strings.Cut(slug(fork), "/")
	return h.open(&PR{Origin: origin, Fork: true, ForkOrigin: fork, Author: owner, Branch: branch, Base: base}, fork)
}

// open opens a PR for a branch of the bare repo from.
func (h *Hub) open(pr *PR, from string) int {
	h.tb.Helper()
	h.git(pr.Origin, "rev-parse", "--verify", "refs/heads/"+pr.Base)
	pr.Repo, pr.State, pr.Mergeable = slug(pr.Origin), "OPEN", "MERGEABLE"
	pr.Title = h.git(from, "log", "-1", "--format=%s", "refs/heads/"+pr.Branch, "--")
	h.update(func(s *state) {
		s.Last++
		pr.Number = s.Last
		if !pr.Fork {
			pr.Author = s.login()
		}
		h.setHead(pr, h.git(from, "rev-parse", "--verify", "refs/heads/"+pr.Branch))
		s.PRs = append(s.PRs, pr)
	})
	return pr.Number
}

// OpenIssue opens an issue in the repo at origin and returns its number.
func (h *Hub) OpenIssue(origin string) (number int) {
	h.tb.Helper()
	h.update(func(s *state) {
		s.Last++
		number = s.Last
		s.Issues = append(s.Issues, Issue{Number: number, Repo: slug(origin)})
	})
	return number
}

// Push force-pushes HEAD of the checkout dir to a branch of its origin, and moves the
// head of the branch's open PRs, also of those from a fork if that's the origin. A push
// without a Hub leaves the PRs as they were.
//
// GitHub has the committer date of a PR's head, in whole seconds, and none of the push. So
// that tests needn't wait between a comment and a push that answers it, a new head that
// isn't later than the PR's last review or comment gets a date one second after that. For a
// commit that was made before a comment and pushed after it, set HeadAt with Edit.
func (h *Hub) Push(dir, branch string) {
	h.tb.Helper()
	h.git(dir, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+branch)
	repo := slug(h.git(dir, "remote", "get-url", "origin"))
	h.update(func(s *state) {
		for _, pr := range s.PRs {
			from := pr.Repo
			if pr.Fork {
				from = slug(pr.ForkOrigin)
			}
			if from == repo && pr.Branch == branch && pr.State == "OPEN" {
				h.setHead(pr, h.git(dir, "rev-parse", "HEAD"))
			}
		}
	})
}

// setHead moves a PR to a commit that its origin, or the fork that it's from, has.
func (h *Hub) setHead(pr *PR, head string) {
	h.tb.Helper()
	if pr.ForkOrigin != "" {
		h.git(pr.Origin, "-c", "maintenance.auto=false", "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", pr.ForkOrigin, "refs/heads/"+pr.Branch)
	}
	if pr.Head != head {
		date := h.git(pr.Origin, "show", "--no-patch", "--format=%cI", head)
		at, err := time.Parse(time.RFC3339, date)
		if err != nil {
			h.tb.Fatalf("fakegh: %s: %v", head, err)
		}
		at = pr.afterRemarks(at.UTC())
		pr.HeadAt = &at
	}
	pr.Head = head
	h.git(pr.Origin, "update-ref", "refs/pull/"+strconv.Itoa(pr.Number)+"/head", head)
}

// Stack puts open PRs into a new stack, the bottom one first, and returns its number.
func (h *Hub) Stack(numbers ...int) int {
	h.tb.Helper()
	stack := 0
	h.update(func(s *state) {
		s.Last++
		stack = s.Last
		for i, n := range numbers {
			pr := h.find(s, n)
			pr.Stack, pr.Position = stack, i+1
		}
	})
	return stack
}

// SetVersion sets gh's version, such as 2.102.0. Only --version depends on it.
func (h *Hub) SetVersion(version string) {
	h.tb.Helper()
	h.update(func(s *state) { s.Version = version })
}

// SetExtensions sets gh's installed extensions, each a repo such as github/gh-stack, or
// only its name, such as gh-stack, for one from a local folder.
func (h *Hub) SetExtensions(repos ...string) {
	h.tb.Helper()
	h.update(func(s *state) { s.Extensions = repos })
}

// SetReview sets a PR's reviewDecision: REVIEW_REQUIRED, APPROVED, CHANGES_REQUESTED,
// or "" for null.
func (h *Hub) SetReview(number int, decision string) {
	h.tb.Helper()
	h.oneOf(decision, "", "REVIEW_REQUIRED", "APPROVED", "CHANGES_REQUESTED")
	h.Edit(number, func(pr *PR) { pr.Review = decision })
}

// SetChecks sets the state of a PR's statusCheckRollup: EXPECTED, PENDING, SUCCESS,
// FAILURE, ERROR, or "" for no checks.
func (h *Hub) SetChecks(number int, state string) {
	h.tb.Helper()
	h.oneOf(state, "", "EXPECTED", "PENDING", "SUCCESS", "FAILURE", "ERROR")
	h.Edit(number, func(pr *PR) { pr.Checks = state })
}

// Close closes an open PR without merging it.
func (h *Hub) Close(number int) {
	h.tb.Helper()
	h.Edit(number, func(pr *PR) {
		if pr.State != "OPEN" {
			h.tb.Fatalf("fakegh: PR #%d is %s", number, pr.State)
		}
		pr.State, pr.Mergeable = "CLOSED", "UNKNOWN"
	})
}

// Edit changes whatever has no method of its own, such as Draft or Mergeable.
func (h *Hub) Edit(number int, change func(*PR)) {
	h.tb.Helper()
	h.update(func(s *state) { change(h.find(s, number)) })
}

// Requests returns what gh was asked so far, failed requests included.
func (h *Hub) Requests() []Request {
	h.tb.Helper()
	b, err := os.ReadFile(filepath.Join(h.dir, requestFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.tb.Fatalf("fakegh: %v", err)
	}
	var requests []Request
	for line := range bytes.Lines(b) {
		var r Request
		if err := json.Unmarshal(line, &r); err != nil {
			h.tb.Fatalf("fakegh: %s: %v", requestFile, err)
		}
		requests = append(requests, r)
	}
	return requests
}

// Offline makes requests fail as they do without a network, until Online.
func (h *Hub) Offline() { h.tb.Helper(); h.fail(offline) }

// LoggedOut makes gh behave as it does without a login, until Online.
func (h *Hub) LoggedOut() { h.tb.Helper(); h.fail(loggedOut) }

// Hang makes requests take longer than mh waits, until Online.
func (h *Hub) Hang() { h.tb.Helper(); h.fail(hang) }

// Online ends Offline, LoggedOut and Hang.
func (h *Hub) Online() { h.tb.Helper(); h.fail("") }

func (h *Hub) fail(how string) {
	h.tb.Helper()
	h.update(func(s *state) { s.Failure = how })
}

// Hide makes GitHub deny that the repo at origin exists, as it does without access to it.
func (h *Hub) Hide(origin string) {
	h.tb.Helper()
	h.update(func(s *state) { s.Hidden = append(s.Hidden, slug(origin)) })
}

// Unhide ends Hide.
func (h *Hub) Unhide(origin string) {
	h.tb.Helper()
	h.update(func(s *state) {
		s.Hidden = slices.DeleteFunc(s.Hidden, func(hidden string) bool { return hidden == slug(origin) })
	})
}

// SetPrivate makes the repo at origin a private one.
func (h *Hub) SetPrivate(origin string) {
	h.tb.Helper()
	h.update(func(s *state) { s.Private = append(s.Private, slug(origin)) })
}

// Forget drops a commit that a force-push has replaced from the repo at origin, which GitHub
// can do at any time. Fetching it by its ID then fails as it does on GitHub.
func (h *Hub) Forget(origin, commit string) {
	h.tb.Helper()
	if refs := h.git(origin, "for-each-ref", "--contains", commit); refs != "" {
		h.tb.Fatalf("fakegh: %s still has %s:\n%s", origin, commit, refs)
	}
	h.git(origin, "gc", "--quiet", "--prune=now")
}

// NoStacks makes GitHub refuse the fields for stacks.
func (h *Hub) NoStacks() {
	h.tb.Helper()
	h.update(func(s *state) { s.NoStacks = true })
}

// DeleteBranches turns on GitHub's automatic deletion of head branches after a merge.
func (h *Hub) DeleteBranches() {
	h.tb.Helper()
	h.update(func(s *state) { s.Delete = true })
}

func (h *Hub) update(change func(*state)) {
	h.tb.Helper()
	s, err := readState(h.dir)
	if err != nil {
		h.tb.Fatalf("fakegh: %v", err)
	}
	change(s)
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		h.tb.Fatalf("fakegh: %v", err)
	}
	if err := fsx.WriteFileNoSync(filepath.Join(h.dir, stateFile), b, 0o644); err != nil {
		h.tb.Fatalf("fakegh: %v", err)
	}
}

func (h *Hub) find(s *state, number int) *PR {
	h.tb.Helper()
	pr := s.pr(number)
	if pr == nil {
		h.tb.Fatalf("fakegh: there's no PR #%d", number)
	}
	return pr
}

func (h *Hub) oneOf(value string, allowed ...string) {
	h.tb.Helper()
	if !slices.Contains(allowed, value) {
		h.tb.Fatalf("fakegh: %q is none of %q", value, allowed)
	}
}

func (h *Hub) git(dir string, args ...string) string {
	h.tb.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		h.tb.Fatalf("fakegh: git -C %s %s: %v\n%s", dir, strings.Join(args, " "), err, &stderr)
	}
	return strings.TrimSpace(string(out))
}
