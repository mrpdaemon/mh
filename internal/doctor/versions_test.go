package doctor

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestFindVersion(t *testing.T) {
	for out, want := range map[string]string{
		"git version 2.38.0":                    "2.38.0",
		"git version 2.39.5 (Apple Git-154)":    "2.39.5",
		"git version 2.56.1.windows.1":          "2.56.1",
		"tmux 3.0a":                             "3.0",
		"tmux next-3.5":                         "3.5",
		"tmux master":                           "",
		"2.1.357 (Claude Code)\n":               "2.1.357",
		"a notice\nagy v1.6.2-beta, build 77.1": "1.6.2",
		"":                                      "",
	} {
		if got := findVersion(out); got != want {
			t.Errorf("findVersion(%q) = %q, want %q", out, got, want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"2.38", "2.38", 0}, {"2.38.0", "2.38", 0}, {"2.38.1", "2.38", 1}, {"2.9", "2.38", -1}, {"3.0", "2.38", 1},
		{"2.1.356", "2.1.357", -1}, {"2.1.1000", "2.1.357", 1}, {"99999999999999999999999.0", "3.0", 1},
	} {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareVersions(%s, %s) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

// The README's Requirements and minimums have the same minimum and tested versions.
func TestReadmeRequirements(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n## Requirements\n")
	section, _, end := strings.Cut(section, "\n## ")
	if !ok || !end {
		t.Fatal("the README has no Requirements section")
	}
	text := regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`).ReplaceAllString(section, "$1") // links
	text = strings.Join(strings.Fields(strings.ReplaceAll(text, "`", "")), " ")
	for _, m := range minimums {
		if m.version != "" {
			want := regexp.MustCompile(`(^| )` + regexp.QuoteMeta(m.name+" "+m.version+" or later"))
			if !want.MatchString(text) {
				t.Errorf("the README doesn't require %s %s", m.name, m.version)
			}
			text = want.ReplaceAllString(text, " ")
		}
		if m.coordinator != "" {
			want := regexp.MustCompile(`(^| )` + regexp.QuoteMeta(m.name+" "+m.coordinator+" or later") + ` can also run the coordinator`)
			if !want.MatchString(text) {
				t.Errorf("the README doesn't require %s %s for a coordinator", m.name, m.coordinator)
			}
			text = want.ReplaceAllString(text, " ")
		}
		if m.tested != "" {
			want := regexp.MustCompile(`(^| )` + regexp.QuoteMeta(m.name) + `,? tested with ` + regexp.QuoteMeta(m.tested) + `(,| |$)`)
			if !want.MatchString(text) {
				t.Errorf("the README doesn't say %s is tested with %s", m.name, m.tested)
			}
			text = want.ReplaceAllString(text, " ")
		}
	}
	if left := versionNumber.FindAllString(text, -1); len(left) > 0 {
		t.Errorf("minimums lacks these versions from the README: %q", left)
	}
}
