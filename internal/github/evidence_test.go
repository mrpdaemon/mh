package github

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// evidenceFixture is the branches low and up, on top of it, each with a PR, and user, a
// clone that lacks both.
type evidenceFixture struct {
	*testing.T
	hub                 *fakegh.Hub
	origin, clone, user string
	low, up             int
	warnings            []string
}

func newEvidence(t *testing.T) *evidenceFixture {
	t.Helper()
	f := &evidenceFixture{T: t}
	f.hub, f.origin, f.clone = fixture(t)
	f.user = testutil.Clone(t, f.origin)
	for _, b := range []string{"low", "up"} {
		testutil.Git(t, f.clone, "switch", "--quiet", "-c", b)
		testutil.Commit(t, f.clone, b+".txt", b+"\n", "Add "+b)
		f.hub.Push(f.clone, b)
	}
	f.low, f.up = f.hub.Open(f.origin, "low", "main"), f.hub.Open(f.origin, "up", "low")
	return f
}

func (f *evidenceFixture) offer(branches ...string) Offer {
	return Offer{Main: f.user, Branches: branches, Warn: func(w string) { f.warnings = append(f.warnings, w) }}
}

// want calls prs, and checks the numbers on offer, how many requests that took, and the warnings.
func (f *evidenceFixture) want(prs landing.PRs, requests int, warning string, numbers ...int) []landing.MergedPR {
	f.Helper()
	before := len(f.hub.Requests())
	f.warnings = nil
	offered, err := prs(f.Context())
	var got []int
	for _, pr := range offered {
		got = append(got, pr.Number)
	}
	if err != nil || !slices.Equal(got, numbers) {
		f.Errorf("on offer: %v, %v; want %v", got, err, numbers)
	}
	if n := len(f.hub.Requests()) - before; n != requests {
		f.Errorf("%d requests, want %d", n, requests)
	}
	if w := strings.Join(f.warnings, "\n"); (warning == "") != (w == "") || !strings.Contains(w, warning) || len(f.warnings) > 1 {
		f.Errorf("warnings %q, want %q", f.warnings, warning)
	}
	return offered
}

func TestEvidence(t *testing.T) {
	f := newEvidence(t)
	f.want(Evidence(Run, f.offer("low", "up", "never-pushed")), 1, "") // neither is merged
	refs := testutil.Git(t, f.user, "for-each-ref")
	commits := f.hub.MergeStack(f.low, f.up)
	fork := f.hub.Open(f.origin, "low", "main")
	f.hub.Edit(fork, func(pr *fakegh.PR) { pr.Fork, pr.State = true, "MERGED" })

	prs := Evidence(Run, f.offer("low", "up", "never-pushed"))
	got := f.want(prs, 1, "", f.low, f.up)
	f.want(prs, 0, "", f.low, f.up) // the same answer again
	for i, b := range []string{"low", "up"} {
		if head := testutil.Git(t, f.clone, "rev-parse", b); got[i].Head != head || got[i].MergeCommit != commits[i] {
			t.Errorf("%s: %+v", b, got[i])
		} else if err := exec.Command("git", "-C", f.user, "cat-file", "-e", head).Run(); err != nil {
			t.Errorf("the head of %s wasn't fetched", b)
		}
	}
	if now := testutil.Git(t, f.user, "for-each-ref"); now != refs {
		t.Errorf("fetching wrote refs:\n%s\nbefore:\n%s", now, refs)
	}

	a, err := Lookup(t.Context(), Run, []Ref{{app, "low"}, {app, "up"}})
	if err != nil {
		t.Fatal(err)
	}
	f.want(EvidenceFrom(f.offer("up", "other"), a), 0, "", f.up)
	f.want(EvidenceFrom(f.offer("up", "low", "up"), a), 0, "", f.up, f.low)
}

func TestEvidenceWarns(t *testing.T) {
	f := newEvidence(t)
	f.hub.SquashMerge(f.low)
	f.hub.LoggedOut()
	f.want(Evidence(Run, f.offer("low")), 1, "pull requests: gh isn't logged in; checking without them")
	f.hub.Online()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.warnings = nil
	prs := Evidence(Run, f.offer("low"))
	if got, err := prs(ctx); got != nil || !errors.Is(err, context.Canceled) || len(f.warnings) > 0 {
		t.Errorf("canceled: %v, %v, warnings %q", got, err, f.warnings)
	}

	testutil.Git(t, f.origin, "update-ref", "-d", "refs/pull/1/head")
	f.want(prs, 1, "pull request #1: fetch failed: ", f.low) // landing.Safe doesn't count it
	testutil.Git(t, f.origin, "update-ref", "refs/pull/1/head", "main~1")
	f.want(Evidence(Run, f.offer("low")), 1, "pull request #1: GitHub gave another head than the one it named; checking without it", f.low)

	if err := FetchHead(t.Context(), f.user, f.low, "main"); err == nil || err.Error() != `GitHub named "main" as its head` {
		t.Errorf("a head that isn't a commit ID: %v", err)
	}

	f.hub.Hide(f.origin)
	f.want(Evidence(Run, f.offer("low")), 1, "pull requests: gh can't see acme/app; checking without them")
	testutil.Git(t, f.user, "remote", "set-url", "origin", "app")
	f.want(Evidence(Run, f.offer("low")), 0, "pull requests: the URL of its origin doesn't name a repo on GitHub; checking without them")
}
