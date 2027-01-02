package fakegh

import (
	"maps"
	"slices"
	"testing"
	"time"
)

// The schema has exactly the fields of the objects that the fake answers from, and every type
// in it is in this state somewhere.
func TestSchemaFitsObjects(t *testing.T) {
	at := time.Now()
	s := &state{
		Issues: []Issue{{Number: 2, Repo: "acme/app"}},
		PRs: []*PR{{
			Number: 1, Repo: "acme/app", Author: "octocat", State: "OPEN", Checks: "SUCCESS", Review: "APPROVED",
			Stack: 3, Position: 1, MergeCommit: "c", HeadAt: &at, Requested: []string{DefaultLogin},
			Reviews:  []Review{{ID: "r", Author: "octocat", Commit: "c"}},
			Threads:  []Thread{{ID: "t", Comments: []Comment{{ID: "tc", Author: "octocat", Review: "r", Commit: "c"}}}},
			Comments: []Comment{{ID: "c", Author: "octocat"}},
		}},
	}
	met := map[string]bool{}
	var visit func(typ string, value any)
	visit = func(typ string, value any) {
		switch v := value.(type) {
		case []any:
			for _, item := range v {
				visit(typ, item)
			}
		case resolver:
			if answer, err := v(map[string]any{
				"owner": "acme", "name": "app", "number": 1, "id": "t", "first": 10, "type": "ISSUE", "query": "is:pr is:open review-requested:@me",
				"headRefName": "", "orderBy": map[string]any{"field": "CREATED_AT", "direction": "DESC"},
			}); err != nil {
				t.Errorf("%s: %v", typ, err)
			} else {
				visit(typ, answer)
			}
		case object:
			if members[typ] != nil {
				name, _ := v["__typename"].(string)
				if !is(name, typ) {
					t.Errorf("a %s has the type %q", typ, name)
				}
				typ = name
			}
			// Every object is compared, but only the first of its type is followed, since they form cycles.
			fields := schema()[typ]
			want := slices.Sorted(maps.Keys(fields))
			if got := slices.Sorted(maps.Keys(v)); !slices.Equal(got, want) {
				t.Errorf("%s:\n the objects have %q\nthe schema has %q", typ, got, want)
			}
			if met[typ] {
				return
			}
			met[typ] = true
			for _, name := range want {
				visit(fields[name].of, v[name])
			}
		default:
			if value != nil && (schema()[typ] != nil || members[typ] != nil) {
				t.Errorf("a %s is %v", typ, value)
			}
		}
	}
	visit("Query", s.root())
	issue, err := s.repository("acme/app")
	if err != nil {
		t.Fatal(err)
	}
	found, err := issue.(object)["issueOrPullRequest"].(resolver)(map[string]any{"number": 2})
	if err != nil {
		t.Fatal(err)
	}
	visit("Issue", found)
	for typ := range schema() {
		if !met[typ] {
			t.Errorf("no object of type %s", typ)
		}
	}
}
