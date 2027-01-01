package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

var app = Slug{"acme", "app"}

func TestParseRemote(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/acme/app.git":        "acme/app",
		"https://github.com/acme/app":            "acme/app",
		"https://github.com/acme/app/":           "acme/app",
		"https://user@example.com:8443/acme/app": "acme/app",
		"ssh://git@github.com:22/acme/app.git":   "acme/app",
		"git@github.com:acme/app.git":            "acme/app",
		"work-alias:acme/app":                    "acme/app",
		"git@github.com:/acme/app.git":           "acme/app",
		"file:///srv/git/acme/app.git":           "acme/app",
		"/tmp/x/acme/app.git":                    "acme/app",
		"../acme/app.with.dots.git":              "acme/app.with.dots",
		"https://github.com/app":                 "",
		"git@github.com:app.git":                 "",
		"../app":                                 "",
		"/app.git":                               "",
		"/acme/.git":                             "",
		"https://bad host/%zz":                   "",
		"":                                       "",
	} {
		s, ok := ParseRemote(remote)
		if ok != (want != "") || ok && s.String() != want {
			t.Errorf("ParseRemote(%q) = %v, %v; want %q", remote, s, ok, want)
		}
	}
}

// answers is a Runner that gives one answer after the other. It fails as gh does on an
// answer with errors, and records the requests.
type answers struct {
	t        *testing.T
	out      []string
	requests []fakegh.Request
}

func (a *answers) run(_ context.Context, args []string, stdin []byte) ([]byte, error) {
	a.t.Helper()
	if got := strings.Join(args, " "); got != "api graphql --input -" {
		a.t.Errorf("gh was run with %q", got)
	}
	var r fakegh.Request
	if err := json.Unmarshal(stdin, &r); err != nil {
		a.t.Fatal(err)
	}
	a.requests = append(a.requests, r)
	if len(a.out) == 0 {
		a.t.Fatal("one request too many")
	}
	out := a.out[0]
	a.out = a.out[1:]
	if strings.Contains(out, `"errors"`) {
		return []byte(out), &Error{Args: args, Stderr: "gh: it failed", ExitCode: 1}
	}
	return []byte(out), nil
}

func refs(branches ...string) (refs []Ref) {
	for _, b := range branches {
		refs = append(refs, Ref{app, b})
	}
	return refs
}

func TestLookupAnswer(t *testing.T) {
	b, err := os.ReadFile("testdata/branches.json")
	if err != nil {
		t.Fatal(err)
	}
	asked := refs("bottom", "top", "whole", "upper", "again", "none")
	a, err := Lookup(t.Context(), (&answers{t: t, out: []string{string(b)}}).run, asked)
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(a.AsOf); age < 0 || age > time.Minute || len(a.Unseen) != 0 {
		t.Errorf("as of %s, unseen %v", a.AsOf, a.Unseen)
	}
	id := func(c string) string { return strings.Repeat(c, 40) }
	at := func(hour, minute, sec int) *time.Time {
		at := time.Date(2026, 1, 2, hour, minute, sec, 0, time.UTC)
		return &at
	}
	pr := func(n int, title string, pr PR) PR {
		pr.Number, pr.Title, pr.URL, pr.AsOf = n, title, fmt.Sprintf("https://github.com/acme/app/pull/%d", n), a.AsOf
		pr.Review, pr.Checks = ReviewNone, ChecksNone
		pr.Remarks, pr.NewReviews = []Remark{}, []Remark{}
		return pr
	}
	want := map[Ref][]PR{
		asked[0]: {pr(1, "Bottom", PR{Branch: "bottom", State: Merged, Base: "main", Head: id("a"), Stack: &Stack{3, 1, 2},
			MergeCommit: id("1"), MergedAt: at(3, 4, 5)})},
		asked[1]: {pr(2, "Top", PR{Branch: "top", State: Open, Draft: true, Base: "main", Head: id("c"), Stack: &Stack{3, 2, 2}})},
		asked[2]: {pr(5, "Whole stack", PR{Branch: "whole", State: Merged, Base: "whole-bottom", Head: id("d"), Stack: &Stack{6, 2, 2},
			MergeCommit: id("2"), MergedAt: at(4, 0, 0)})},
		asked[3]: {pr(8, "Into the branch below", PR{Branch: "upper", State: Merged, Base: "lower", Head: id("e"),
			MergeCommit: id("3"), MergedAt: at(5, 0, 0)})},
		asked[4]: {
			pr(11, "Given up", PR{Branch: "again", State: Closed, Base: "main", Head: id("8")}),
			pr(10, "Still open", PR{Branch: "again", State: Open, Base: "main", Head: id("7"), Conflicts: true}),
		},
	}
	for ref, prs := range want {
		if !reflect.DeepEqual(a.PRs[ref], prs) {
			t.Errorf("%s:\n got %+v\nwant %+v", ref.Branch, a.PRs[ref], prs)
		}
	}
	if len(a.PRs) != len(want) {
		t.Errorf("PRs for %d branches, want %d", len(a.PRs), len(want))
	}
	if pr, ok := a.Shown(asked[4]); !ok || pr.Number != 10 {
		t.Errorf("shown: #%d, %v; want the open one", pr.Number, ok)
	}
	if _, ok := a.Shown(asked[5]); ok {
		t.Error("a branch without a PR shows one")
	}
	if pr, _ := Shown([]PR{{Number: 2, State: Closed}, {Number: 1, State: Merged}}); pr.Number != 2 {
		t.Errorf("shown: #%d, want the newest", pr.Number)
	}
}

func TestLookupBatches(t *testing.T) {
	other := Slug{"acme", "lib"}
	var asked []Ref
	for i := range 60 {
		asked = append(asked, Ref{app, fmt.Sprintf("branch-%d", i)}, Ref{other, fmt.Sprintf("branch-%d", i)})
	}
	asked = append(asked, asked[:5]...)
	empty := func(branches int) string {
		var b []string
		for i := range branches {
			b = append(b, fmt.Sprintf(`"b%d":{"nodes":[]}`, i))
		}
		return "{" + strings.Join(b, ",") + "}"
	}
	full := `{"data":{"r0":` + empty(25) + `,"r1":` + empty(25) + `}}`
	gh := &answers{t: t, out: []string{full, full, `{"data":{"r0":` + empty(10) + `,"r1":` + empty(10) + `}}`}}
	if _, err := Lookup(t.Context(), gh.run, asked); err != nil {
		t.Fatal(err)
	}
	if len(gh.requests) != 3 {
		t.Fatalf("%d requests, want 3", len(gh.requests))
	}
	for i, vars := range []int{54, 54, 24} { // a branch each, and an owner and a name per repo
		r := gh.requests[i]
		if len(r.Variables) != vars || strings.Contains(r.Query, "acme") || strings.Contains(r.Query, "branch-") {
			t.Errorf("request %d has %d variables, want %d, and no names in the query:\n%s", i, len(r.Variables), vars, r.Query)
		}
	}

	gh = &answers{t: t}
	if a, err := Lookup(t.Context(), gh.run, nil); err != nil || a.AsOf.IsZero() || len(gh.requests) != 0 {
		t.Errorf("without branches: %+v, %v", a, err)
	}
}

func TestLookupErrors(t *testing.T) {
	const ok = `"r1":{"b0":{"nodes":[]}}`
	for _, tc := range []struct {
		name, out string
		unseen    []Slug
		want      string // in the error
	}{
		{"not found", `{"data":{"r0":null,` + ok + `},"errors":[{"type":"NOT_FOUND","path":["r0"],"message":"Could not resolve"}]}`, []Slug{app}, ""},
		{"no access", `{"data":{"r0":null,` + ok + `},"errors":[{"type":"FORBIDDEN","path":["r0"],"message":"SAML"}]}`, []Slug{app}, ""},
		{"a field without access", `{"data":{"r0":{"b0":{"nodes":[]}},` + ok + `},"errors":[{"type":"FORBIDDEN","path":["r0","b0","nodes",0,"statusCheckRollup"],"message":"Resource not accessible"}]}`, nil, "gh: it failed"},
		{"rate limit", `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`, nil, "gh: it failed"},
		{"both", `{"data":{"r0":null},"errors":[{"type":"NOT_FOUND","path":["r0"]},{"message":"Something went wrong"}]}`, nil, "gh: it failed"},
		{"null without an error", `{"data":{"r0":null,` + ok + `}}`, nil, "nothing about branch b of acme/app"},
		{"no branch", `{"data":{"r0":{},` + ok + `}}`, nil, "nothing about branch b of acme/app"},
		{"unknown state", `{"data":{"r0":{"b0":{"nodes":[{"number":7,"state":"PARKED"}]}},` + ok + `}}`, nil, `unknown state "PARKED" for PR #7`},
		{"not JSON", "<html>", nil, "something other than GitHub's answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Lookup(t.Context(), (&answers{t: t, out: []string{tc.out}}).run, []Ref{{app, "b"}, {Slug{"acme", "lib"}, "b"}})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
			if !slices.Equal(a.Unseen, tc.unseen) {
				t.Errorf("unseen %v, want %v", a.Unseen, tc.unseen)
			}
		})
	}
}

func TestReviewAndChecks(t *testing.T) {
	for in, want := range map[[2]string][2]string{
		{"null", `null`}: {"none", "none"},
		{`"REVIEW_REQUIRED"`, `{"state":"EXPECTED"}`}:  {"required", "pending"},
		{`"APPROVED"`, `{"state":"PENDING"}`}:          {"approved", "pending"},
		{`"CHANGES_REQUESTED"`, `{"state":"SUCCESS"}`}: {"changes-requested", "passing"},
		{"null", `{"state":"ERROR"}`}:                  {"none", "failing"},
		{"null", `{"state":"FAILURE"}`}:                {"none", "failing"},
	} {
		var n node
		if err := json.Unmarshal([]byte(`{"state":"OPEN","reviewDecision":`+in[0]+`,"statusCheckRollup":`+in[1]+`}`), &n); err != nil {
			t.Fatal(err)
		}
		pr, err := n.pr(time.Now())
		if err != nil || pr.Review != want[0] || pr.Checks != want[1] {
			t.Errorf("%v: %s, %s, %v; want %v", in, pr.Review, pr.Checks, err, want)
		}
	}
}

func TestOpenThreads(t *testing.T) {
	var n node
	if err := json.Unmarshal([]byte(`{"state":"OPEN","reviewThreads":{"nodes":[{"isResolved":false},null,{"isResolved":true}]}}`), &n); err != nil {
		t.Fatal(err)
	}
	if pr, err := n.pr(time.Now()); err != nil || pr.OpenThreads != 1 {
		t.Errorf("%d open threads, %v; want 1", pr.OpenThreads, err)
	}
}

// fixture is an origin acme/app on the fake GitHub, and a clone of it.
func fixture(t *testing.T) (hub *fakegh.Hub, origin, clone string) {
	t.Helper()
	testutil.Env(t)
	hub = testutil.FakeGH(t)
	origin = testutil.OriginFor(t, "acme", "app")
	clone = testutil.Clone(t, origin)
	t.Cleanup(func() { noStacks.Store(false) })
	return hub, origin, clone
}

func TestLookupFromGh(t *testing.T) {
	hub, origin, clone := fixture(t)
	// Names that gh's -F would turn into a number, a bool or the content of a file.
	branches := []string{"123", "true", "@file"}
	for _, b := range branches {
		testutil.Git(t, clone, "switch", "--quiet", "-c", b)
		testutil.Commit(t, clone, "f.txt", b+"\n", "Add "+b)
		hub.Push(clone, b)
	}
	first := hub.Open(origin, "123", "main")
	second := hub.Open(origin, "true", "123")
	stack := hub.Stack(first, second)
	hub.SetReview(second, "APPROVED")
	hub.SetChecks(second, "FAILURE")
	hub.Edit(second, func(pr *fakegh.PR) { pr.Draft, pr.Mergeable, pr.Open, pr.Resolved = true, "CONFLICTING", 2, 3 })
	testutil.Git(t, clone, "switch", "--quiet", "true")
	testutil.Git(t, clone, "commit", "--quiet", "--amend", "-m", "Reworded")
	hub.Push(clone, "true")
	fork := hub.Open(origin, "@file", "main")
	hub.Edit(fork, func(pr *fakegh.PR) { pr.Fork = true })

	a, err := Lookup(t.Context(), Run, refs(branches...))
	if err != nil {
		t.Fatal(err)
	}
	want := PR{
		Branch: "true", Number: second, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", second), Title: "Add true",
		State: Open, Draft: true, Conflicts: true, Base: "123", Head: testutil.Git(t, clone, "rev-parse", "HEAD"),
		Review: Approved, Checks: ChecksFailing, OpenThreads: 2, Stack: &Stack{stack, 2, 2}, AsOf: a.AsOf,
		Remarks: []Remark{}, NewReviews: []Remark{},
	}
	headAt, err := time.Parse(time.RFC3339, testutil.Git(t, clone, "show", "--no-patch", "--format=%cI"))
	if err != nil {
		t.Fatal(err)
	}
	headAt = headAt.UTC()
	want.HeadAt = &headAt
	if pr, ok := a.Shown(Ref{app, "true"}); !ok || !reflect.DeepEqual(pr, want) {
		t.Errorf(" got %+v\nwant %+v", pr, want)
	}
	if pr, ok := a.Shown(Ref{app, "123"}); !ok || pr.Number != first || !reflect.DeepEqual(pr.Stack, &Stack{stack, 1, 2}) {
		t.Errorf("the lower PR: %+v", pr)
	}
	if prs := a.PRs[Ref{app, "@file"}]; prs != nil {
		t.Errorf("a fork's PR was found: %+v", prs)
	}

	prs, visible, err := LookupNumbers(t.Context(), Run, app, []int{second, fork, 99, second})
	asOf := prs[second].AsOf
	if asOf.Before(want.AsOf) || asOf.After(time.Now()) {
		t.Errorf("by number: as of %s, after a lookup as of %s", asOf, want.AsOf)
	}
	want.AsOf = asOf // each lookup has its own time
	if err != nil || !visible || len(prs) != 2 || !reflect.DeepEqual(prs[second], want) || !prs[fork].Fork || prs[fork].Branch != "@file" {
		t.Errorf("by number: %+v, %v, %v", prs, visible, err)
	}

	hub.Close(first)
	hub.Hide(testutil.OriginFor(t, "acme", "secret"))
	secret := Slug{"acme", "secret"}
	a, err = Lookup(t.Context(), Run, []Ref{{secret, "x"}, {app, "123"}})
	if err != nil || !slices.Equal(a.Unseen, []Slug{secret}) || len(a.PRs[Ref{app, "123"}]) != 1 || a.PRs[Ref{app, "123"}][0].State != Closed {
		t.Errorf("with a hidden repo: %+v, %v", a, err)
	}
	if prs, visible, err := LookupNumbers(t.Context(), Run, secret, []int{1}); prs != nil || visible || err != nil {
		t.Errorf("by number in a hidden repo: %+v, %v, %v", prs, visible, err)
	}
}

func TestLookupAll(t *testing.T) {
	hub, origin, clone := fixture(t)
	lib := testutil.OriginFor(t, "acme", "lib")
	hub.Push(clone, "b")
	own, byNumber, other := hub.Open(origin, "b", "main"), hub.Open(origin, "main", "main"), hub.Open(lib, "main", "main")
	fork := hub.Open(lib, "main", "main")
	hub.Edit(fork, func(pr *fakegh.PR) { pr.Fork = true })
	secret := Slug{"acme", "secret"}
	hub.Hide(testutil.OriginFor(t, "acme", "secret"))

	libSlug := Slug{"acme", "lib"}
	a, err := LookupAll(t.Context(), Run,
		[]Ref{{app, "b"}, {libSlug, "main"}, {app, "none"}, {app, "b"}},
		[]PRRef{{app, byNumber}, {libSlug, fork}, {secret, 1}, {app, other}, {app, 99}, {app, 0}, {app, 1 << 32}, {app, byNumber}})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(hub.Requests()); got != 1 {
		t.Errorf("%d requests, want 1", got)
	}
	if len(a.PRs) != 2 || len(a.PRs[Ref{app, "b"}]) != 1 || a.PRs[Ref{app, "b"}][0].Number != own || len(a.PRs[Ref{libSlug, "main"}]) != 1 || a.PRs[Ref{libSlug, "main"}][0].Number != other {
		t.Errorf("by branch: %+v", a.PRs)
	}
	if len(a.Numbered) != 2 || a.Numbered[PRRef{app, byNumber}].Number != byNumber || !a.Numbered[PRRef{libSlug, fork}].Fork {
		t.Errorf("by number: %+v", a.Numbered)
	}
	if !slices.Equal(a.Unseen, []Slug{secret}) {
		t.Errorf("unseen: %v", a.Unseen)
	}
}

// A PR that can't be read by its number costs only the numbers of its own repo.
func TestLookupAllFailures(t *testing.T) {
	hub, origin, _ := fixture(t)
	lib := Slug{"acme", "lib"}
	good, bad := hub.Open(origin, "main", "main"), hub.Open(origin, "main", "main")
	other := hub.Open(testutil.OriginFor(t, "acme", "lib"), "main", "main")
	hub.Edit(bad, func(pr *fakegh.PR) { pr.Checks, pr.Branch = "NEW", "elsewhere" })
	a, err := LookupAll(t.Context(), Run, refs("main"), []PRRef{{app, good}, {app, bad}, {lib, other}})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Failed) != 1 || a.Failed[app] == nil || !strings.Contains(a.Failed[app].Error(), fmt.Sprintf(`unknown statusCheckRollup "NEW" for PR #%d`, bad)) {
		t.Errorf("failed: %v", a.Failed)
	}
	if len(a.Numbered) != 1 || a.Numbered[PRRef{lib, other}].Number != other || len(a.PRs[Ref{app, "main"}]) != 1 {
		t.Errorf("the rest: %+v", a)
	}
	if _, _, err := LookupNumbers(t.Context(), Run, app, []int{good, bad}); err == nil || err.Error() != a.Failed[app].Error() {
		t.Errorf("by number: %v", err)
	}
	if _, err := Lookup(t.Context(), Run, refs("elsewhere")); err == nil {
		t.Error("a branch's PR that can't be read is no error")
	}

	const pr = `{"number":1,"state":"OPEN"}`
	answer := func(p1, errs string) string {
		return `{"data":{"r0":{"b0":{"nodes":[]},"p1":` + p1 + `},"r1":{"p0":` + pr + `}},"errors":[` + errs + `]}`
	}
	ask := func(out string) (Answer, error) {
		return LookupAll(t.Context(), (&answers{t: t, out: []string{out}}).run, refs("b"), []PRRef{{app, 1}, {lib, 1}})
	}
	for errs, want := range map[string]string{
		`{"type":"FORBIDDEN","path":["r0","p1","statusCheckRollup"],"message":"Resource not accessible"}`: "PR #1: Resource not accessible",
		`{"type":"FORBIDDEN","path":["r0","p1"],"message":"SAML"}`:                                        "PR #1: SAML",
		`{"path":["r0","p1"]}`: "PR #1: GitHub gave no reason",
	} {
		for _, p1 := range []string{pr, "null"} {
			a, err := ask(answer(p1, errs))
			if err != nil || len(a.Failed) != 1 || a.Failed[app] == nil || a.Failed[app].Error() != want || len(a.Numbered) != 1 || a.Numbered[PRRef{lib, 1}].Number != 1 {
				t.Errorf("%s: %+v, %v", errs, a, err)
			}
		}
	}
	for _, errs := range []string{
		`{"type":"FORBIDDEN","path":["r0","b0","nodes",0,"statusCheckRollup"],"message":"Resource not accessible"}`,
		`{"type":"RATE_LIMITED","message":"API rate limit exceeded"}`,
	} {
		if _, err := ask(answer(pr, errs)); err == nil {
			t.Errorf("no error for %s", errs)
		}
	}
}

func TestLookupBehindForks(t *testing.T) {
	hub, origin, _ := fixture(t)
	own := hub.Open(origin, "main", "main")
	for range 19 { // with the own one, as many as the lookup asks for
		hub.Edit(hub.Open(origin, "main", "main"), func(pr *fakegh.PR) { pr.Fork = true })
	}
	a, err := Lookup(t.Context(), Run, refs("main"))
	if err != nil {
		t.Fatal(err)
	}
	if prs := a.PRs[Ref{app, "main"}]; len(prs) != 1 || prs[0].Number != own {
		t.Errorf("got %+v, want only #%d", prs, own)
	}
}

func TestLookupWithoutStacks(t *testing.T) {
	hub, origin, _ := fixture(t)
	hub.Stack(hub.Open(origin, "main", "main"))
	hub.NoStacks()
	for i, requests := range []int{2, 3} { // the second lookup knows
		a, err := Lookup(t.Context(), Run, refs("main"))
		if err != nil {
			t.Fatal(err)
		}
		if pr, ok := a.Shown(Ref{app, "main"}); !ok || pr.Stack != nil {
			t.Errorf("lookup %d: %+v, %v", i, pr, ok)
		}
		if got := len(hub.Requests()); got != requests {
			t.Errorf("%d requests after lookup %d, want %d", got, i, requests)
		}
	}
}

func TestLookupFails(t *testing.T) {
	hub, _, _ := fixture(t)
	lookup := func() error {
		_, err := Lookup(t.Context(), Run, refs("main"))
		return err
	}
	var failed *Error

	hub.Offline()
	if err := lookup(); !errors.As(err, &failed) || failed.ExitCode != 1 || !strings.Contains(err.Error(), "gh api graphql --input -: error connecting to api.github.com") {
		t.Errorf("offline: %v", err)
	}
	hub.LoggedOut()
	if err := lookup(); !errors.As(err, &failed) || failed.ExitCode != 4 || !strings.Contains(err.Error(), "gh auth login") {
		t.Errorf("logged out: %v", err)
	}
	hub.Hang()
	setTimeout(t, 200*time.Millisecond)
	if err := lookup(); !errors.Is(err, ErrTimeout) {
		t.Errorf("hanging: %v", err)
	}
	hub.Online()
	setTimeout(t, time.Minute)
	if err := lookup(); err != nil {
		t.Errorf("online again: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Lookup(ctx, Run, refs("main")); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := lookup(); !errors.Is(err, ErrNoGh) {
		t.Errorf("no gh: %v", err)
	}
}

func TestReason(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{ErrNoGh, "gh isn't on PATH"},
		{ErrTimeout, "gh didn't finish in time"},
		{&Error{Stderr: "To get started, run gh auth login\n", ExitCode: 4}, "gh isn't logged in"},
		{fmt.Errorf("asking: %w", &Error{Stderr: "gh: Bad credentials (HTTP 401)\nTry again\n", ExitCode: 1}), "GitHub doesn't accept gh's login"},
		{fmt.Errorf("asking: %w", &Error{Stderr: "gh: Something broke\ntwice\n", ExitCode: 1}), "Something broke"},
		{&Error{ExitCode: 2, Err: errors.New("exit status 2")}, "gh failed: exit status 2"},
		{errors.New("one\ntwo"), "one"},
	} {
		if got := Reason(tc.err); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.err, got, tc.want)
		}
	}
}

func setTimeout(t *testing.T, d time.Duration) {
	old := timeout
	timeout = d
	t.Cleanup(func() { timeout = old })
}

func TestRun(t *testing.T) {
	testutil.Env(t)
	bin := t.TempDir()
	script := "#!/bin/sh\necho \"$GH_PROMPT_DISABLED $*\"\ncat\necho oops >&2\nexit 3\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := Run(t.Context(), []string{"a", "b"}, []byte("in"))
	var failed *Error
	if string(out) != "1 a b\nin" || !errors.As(err, &failed) || failed.ExitCode != 3 || err.Error() != "gh a b: oops" {
		t.Errorf("%q, %v", out, err)
	}
}

func TestCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".mh", "cache", "prs.json")
	if c := LoadCache(path); !reflect.DeepEqual(c, Cache{}) {
		t.Errorf("a missing file: %+v", c)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	review := Remark{Kind: KindReview, URL: "r", Author: "octocat", State: Commented, Commit: "c", Comments: 3, At: at}
	own := Remark{Kind: KindComment, URL: "c", Author: "dev", Own: true, At: at}
	want := Cache{
		AsOf: at, Asked: refs("a", "b"), Unseen: []Slug{{"acme", "secret"}}, Failed: &Failure{At: at, Reason: "gh isn't logged in"},
		PRs: []PR{
			{Repo: "app", Branch: "a", Number: 1, State: Merged, Stack: &Stack{3, 1, 2}, MergedAt: &at, AsOf: at, Remarks: []Remark{}, NewReviews: []Remark{}},
			{Repo: "app", Branch: "b", Number: 2, State: Open, AsOf: at, Fork: true, HeadAt: &at, Remarks: []Remark{own, review}, NewReviews: []Remark{review}},
		},
	}
	if err := SaveCache(path, want); err == nil {
		t.Error("it made the task folder a managed one")
	}
	if err := os.Mkdir(filepath.Dir(filepath.Dir(path)), 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := SaveCache(path, want); err != nil {
			t.Fatal(err)
		}
	}
	if c := LoadCache(path); !reflect.DeepEqual(c, want) {
		t.Errorf(" got %+v\nwant %+v", c, want)
	}
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := LoadCache(path); !reflect.DeepEqual(c, Cache{}) {
		t.Errorf("a broken file: %+v", c)
	}
}

func TestPRJSON(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	review := Remark{Kind: KindReview, URL: "r", Author: "octocat", State: Commented, Commit: "c", Comments: 3, At: at}
	b, err := json.Marshal(PR{Repo: "app", Fork: true, HeadAt: &at, Remarks: []Remark{{Kind: KindComment}, review}, NewReviews: []Remark{review}})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"repo":"app","branch":"","number":0,"url":"","title":"","state":"","draft":false,"conflicts":false,"base":"","head":"",` +
		`"review":"","checks":"","open_threads":0,"stack":null,"merge_commit":"","merged_at":null,` +
		`"new_reviews":[{"kind":"review","url":"r","author":"octocat","own":false,"state":"commented","commit":"c","comments":3,"at":"2026-01-02T03:04:05Z"}],"as_of":"0001-01-01T00:00:00Z"}`
	if string(b) != want {
		t.Errorf(" got %s\nwant %s", b, want)
	}
}
