package task

import (
	"slices"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

const anyTeam = "[A-Z][A-Z0-9]+-[0-9]+" // the built-in id_pattern

func githubTracker(repo string) config.Tracker {
	return config.Tracker{Kind: config.TrackerGitHub, IDPattern: anyTeam, DefaultRepo: repo}
}

func namedGitHub(repo string) *config.Tracker {
	t := githubTracker(repo)
	return &t
}

func TestShortIssue(t *testing.T) {
	linear := config.Tracker{Kind: "linear", IDPattern: "ABC-[0-9]+", DefaultRepo: "acme/ignored"}
	const noRepo = `"#12" needs a default repo: write the issue in full, as 'owner/repo#12', or set default_repo in a tracker of kind "github"`
	for _, tc := range []struct {
		name string
		c    config.Config
		want string
		err  string
	}{
		{"[tracker]", config.Config{Tracker: githubTracker("Acme/app")}, "Acme/app#12", ""},
		{"a named tracker", config.Config{Tracker: linear, Trackers: map[string]*config.Tracker{"gh": namedGitHub("acme/app")}}, "acme/app#12", ""},
		{"one repo twice", config.Config{Tracker: githubTracker("Acme/App"), Trackers: map[string]*config.Tracker{"gh": namedGitHub("acme/app"), "none": namedGitHub("")}},
			"Acme/App#12", ""},
		{"no default repo", config.Config{Tracker: githubTracker("")}, "", noRepo},
		{"another kind", config.Config{Tracker: linear, Trackers: map[string]*config.Tracker{"x": {Kind: "none", DefaultRepo: "acme/app"}}}, "", noRepo},
		{"two repos", config.Config{Tracker: githubTracker("acme/app"), Trackers: map[string]*config.Tracker{"lib": namedGitHub("acme/lib"), "z": namedGitHub("Acme/App")}},
			"", `"#12" could be acme/app#12 (tracker.default_repo) or acme/lib#12 (trackers.lib.default_repo): write the issue in full`},
		{"two named repos", config.Config{Trackers: map[string]*config.Tracker{"lib": namedGitHub("acme/lib"), "a.b": namedGitHub("acme/app")}},
			"", `"#12" could be acme/app#12 (trackers."a.b".default_repo) or acme/lib#12 (trackers.lib.default_repo): write the issue in full`},
	} {
		c := &tc.c
		if ref, github, ok := parseIssue(c, "#12"); ref != tc.want || ok != (tc.err == "") || github != ok {
			t.Errorf("%s: parseIssue = %q, %v, %v; want %q", tc.name, ref, github, ok, tc.want)
		}
		// In --from, one that doesn't resolve is free text.
		if ref, ok := IssueFromSource(c, " #12\n"); ref != tc.want || ok != (tc.err == "") {
			t.Errorf("%s: IssueFromSource = %q, %v; want %q", tc.name, ref, ok, tc.want)
		}
		entries := []*Entry{
			{Name: "t1", File: &File{Issues: []string{"ACME/app#12"}}},
			{Name: "t2", File: &File{Issues: []string{"acme/other#12"}}},
		}
		ids, err := NormalizeIssues(c, []string{"#12"})
		hits, hitErr := byIssue(c, entries, "#12")
		if tc.err != "" {
			if err == nil || err.Error() != tc.err || hitErr == nil || hitErr.Error() != tc.err {
				t.Errorf("%s: errors %v and %v; want %s", tc.name, err, hitErr, tc.err)
			}
			continue
		}
		if err != nil || !slices.Equal(ids, []string{tc.want}) {
			t.Errorf("%s: NormalizeIssues = %q, %v; want %q", tc.name, ids, err, tc.want)
		}
		if hitErr != nil || len(hits) != 1 || hits[0].Name != "t1" {
			t.Errorf("%s: byIssue = %v, %v; want t1", tc.name, hits, hitErr)
		}
	}

	c := &config.Config{Tracker: githubTracker("acme/app")}
	got, err := NormalizeIssues(c, []string{"#12", "ACME/App#12", "https://github.com/acme/app/issues/12", "#120", "acme/lib#12"})
	if want := []string{"acme/app#12", "acme/app#120", "acme/lib#12"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("NormalizeIssues = %q, %v; want %q", got, err, want)
	}
	for _, in := range []string{"#0", "#012", "#", "12", "#12a", "##12", "#12 and more", "app#12", "#12\n"} {
		if ref, ok := ParseIssue(c, in); ok || IsShortIssue(in) {
			t.Errorf("%q counts as an issue: %q", in, ref)
		}
	}
	if _, err := byIssue(&config.Config{Tracker: githubTracker("")}, nil, "#345"); err == nil ||
		err.Error() != `"#345" needs a default repo: write the issue in full, as 'owner/repo#345', or set default_repo in a tracker of kind "github"` {
		t.Errorf("the error doesn't name the ID: %v", err)
	}
}

// A tracker whose own IDs look like the short form keeps them.
func TestShortIssueOfAnotherTracker(t *testing.T) {
	c := &config.Config{Tracker: config.Tracker{Kind: "linear", IDPattern: "#[0-9]+"}}
	for range 2 {
		if ref, github, ok := parseIssue(c, "#12"); ref != "#12" || github || !ok {
			t.Errorf("parseIssue = %q, %v, %v", ref, github, ok)
		}
		if ids, err := NormalizeIssues(c, []string{"#12"}); err != nil || !slices.Equal(ids, []string{"#12"}) {
			t.Errorf("NormalizeIssues = %q, %v", ids, err)
		}
		c.Trackers = map[string]*config.Tracker{"gh": namedGitHub("acme/app")}
	}
}

func TestGitHubTrackerHasNoIDsOrURLs(t *testing.T) {
	gh := githubTracker("acme/app")
	gh.URLTemplate = "https://tracker.example/{id}"
	refused := []string{"ABC-1", "https://tracker.example/ABC-1"}
	const want = `"nope" is not an issue: use `

	c := &config.Config{Tracker: gh}
	for _, in := range refused {
		if ref, ok := ParseIssue(c, in); ok {
			t.Errorf("[tracker]: %q is the issue %q", in, ref)
		}
	}
	if _, err := NormalizeIssues(c, []string{"nope"}); err == nil || err.Error() != want+"a GitHub issue as owner/repo#12, #12 or its URL" {
		t.Errorf("[tracker]: %v", err)
	}
	c.Tracker.DefaultRepo = ""
	if _, err := NormalizeIssues(c, []string{"nope"}); err == nil || err.Error() != want+"a GitHub issue as owner/repo#12 or its URL" {
		t.Errorf("[tracker] without a default repo: %v", err)
	}

	c = &config.Config{Tracker: config.Tracker{Kind: "linear", IDPattern: "XY-[0-9]+"}, Trackers: map[string]*config.Tracker{"gh": &gh}}
	for _, in := range refused {
		if ref, ok := ParseIssue(c, in); ok {
			t.Errorf("a named tracker: %q is the issue %q", in, ref)
		}
	}
	if _, err := NormalizeIssues(c, []string{"nope"}); err == nil ||
		err.Error() != want+`an ID matching tracker.id_pattern ("XY-[0-9]+"), or a GitHub issue as owner/repo#12, #12 or its URL` {
		t.Errorf("a named tracker: %v", err)
	}
}

// Changing a named tracker's kind from none to github only adds the short form.
func TestNamedTrackerFromNoneToGitHub(t *testing.T) {
	named := &config.Tracker{Kind: "none", IDPattern: anyTeam, URLTemplate: "https://tracker.example/{id}", DefaultRepo: "acme/app"}
	c := &config.Config{
		Tracker:  config.Tracker{Kind: "linear", IDPattern: "ABC-[0-9]+", URLTemplate: "https://linear.app/acme/issue/{id}"},
		Trackers: map[string]*config.Tracker{"gh": named},
	}
	inputs := []string{
		"ABC-1", "abc-1", "DEF-1", "web-2", "https://linear.app/acme/issue/ABC-1", "https://linear.app/acme/issue/DEF-1", "https://tracker.example/DEF-1",
		"acme/app#12", "https://github.com/acme/app/issues/12", "https://github.com/acme/app/pull/12", "app#12", "12", "nope",
	}
	before := map[string]string{}
	for _, in := range inputs {
		before[in], _ = ParseIssue(c, in)
	}
	if ref, ok := ParseIssue(c, "#12"); ok {
		t.Errorf("with the kind none, #12 is the issue %q", ref)
	}
	named.Kind = config.TrackerGitHub
	for _, in := range inputs {
		if ref, _ := ParseIssue(c, in); ref != before[in] {
			t.Errorf("ParseIssue(%q) = %q; with the kind none it was %q", in, ref, before[in])
		}
	}
	if ref, _ := ParseIssue(c, "#12"); ref != "acme/app#12" {
		t.Errorf("ParseIssue(#12) = %q", ref)
	}
}
