package github

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestDetails(t *testing.T) {
	hub, origin, _ := fixture(t)
	fork := testutil.Fork(t, origin, "octocat")
	clone := testutil.Clone(t, fork)
	head := testutil.Commit(t, clone, "f.txt", "1\n", "Add f")
	hub.Push(clone, "feature")
	n := hub.OpenFork(origin, fork, "feature", "main")
	hub.Edit(n, func(pr *fakegh.PR) { pr.Draft, pr.Body = true, "Why: **because**\n" })
	hub.RequestReview(n, "", "hubot", fakegh.DefaultLogin)
	lib := testutil.OriginFor(t, "acme", "lib")
	hub.SetPrivate(lib)
	own := hub.Open(lib, "main", "main")
	hub.RequestReview(own, "", "hubot")
	hub.Close(own)
	issue := hub.OpenIssue(origin)
	hub.Hide(testutil.OriginFor(t, "acme", "secret"))

	libSlug, secret := Slug{Owner: "acme", Name: "lib"}, Slug{Owner: "acme", Name: "secret"}
	shouted := PRRef{Slug{Owner: "ACME", Name: "App"}, n}
	a, err := Details(t.Context(), Run, []PRRef{{app, n}, {libSlug, own}, {app, issue}, {app, 99}, {secret, 1}, {app, own}, shouted, {app, 1 << 40}, {app, n}})
	if err != nil {
		t.Fatal(err)
	}
	if len(hub.Requests()) != 1 || a.Login != fakegh.DefaultLogin || a.AsOf.IsZero() {
		t.Errorf("%d requests, login %q, as of %s", len(hub.Requests()), a.Login, a.AsOf)
	}
	want := PRDetails{
		PRRef: PRRef{app, n}, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", n), Title: "Add f", Description: "Why: **because**\n",
		Author: "octocat", State: Open, Draft: true, Fork: true, Head: head, Branch: "feature", Base: "main", Public: true, Requested: true,
	}
	wantOwn := PRDetails{
		PRRef: PRRef{libSlug, own}, URL: fmt.Sprintf("https://github.com/acme/lib/pull/%d", own), Title: "Add file.txt",
		Author: fakegh.DefaultLogin, Own: true, State: Closed, Head: testutil.Git(t, lib, "rev-parse", "main"), Branch: "main", Base: "main",
	}
	if prs := map[PRRef]PRDetails{{app, n}: want, shouted: want, {libSlug, own}: wantOwn}; !reflect.DeepEqual(a.PRs, prs) {
		t.Errorf("PRs:\n got %+v\nwant %+v", a.PRs, prs)
	}
	if issues := map[PRRef]string{{app, issue}: fmt.Sprintf("https://github.com/acme/app/issues/%d", issue)}; !reflect.DeepEqual(a.Issues, issues) {
		t.Errorf("issues: %v", a.Issues)
	}
	if missing := []PRRef{{app, 1 << 40}, {app, 99}, {app, own}}; !slices.Equal(a.Missing, missing) {
		t.Errorf("missing: %v, want %v", a.Missing, missing)
	}
	if !slices.Equal(a.Unseen, []Slug{secret}) {
		t.Errorf("unseen: %v", a.Unseen)
	}

	hub.Submit(n, fakegh.DefaultLogin, "COMMENTED", "Looks fine")
	if a, err := Details(t.Context(), Run, []PRRef{{app, n}}); err != nil || a.PRs[PRRef{app, n}].Requested {
		t.Errorf("after the review: %+v, %v", a.PRs, err)
	}
}

// GitHub's answers have none of the user's requests, since none has been seen yet.
func TestRequested(t *testing.T) {
	const others = `{"requestedReviewer":null},null,{"requestedReviewer":{}},{"requestedReviewer":{"isViewer":false}}`
	for in, want := range map[string]bool{
		`{"viewerLatestReviewRequest":null,"reviewRequests":{"nodes":[]}}`:                                                       false,
		`{"viewerLatestReviewRequest":null,"reviewRequests":{"nodes":[` + others + `]}}`:                                         false,
		`{"viewerLatestReviewRequest":null,"reviewRequests":{"nodes":[` + others + `,{"requestedReviewer":{"isViewer":true}}]}}`: true,
		`{"viewerLatestReviewRequest":{"id":"x"},"reviewRequests":{"nodes":[` + others + `]}}`:                                   true,
	} {
		var n detailsNode
		if err := json.Unmarshal([]byte(in), &n); err != nil {
			t.Fatal(err)
		}
		if got := n.requested(); got != want {
			t.Errorf("%s: %v", in, got)
		}
	}
}

func TestDetailsErrors(t *testing.T) {
	const viewer = `"viewer":{"login":"dev"}`
	repo := func(visibility, pr string) string {
		return `{"data":{` + viewer + `,"r0":{"nameWithOwner":"acme/app","visibility":"` + visibility + `","p0":` + pr + `}}}`
	}
	const pr = `{"__typename":"PullRequest","number":1,"state":"OPEN","author":null}`
	for _, tc := range []struct{ name, out, want string }{
		{"null without an error", repo("PUBLIC", "null"), "nothing about acme/app#1"},
		{"no PR", `{"data":{` + viewer + `,"r0":{"nameWithOwner":"acme/app","visibility":"PUBLIC"}}}`, "reading p0 of r0"},
		{"no repo", `{"data":{` + viewer + `,"r0":null}}`, "reading nameWithOwner of r0"},
		{"no login", `{"data":{"r0":{}}}`, "reading login of viewer"},
		{"an unknown state", repo("PUBLIC", strings.Replace(pr, "OPEN", "PARKED", 1)), `unknown state "PARKED" for PR #1`},
		{"rate limit", `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`, "it failed"},
	} {
		if _, err := Details(t.Context(), (&answers{t: t, out: []string{tc.out}}).run, []PRRef{{app, 1}}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	for visibility, public := range map[string]bool{"PUBLIC": true, "PRIVATE": false, "INTERNAL": false} {
		a, err := Details(t.Context(), (&answers{t: t, out: []string{repo(visibility, pr)}}).run, []PRRef{{app, 1}})
		if got := a.PRs[PRRef{app, 1}]; err != nil || got.Public != public || got.Author != "ghost" {
			t.Errorf("%s: %+v, %v", visibility, got, err)
		}
	}
	gh := &answers{t: t}
	if a, err := Details(t.Context(), gh.run, []PRRef{{app, 0}}); err != nil || len(a.Missing) != 1 {
		t.Errorf("only an impossible number: %+v, %v", a, err)
	}
}

func TestSearch(t *testing.T) {
	hub, origin, _ := fixture(t)
	if found, leftOut, err := Search(t.Context(), Run); err != nil || found == nil || leftOut != 0 || len(found) != 0 {
		t.Errorf("nothing requested: %v, %v", found, err)
	}
	hub.SetLogin("octocat") // for PRs by somebody else
	lib, secret := testutil.OriginFor(t, "acme", "lib"), testutil.OriginFor(t, "acme", "secret")
	first, closed, other, hidden := hub.Open(origin, "main", "main"), hub.Open(origin, "main", "main"), hub.Open(origin, "main", "main"), hub.Open(secret, "main", "main")
	last := hub.Open(lib, "main", "main")
	hub.SetLogin(fakegh.DefaultLogin)
	for _, n := range []int{first, closed, hidden, last} {
		hub.RequestReview(n, fakegh.DefaultLogin)
	}
	hub.RequestReview(other, "hubot", "")
	hub.Close(closed)
	hub.Hide(secret)
	hub.Edit(last, func(pr *fakegh.PR) { pr.Draft, pr.Author = true, "" })
	want := []Found{
		{PRRef: PRRef{Slug{Owner: "acme", Name: "lib"}, last}, URL: fmt.Sprintf("https://github.com/acme/lib/pull/%d", last), Title: "Add file.txt", Author: "ghost", Draft: true},
		{PRRef: PRRef{app, first}, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", first), Title: "Add file.txt", Author: "octocat"},
	}
	if found, leftOut, err := Search(t.Context(), Run); err != nil || leftOut != 0 || !reflect.DeepEqual(found, want) {
		t.Errorf(" got %+v, %v\nwant %+v", found, err, want)
	}

	page := func(n int, next string) string {
		return fmt.Sprintf(`{"data":{"search":{"pageInfo":{"hasNextPage":%v,"endCursor":"c%d"},"nodes":[{"number":%d,"repository":{"nameWithOwner":"acme/app"}}]}}}`, next != "", n, n)
	}
	gh := &answers{t: t, out: []string{page(1, "more"), page(2, "")}}
	found, _, err := Search(t.Context(), gh.run)
	if err != nil || len(found) != 2 || found[1].Number != 2 {
		t.Errorf("two pages: %+v, %v", found, err)
	}
	if q := gh.requests[1]; !strings.Contains(q.Query, "after: $v1") || q.Variables["v1"] != "c1" {
		t.Errorf("the second request: %+v", q)
	}
	for out, want := range map[string]string{
		`{"data":{"search":null}}`: "no search results",
		page(1, "more"):            "doesn't say where the next one starts",
		`{"data":{"search":{"nodes":[{"number":1,"repository":{"nameWithOwner":"app"}}]}}}`: `names a repo "app"`,
	} {
		if _, _, err := Search(t.Context(), (&answers{t: t, out: []string{out, out}}).run); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", out, err, want)
		}
	}

	// An organization that gh's token may not see, and a repo that's gone.
	refused := func(errs string) string {
		return `{"data":{"search":{"pageInfo":{"hasNextPage":false,"endCursor":"c"},"nodes":[null,{"number":1,"repository":{"nameWithOwner":"acme/app"}},null]}},"errors":[` + errs + `]}`
	}
	const saml = `{"type":"FORBIDDEN","path":["search","nodes",0],"message":"SAML"},{"type":"NOT_FOUND","path":["search","nodes",2,"repository"],"message":"gone"}`
	found, leftOut, err := Search(t.Context(), (&answers{t: t, out: []string{refused(saml)}}).run)
	if err != nil || leftOut != 2 || len(found) != 1 || found[0].Number != 1 {
		t.Errorf("with results that gh can't see: %+v, %d left out, %v", found, leftOut, err)
	}
	for _, other := range []string{`{"type":"RATE_LIMITED","message":"no"}`, `{"type":"SERVICE","path":["search","nodes",0],"message":"no"}`, `{"type":"FORBIDDEN","path":["viewer","name"],"message":"no"}`} {
		if _, _, err := Search(t.Context(), (&answers{t: t, out: []string{refused(saml + "," + other)}}).run); err == nil {
			t.Errorf("no error for %s", other)
		}
	}
}
