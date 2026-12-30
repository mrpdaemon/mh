package setup

import (
	"os"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

const (
	trackerQ = "Paste the URL of any issue"
	prefixQ  = "Prefix, or Enter for none: "
)

var acme = config.Tracker{Kind: "linear", DefaultTeam: "ABC", IDPattern: "ABC-[0-9]+", URLTemplate: "https://linear.app/acme/issue/{id}"}

var acmeApp = config.Tracker{Kind: "github", DefaultRepo: "acme/app"}

const (
	githubIssueURL = "https://github.com/acme/app/issues/12"
	githubTable    = "\n[tracker]\nkind = \"github\"\ndefault_repo = \"acme/app\"\n"
)

func TestParseIssueURL(t *testing.T) {
	for _, text := range []string{
		"https://linear.app/acme/issue/ABC-12",
		"https://linear.app/acme/issue/ABC-12/",
		"https://linear.app/acme/issue/ABC-12/fix-login",
		"https://linear.app/acme/issue/ABC-12/fix-login?x=1#comment-2",
		"https://linear.app/acme/issue/ABC-12?x=1",
		"https://linear.app/acme/issue/ABC-12#comment-2",
		"http://Linear.App/acme/issue/ABC-12",
		"linear.app/acme/issue/abc-12/fix-login",
		"  https://linear.app/acme/issue/abc-12\t",
	} {
		if got, id, err := parseIssueURL(text); err != nil || got != acme || id != "ABC-12" {
			t.Errorf("%q: %+v, %q, %v", text, got, id, err)
		}
	}
	for _, text := range []string{
		"https://github.com/acme/app/issues/12",
		"https://github.com/acme/app/issues/12/",
		"https://github.com/acme/app/issues/12?x=1#issuecomment-2",
		"http://www.GitHub.com/acme/app/issues/12",
		"github.com/acme/app/issues/12",
		"  www.github.com/acme/app/issues/12#issuecomment-2\t",
	} {
		if got, id, err := parseIssueURL(text); err != nil || got != acmeApp || id != "acme/app#12" {
			t.Errorf("%q: %+v, %q, %v", text, got, id, err)
		}
	}
	for _, text := range []string{
		"", "ABC-12", "fix the login", "%", "://",
		"acme/app#12", "#12",
		"https://github.com/acme/app",
		"https://github.com/acme/app/issues",
		"https://github.com/acme/app/issues/new",
		"https://github.com/acme/app/issues/0",
		"https://github.com/acme/app/issues/12/more",
		"https://github.com/acme/app/pull/12",
		"https://github.com/-acme/app/issues/12",
		"https://github.com/acme/../issues/12",
		"https://github.com/<owner>/<repo>/issues/12",
		"https://github.example.com/acme/app/issues/12",
		"ftp://github.com/acme/app/issues/12",
		"https://linear.app/acme",
		"https://linear.app/issue/ABC-12",
		"https://linear.app/acme/project/ABC-12",
		"https://linear.app/acme/issue/ABC",
		"https://linear.app/acme/issue/ABC-12x",
		"https://linear.app/acme/issue/1A-12",
		"https://linear.app/<workspace>/issue/ABC-12",
		"https://linear.app/{id}/issue/ABC-12",
		"https://linear.app.example.com/acme/issue/ABC-12",
		"ftp://linear.app/acme/issue/ABC-12",
	} {
		if got, id, err := parseIssueURL(text); err == nil {
			t.Errorf("%q: %+v, %q", text, got, id)
		}
	}
}

func TestTracker(t *testing.T) {
	const (
		expected = "such as https://github.com/<owner>/<repo>/issues/12 or https://linear.app/<workspace>/issue/ABC-123; Enter goes on without a tracker"
		arrow    = "  → Linear, team ABC, issue links like https://linear.app/acme/issue/ABC-12\n"
	)
	for name, tc := range map[string]struct {
		answers  []string
		refused  int
		withLink bool
	}{
		"URL":                {[]string{"https://linear.app/acme/issue/ABC-12/fix-login"}, 0, true},
		"on the third try":   {[]string{"https://github.com/acme/app/pull/12", "fix the login", "linear.app/acme/issue/abc-12"}, 2, true},
		"Enter":              {[]string{""}, 0, false},
		"none":               {[]string{"none"}, 0, false},
		"Enter after a typo": {[]string{"ABC-12", ""}, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			out := f.mustAnswer(t, answers{trackerQ: tc.answers})
			if n := strings.Count(out, expected); n != tc.refused {
				t.Errorf("refused %d times, want %d:\n%s", n, tc.refused, out)
			}
			if n := strings.Count(out, trackerQ+", or Enter for no tracker: "); n != tc.refused+1 {
				t.Errorf("asked %d times:\n%s", n, out)
			}
			if !tc.withLink {
				check(t, f.ConfigFile, enterConfig)
				return
			}
			contains(t, out, arrow)
			check(t, f.ConfigFile, strings.Replace(enterConfig, defaultPaths, defaultPaths+`
[tracker]
kind = "linear"
default_team = "ABC"
id_pattern = "ABC-[0-9]+"
url_template = "https://linear.app/acme/issue/{id}"
`, 1))
			if got := load(t).Tracker; got != acme {
				t.Errorf("tracker %+v", got)
			}
		})
	}
}

func TestGitHubTracker(t *testing.T) {
	f := newFixture(t)
	out := f.mustAnswer(t, answers{trackerQ: {"github.com/acme/app/issues/12#issuecomment-2"}})
	contains(t, out, "  → GitHub, issues in acme/app\n")
	contains(t, lastSummary(t, out), "\n  Tracker   GitHub, issues in acme/app\n  Branches ")
	check(t, f.ConfigFile, strings.Replace(enterConfig, defaultPaths, defaultPaths+githubTable, 1))
	if got := load(t).Tracker; got.Kind != "github" || got.DefaultRepo != "acme/app" {
		t.Errorf("tracker %+v", got)
	}
}

func TestGitHubTrackerInDropIn(t *testing.T) {
	const (
		mine   = "config.d/mine.toml"
		linear = "https://linear.app/acme/issue/ABC-12"
	)
	for name, tc := range map[string]struct {
		dropIn  string
		answers []string // nil if there's no question
		wrote   string
		wants   []string
	}{
		"all that's asked": {"kind = \"github\"\ndefault_repo = \"acme/lib\"\n", nil, "",
			[]string{"  Tracker   GitHub, issues in acme/lib\n            set in ~/.config/mh/" + mine + ": tracker.kind, tracker.default_repo\n"}},
		"only the kind": {"kind = \"github\"\n", []string{githubIssueURL}, "\n[tracker]\ndefault_repo = \"acme/app\"\n",
			[]string{trackerQ + ", or Enter to go on without one: ", "  → GitHub, issues in acme/app\n"}},
		"only the kind, and Enter": {"kind = \"github\"\n", []string{""}, "", []string{"  Tracker   GitHub\n"}},
		"another repo": {"default_repo = \"acme/lib\"\n", []string{githubIssueURL}, "\n[tracker]\nkind = \"github\"\n",
			[]string{"  → GitHub, issues in acme/lib\n", `tracker.default_repo stays "acme/lib", as `, `and not "acme/app"`}},
		"a Linear team": {"default_team = \"XY\"\n", []string{githubIssueURL}, githubTable, []string{"  → GitHub, issues in acme/app\n"}},
		"a Linear issue for the kind github": {"kind = \"github\"\n", []string{linear, ""}, "",
			[]string{`that's a Linear issue, but tracker.kind is "github" in `, mine + "; Enter goes on without one\n"}},
		"a GitHub issue for the kind linear": {"kind = \"linear\"\n", []string{githubIssueURL, ""}, "",
			[]string{`that's a GitHub issue, but tracker.kind is "linear" in `, mine + "; Enter goes on without one\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.dropIn(t, "[tracker]\n"+tc.dropIn)
			a := answers{}
			if tc.answers != nil {
				a[trackerQ] = tc.answers
			}
			out := f.mustAnswer(t, a)
			if strings.Contains(out, trackerQ) != (tc.answers != nil) {
				t.Errorf("want the question: %v\n%s", tc.answers != nil, out)
			}
			contains(t, out, tc.wants...)
			check(t, f.ConfigFile, strings.Replace(enterConfig, defaultPaths, defaultPaths+tc.wrote, 1))
			load(t)
		})
	}
}

// What config.d sets isn't written, and what differs from the URL is named.
func TestTrackerInDropIn(t *testing.T) {
	const issue = "https://linear.app/acme/issue/ABC-12"
	for name, tc := range map[string]struct {
		dropIn string
		answer string // "" if there's no question
		wrote  string // the keys in config.toml
		stays  []string
	}{
		"no tracker":         {dropIn: "kind = \"none\"\n"},
		"all that's asked":   {dropIn: "kind = \"linear\"\ndefault_team = \"XY\"\nurl_template = \"https://linear.app/other/issue/{id}\"\n"},
		"only the kind":      {"kind = \"linear\"\n", issue, "default_team, id_pattern, url_template", nil},
		"the same team":      {"kind = \"linear\"\ndefault_team = \"ABC\"\n", issue, "id_pattern, url_template", nil},
		"another team":       {"default_team = \"XY\"\n", issue, "kind, id_pattern, url_template", []string{`tracker.default_team stays "XY", as `}},
		"a wider ID pattern": {"id_pattern = \"[A-Z]+-[0-9]+\"\n", issue, "kind, default_team, url_template", []string{`tracker.id_pattern stays "[A-Z]+-[0-9]+", as `}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			mine := f.dropIn(t, "[tracker]\n"+tc.dropIn)
			a := answers{}
			if tc.answer != "" {
				a[trackerQ] = []string{tc.answer}
			}
			out := f.mustAnswer(t, a)
			if strings.Contains(out, trackerQ) != (tc.answer != "") {
				t.Errorf("want the question: %v\n%s", tc.answer != "", out)
			}
			if n := strings.Count(out, " stays "); n != len(tc.stays) {
				t.Errorf("%d keys stay, want %d:\n%s", n, len(tc.stays), out)
			}
			for _, stays := range tc.stays {
				contains(t, out, stays+mine+" sets it")
			}
			want := ""
			for _, s := range trackerSettings(acme) {
				if strings.Contains(tc.wrote, s.key) {
					want += s.key + " = \"" + s.value + "\"\n"
				}
			}
			if want != "" {
				want = "\n[tracker]\n" + want
			}
			check(t, f.ConfigFile, strings.Replace(enterConfig, defaultPaths, defaultPaths+want, 1))
			load(t)
		})
	}

	t.Run("Enter keeps it", func(t *testing.T) {
		f := newFixture(t)
		f.dropIn(t, "[tracker]\nkind = \"linear\"\n")
		out := f.mustAnswer(t, answers{trackerQ: {"https://github.com/acme/app/pull/12", ""}})
		contains(t, out, trackerQ+", or Enter to go on without one: ", "/issue/ABC-123; Enter goes on without one\n")
		lacks(t, out, "without a tracker")
		check(t, f.ConfigFile, enterConfig)
	})
}

// Without a URL, a Linear team in config.d gives the ID pattern, as with --yes.
func TestTeamInDropIn(t *testing.T) {
	const (
		xy      = "kind = \"linear\"\ndefault_team = \"XY\"\n"
		pattern = "\n[tracker]\nid_pattern = \"XY-[0-9]+\"\n"
		issue   = "https://linear.app/acme/issue/XY-12"
		first   = trackerQ + ", or Enter to go on without one: "
	)
	for name, tc := range map[string]struct {
		dropIn  string
		answers []string // from the tracker's question on
		wrote   string
		asked   int // how often the question had its first form
	}{
		"Enter":                  {xy, []string{"", "", "y"}, pattern, 1},
		"none":                   {xy, []string{"none", "", "y"}, pattern, 1},
		"Enter, twice":           {xy, []string{"", "", "n", "3", "", "y"}, pattern, 2},
		"none after a URL":       {xy, []string{issue, "", "n", "3", "none", "y"}, pattern, 1},
		"a pattern of its own":   {xy + "id_pattern = \"X.*\"\n", []string{"", "", "y"}, "", 1},
		"no team":                {"kind = \"linear\"\n", []string{"", "", "y"}, "", 1},
		"a team, but no tracker": {"default_team = \"XY\"\n", []string{"", "", "y"}, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.dropIn(t, "[tracker]\n"+tc.dropIn)
			out := f.mustRun(t, false, append(enter(3), tc.answers...)...)
			check(t, f.ConfigFile, strings.Replace(enterConfig, defaultPaths, defaultPaths+tc.wrote, 1))
			if n := strings.Count(out, first); n != tc.asked {
				t.Errorf("%q %d times, want %d:\n%s", first, n, tc.asked, out)
			}
			if tc.wrote != "" {
				contains(t, lastSummary(t, out), "            issue IDs match XY-[0-9]+\n")
			}
			interactive := load(t).Tracker
			if err := os.Remove(f.ConfigFile); err != nil {
				t.Fatal(err)
			}
			f.mustRun(t, true)
			if yes := load(t).Tracker; yes != interactive {
				t.Errorf("tracker %+v, with --yes %+v", interactive, yes)
			}
		})
	}
}

func TestBranchPrefix(t *testing.T) {
	for name, tc := range map[string]struct {
		answers  []string
		template string // "" if none is written
		message  string
	}{
		"prefix":         {[]string{"work"}, "work/{task}", "  → branches like work/fix-login\n"},
		"with a slash":   {[]string{"work/"}, "work/{task}", "  → branches like work/fix-login\n"},
		"two parts":      {[]string{"team/work"}, "team/work/{task}", "  → branches like team/work/fix-login\n"},
		"on another try": {[]string{"{nope}", "work"}, "work/{task}", "unknown variable {nope}"},
		"not for git":    {[]string{"my prefix", "work"}, "work/{task}", "git doesn't allow a branch named \"my prefix/fix-login\""},
		"only a slash":   {[]string{"/", "work"}, "work/{task}", "git doesn't allow a branch named \"/fix-login\""},
		"two slashes":    {[]string{"work//", "work"}, "work/{task}", "git doesn't allow a branch named \"work//fix-login\""},
		"none/":          {[]string{"none/"}, "none/{task}", "  → branches like none/fix-login\n"},
		"then Enter":     {[]string{"my prefix", ""}, "", "git doesn't allow a branch named"},
		"Enter":          {[]string{""}, "", "such as fix-login. With a prefix it's <prefix>/fix-login."},
		"none":           {[]string{"none"}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			out := f.mustAnswer(t, answers{prefixQ: tc.answers})
			contains(t, out, tc.message)
			want := enterConfig
			if tc.template != "" {
				want = strings.Replace(want, defaultPaths, defaultPaths+"\n[branch]\nstandalone_template = \""+tc.template+"\"\n", 1)
			} else {
				lacks(t, out, "→")
			}
			check(t, f.ConfigFile, want)
			load(t)
		})
	}

	t.Run("set in config.d", func(t *testing.T) {
		f := newFixture(t)
		mine := f.dropIn(t, "[branch]\nstandalone_template = \"x/{task}\"\n")
		out := f.mustAnswer(t, nil)
		contains(t, out, "\n  Branches  x/<task>, such as x/fix-login\n            set in ~/.config/mh/config.d/mine.toml: branch.standalone_template\n")
		lacks(t, out, prefixQ, "With a prefix", mine)
		check(t, f.ConfigFile, enterConfig)
	})
}
