package fakegh_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// ask sends a query to the fake gh.
func ask(t *testing.T, query string, vars map[string]any) (stdout, stderr string, code int) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		t.Fatal(err)
	}
	return gh(string(b), "api", "graphql", "--input", "-")
}

func TestQueries(t *testing.T) {
	testutil.Env(t)
	hub := testutil.FakeGH(t)
	hub.Open(testutil.OriginFor(t, "acme", "app"), "main", "main")
	const repo = `query { r0: repository(owner: "acme", name: "app") `
	for _, tc := range []struct {
		name, query string
		vars        map[string]any
		code        int
		want        string // in stdout for an answer of GitHub's, else in stderr
	}{
		{"aliases and types", `query($n: Int!) { r0: repository(owner: "acme", name: "app") { p: issueOrPullRequest(number: $n) { ... on Issue { url } ... on PullRequest { no: number } ...pr } } } fragment pr on PullRequest { title }`,
			map[string]any{"n": 1}, 0, `{"data":{"r0":{"p":{"no":1,"title":"Add file.txt"}}}}`},
		{"not found", repo + `{ p0: pullRequest(number: 7) { number } } }`, nil, 1,
			`{"data":{"r0":{"p0":null}},"errors":[{"message":"Could not resolve to a PullRequest with the number of 7.","path":["r0","p0"],"type":"NOT_FOUND"}]}`},
		{"an unused fragment", repo + `{ p0: pullRequest(number: 1) { number } } } fragment pr on PullRequest { number }`, nil, 1,
			`{"errors":[{"extensions":{"code":"useAndDefineFragment","fragmentName":"pr"},"message":"Fragment pr was defined, but not used","path":["fragment pr"]}]}`},

		{"no such fragment", repo + `{ p0: pullRequest(number: 1) { ...pr } } }`, nil, 1, "it has no fragment pr"},
		{"an unknown field", repo + `{ p0: pullRequest(number: 1) { additions } } }`, nil, 1, "the fake has no field additions of a PullRequest"},
		{"nothing selected", repo + `{ p0: pullRequest(number: 1) } }`, nil, 1, "pullRequest of a Repository is a PullRequest, and it selects 0 of its fields"},
		{"fields of a number", repo + `{ p0: pullRequest(number: 1) { number { x } } } }`, nil, 1, "number of a PullRequest is a Int, and it selects 1 of its fields"},
		{"too many at once", repo + `{ p0: pullRequest(number: 1) { comments(first: 101) { totalCount } } } }`, nil, 1, "comments of a PullRequest: it takes first"},
		{"no page size", repo + `{ p0: pullRequest(number: 1) { comments { totalCount } } } }`, nil, 1, "comments of a PullRequest: it takes first"},
		{"another order", repo + `{ b0: pullRequests(headRefName: "main", first: 20) { totalCount } } }`, nil, 1, "it can't be ordered by map[]"},
		{"an unused variable", repo + `{ p0: pullRequest(number: 1) { number } } }`, map[string]any{"n": 1}, 1, "variable $n isn't declared or isn't used"},
		{"a variable of another type", `query($n: Int!) ` + repo[len("query "):] + `{ p0: pullRequest(number: $n) { number } } }`, map[string]any{"n": "1"}, 1, "variable $n of type Int! was given 1"},
		{"a number over 32 bits", `query($n: Int!) ` + repo[len("query "):] + `{ p0: pullRequest(number: $n) { number } } }`, map[string]any{"n": 1 << 32}, 1, "variable $n of type Int! was given"},
		// Nothing is there to answer these, and GitHub refuses them all the same.
		{"an unknown field below a null", repo + `{ p0: pullRequest(number: 1) { mergeCommit { oid additions } } } }`, nil, 1, "no field additions of a CommitID"},
		{"an unknown field in an empty list", repo + `{ p0: pullRequest(number: 1) { reviews(first: 1) { nodes { additions } } } } }`, nil, 1, "no field additions of a PullRequestReview"},
		{"too many in an empty list", repo + `{ p0: pullRequest(number: 1) { reviewThreads(first: 1) { nodes { comments(first: 101) { totalCount } } } } } }`, nil, 1, "comments of a PullRequestReviewThread: it takes first"},
		{"an unknown field of another type", repo + `{ p0: issueOrPullRequest(number: 1) { ... on Issue { additions } } } }`, nil, 1, "no field additions of a Issue"},
		{"an unknown type", repo + `{ p0: issueOrPullRequest(number: 1) { ... on Discussion { url } } } }`, nil, 1, "a IssueOrPullRequest is never a Discussion"},
		{"an impossible type", repo + `{ p0: pullRequest(number: 1) { ... on Issue { url } } } }`, nil, 1, "a PullRequest is never a Issue"},
		{"a field of a union", repo + `{ p0: issueOrPullRequest(number: 1) { url } } }`, nil, 1, "no field url of a IssueOrPullRequest"},
		{"a variable of the wrong type", `query($id: String!) { node(id: $id) { __typename } }`, map[string]any{"id": "x"}, 1, `argument id is a "ID", and not x of type "String"`},
		{"an unknown argument", repo + `{ p0: pullRequest(number: 1, state: OPEN) { number } } }`, nil, 1, `argument state is a ""`},
		{"a missing argument", `query { node { __typename } }`, nil, 1, "node of a Query: argument id is missing"},
		{"an alias for two fields", repo + `{ p0: pullRequest(number: 1) { a: number a: title } } }`, nil, 1, "two different a of a PullRequest"},
		{"a fragment in itself", repo + `{ p0: pullRequest(number: 1) { ...pr } } } fragment pr on PullRequest { ...pr }`, nil, 1, "fragment pr spreads itself"},
		{"cut off", repo + `{ p0: pullRequest(number: 1) {`, nil, 1, `it has no "}"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := ask(t, tc.query, tc.vars)
			if code != tc.code {
				t.Errorf("exit code %d, want %d", code, tc.code)
			}
			if strings.HasPrefix(tc.want, "{") {
				if strings.TrimSpace(stdout) != tc.want {
					t.Errorf(" got %s\nwant %s", stdout, tc.want)
				}
			} else if stdout != "" || !strings.Contains(stderr, "fake-gh: can't answer this query: ") || !strings.Contains(stderr, tc.want) {
				t.Errorf("%q, %q; want %q", stdout, stderr, tc.want)
			}
		})
	}
}
