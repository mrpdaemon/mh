package task

import (
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

func TestParseIssue(t *testing.T) {
	linear := &config.Config{Tracker: config.Tracker{
		Kind:        "linear",
		IDPattern:   `[A-Z][A-Z0-9]+-[0-9]+`,
		URLTemplate: "https://tracker.example/issue/{id}",
	}}
	none := &config.Config{Tracker: config.Tracker{Kind: "none", IDPattern: `[A-Z][A-Z0-9]+-[0-9]+`}}

	common := []struct {
		in, want string
	}{
		{"ABC-12", "ABC-12"},
		{"abc-12", "ABC-12"},
		{"owner/repo#12", "owner/repo#12"},
		{"Acme/Widgets.Service#42", "Acme/Widgets.Service#42"},
		{"https://github.com/owner/repo/issues/12", "owner/repo#12"},
		{"https://GITHUB.COM/Owner/Repo/issues/12", "Owner/Repo#12"},
		{"HTTPS://GitHub.com/owner/repo/issues/12", "owner/repo#12"},
		{"http://www.github.com/owner/repo/issues/12/", "owner/repo#12"},
		{"https://www.github.com/owner/repo/issues/12?foo=bar#issuecomment-1", "owner/repo#12"},
		{"#12", ""},
		{"owner/repo#012", ""},
		{"owner/repo#0", ""},
		{"owner/..#12", ""},
		{"owner/.#12", ""},
		{"owner/repo#12 extra", ""},
		{"fix owner/repo#12 soon", ""},
		{"https://github.com/owner/repo/pull/12", ""},
		{"https://github.com/owner/repo/issues/12/files", ""},
		{"https://github.com/owner/repo/issues/0", ""},
		{"https://github.com/owner/repo/issues/12//", ""},
		{"https://github.example/owner/repo/issues/12", ""},
		{"https://user@github.com/owner/repo/issues/12", ""},
		{"https://github.com:443/owner/repo/issues/12", ""},
		{"github.com/owner/repo/issues/12", ""},
		{"https://github.com/owner/repo/issues/12?q=a b", ""},
		{" https://github.com/owner/repo/issues/12 ", ""},
		{"", ""},
	}
	for _, tc := range common {
		ref, ok := ParseIssue(none, tc.in)
		if wantOK := tc.want != ""; ok != wantOK || ref != tc.want {
			t.Errorf("ParseIssue(none, %q) = %q, %v; want %q, %v", tc.in, ref, ok, tc.want, wantOK)
		}
		ref, ok = ParseIssue(linear, tc.in)
		if wantOK := tc.want != ""; ok != wantOK || ref != tc.want {
			t.Errorf("ParseIssue(linear, %q) = %q, %v; want %q, %v", tc.in, ref, ok, tc.want, wantOK)
		}
	}

	for in, want := range map[string]string{
		"https://tracker.example/issue/abc-12":          "ABC-12",
		"https://tracker.example/issue/ABC-12/fix-it":   "ABC-12",
		"https://tracker.example/issue/ABC-12?x=1#c":    "ABC-12",
		"https://tracker.example/issue/ABC-12 and more": "",
		"https://other.example/issue/ABC-12":            "",
	} {
		ref, ok := ParseIssue(linear, in)
		if (ok != (want != "")) || ref != want {
			t.Errorf("ParseIssue(linear, %q) = %q, %v; want %q", in, ref, ok, want)
		}
		if want == "" {
			continue
		}
		if ref, ok := ParseIssue(none, in); ok || ref != "" {
			t.Errorf("ParseIssue(none, %q) = %q, %v; want no tracker URL", in, ref, ok)
		}
	}

	wide := &config.Config{Tracker: config.Tracker{IDPattern: `.*`}}
	if ref, ok := ParseIssue(wide, "Owner/Repo#12"); !ok || ref != "OWNER/REPO#12" {
		t.Errorf("a wide tracker ID pattern didn't win: %q, %v", ref, ok)
	}
	broken := &config.Config{Tracker: config.Tracker{IDPattern: `[A-`}}
	if ref, ok := ParseIssue(broken, "owner/repo#12"); !ok || ref != "owner/repo#12" {
		t.Errorf("invalid tracker.id_pattern hid a GitHub issue: %q, %v", ref, ok)
	}
	if _, ok := ParseIssue(broken, "ABC-12"); ok {
		t.Error("invalid tracker.id_pattern matched a tracker ID")
	}
}

func TestNormalizeIssuesGitHub(t *testing.T) {
	c := &config.Config{Tracker: config.Tracker{IDPattern: `[A-Z][A-Z0-9]+-[0-9]+`, URLTemplate: "https://tracker.example/issue/{id}"}}
	for _, tc := range []struct {
		in, want []string
	}{
		{[]string{"https://github.com/Acme/Widgets/issues/12", "acme/widgets#12", "ACME/WIDGETS#12"}, []string{"Acme/Widgets#12"}},
		{[]string{"acme/widgets#12", "ABC-1", "https://github.com/Acme/Widgets/issues/12", "abc-1"}, []string{"acme/widgets#12", "ABC-1"}},
		{[]string{"https://tracker.example/issue/abc-2", "ABC-2"}, []string{"ABC-2"}},
	} {
		got, err := NormalizeIssues(c, tc.in)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("NormalizeIssues(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	plain := &config.Config{Tracker: config.Tracker{IDPattern: `[A-Z][A-Z0-9]+-[0-9]+`}}
	if _, err := NormalizeIssues(plain, []string{"nope"}); err == nil ||
		err.Error() != `"nope" is not an issue: use an ID matching tracker.id_pattern ("[A-Z][A-Z0-9]+-[0-9]+"), or a GitHub issue as owner/repo#12 or its URL` {
		t.Errorf("invalid issue error: %v", err)
	}
	if _, err := NormalizeIssues(c, []string{"nope"}); err == nil || !strings.Contains(err.Error(), "a tracker issue URL, or a GitHub issue") {
		t.Errorf("invalid issue error with tracker URL: %v", err)
	}
}

func TestIsIssueIDGitHub(t *testing.T) {
	c := &config.Config{Tracker: config.Tracker{
		IDPattern:   `[A-Z][A-Z0-9]+-[0-9]+`,
		URLTemplate: "https://tracker.example/issue/{id}",
	}}
	for in, want := range map[string]bool{
		"ABC-12":        true,
		"owner/repo#12": true,
		"https://github.com/owner/repo/issues/12":     true,
		"https://tracker.example/issue/abc-12":        true,
		"https://github.com/owner/repo/pull/12":       false,
		"https://github.com/owner/repo/issues/12?x=1": true,
		"nope": false,
		"":     false,
	} {
		if got := IsIssueID(c, in); got != want {
			t.Errorf("IsIssueID(%q) = %v; want %v", in, got, want)
		}
	}
}

func TestIsGitHubIssue(t *testing.T) {
	for in, want := range map[string]bool{
		"owner/repo#12":           true,
		"Acme/Widgets.Service#42": true,
		"ABC-12":                  false,
		"#12":                     false,
		"owner/repo#0":            false,
		"https://github.com/owner/repo/issues/12": false, // recorded as owner/repo#12
		"": false,
	} {
		if got := IsGitHubIssue(in); got != want {
			t.Errorf("IsGitHubIssue(%q) = %v; want %v", in, got, want)
		}
	}
}

func TestIssueFromSourceGitHub(t *testing.T) {
	c := &config.Config{Tracker: config.Tracker{IDPattern: `[A-Z][A-Z0-9]+-[0-9]+`}}
	for src, want := range map[string]string{
		"https://github.com/owner/repo/issues/12":         "owner/repo#12",
		" https://github.com/Owner/Repo/issues/12?x=1#c ": "Owner/Repo#12",
		"owner/repo#12":                         "owner/repo#12",
		"https://github.com/owner/repo/pull/12": "",
		"fix owner/repo#12":                     "",
	} {
		got, ok := IssueFromSource(c, src)
		if got != want || ok != (want != "") {
			t.Errorf("IssueFromSource(%q) = %q, %v; want %q", src, got, ok, want)
		}
	}
}
