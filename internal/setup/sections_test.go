package setup

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// headings returns the headings in out.
func headings(out string) string {
	return strings.Join(regexp.MustCompile(`(?m)^(?:\d/\d  )?(?:Folders and repos|What each role runs on|Issue tracker|Branch names|Repos|Summary)$`).FindAllString(out, -1), ", ")
}

// lastSummary returns the last summary in out, up to the question.
func lastSummary(t *testing.T, out string) string {
	t.Helper()
	i := strings.LastIndex(out, "\nSummary\n\n")
	if i < 0 {
		t.Fatalf("no summary:\n%s", out)
	}
	summary, _, _ := strings.Cut(out[i:], writeQuestion)
	return summary
}

func TestSummary(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "app")
	f.repo(t, "ghtool")
	out := f.mustAnswer(t, answers{
		"Repos in ": {"all"}, changeQ: {"reviewer"}, "Reviewer's model": {"2"}, "Reviewer's effort": {"high"},
		trackerQ: {"https://linear.app/acme/issue/ABC-12/fix-login"}, prefixQ: {"work"},
	})
	if got, want := headings(out), "1/4  Folders and repos, 2/4  What each role runs on, 3/4  Issue tracker, 4/4  Branch names, Summary"; got != want {
		t.Errorf("headings %q, want %q\n%s", got, want, out)
	}
	contains(t, out, "\n1/4  Folders and repos\nCode folder [~/Code]: Tasks folder [~/Code/tasks]: ")
	const want = `
Summary

  Folders   code ~/Code, tasks ~/Code/tasks
  Repos     app, ghtool
  Roles     in the new default profile "default"

  ROLE         HARNESS      MODEL          EFFORT
  coordinator  claude-code  default        default        leads and talks to you
  builder      claude-code  coordinator's  coordinator's  writes the code
  explorer     claude-code  coordinator's  coordinator's  reads code for others
  reviewer     agy          gemini-4-neon  high           independent check

  Tracker   Linear, team ABC, issue links like https://linear.app/acme/issue/ABC-12
            issue IDs match ABC-[0-9]+
            for more teams, run mh config set tracker.id_pattern <pattern>
  Branches  work/<task>, such as work/fix-login

  Files     ~/.config/mh/config.toml (new)
            ~/.config/mh/config.d/repos.toml (new)

`
	if got := lastSummary(t, out); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	load(t)
}

// What config.d sets isn't asked. A section without a question isn't shown or counted.
func TestSections(t *testing.T) {
	const (
		folders = "[paths]\ncode_dir = \"~/Code\"\ntasks_dir = \"~/tasks\"\n"
		profile = "[roles]\nprofile = \"main\"\n[profiles.main.roles]\ncoordinator.harness = \"agy\"\nreviewer = { harness = \"fx\", model = \"example/plain\" }\n"
		noIssue = "[tracker]\nkind = \"none\"\n"
		branch  = "[branch]\nstandalone_template = \"x/{task}\"\n"
		mine    = "set in ~/.config/mh/config.d/mine.toml: "
	)
	for _, tc := range []struct {
		name, dropIn string
		repo         bool
		headings     string
		wants, lacks []string
	}{
		{
			name: "one folder", dropIn: "[paths]\ncode_dir = \"~/Code\"\n",
			headings: "1/4  Folders and repos, 2/4  What each role runs on, 3/4  Issue tracker, 4/4  Branch names",
			wants:    []string{"/mine.toml: ~/Code\nTasks folder [~/Code/tasks]: ", mine + "paths.code_dir\n"}, lacks: []string{"Code folder ["},
		},
		{
			name: "the folders, with a repo", dropIn: folders + noIssue, repo: true,
			headings: "1/3  Folders and repos, 2/3  What each role runs on, 3/3  Branch names",
			wants:    []string{"/mine.toml: ~/Code\n", "/mine.toml: ~/tasks\n", "Repos in ", "  Tracker   none\n            " + mine + "tracker.kind\n"},
			lacks:    []string{"folder [", "tracker.kind is already"},
		},
		{
			name: "the folders, without a repo", dropIn: folders + branch,
			headings: "1/2  What each role runs on, 2/2  Issue tracker",
			wants:    []string{"No unregistered repos in ", "code ~/Code, tasks ~/tasks\n            " + mine + "paths.code_dir, paths.tasks_dir\n"},
			lacks:    []string{"already set in"},
		},
		{
			name: "one section left", dropIn: folders + profile + noIssue, headings: "Branch names",
			// No harness is read, so mh can't tell that the model has no efforts.
			wants: []string{"\n  reviewer     fx       example/plain  default  independent check\n"}, lacks: []string{"already set in", "1/1"},
		},
		{
			name: "none left", dropIn: folders + profile + noIssue + branch, wants: []string{"until you confirm at the end.\nNo unregistered repos"}, lacks: []string{"already set in"},
		},
		{
			name: "the tracker's kind", dropIn: folders + profile + branch + "[tracker]\nkind = \"linear\"\ndefault_team = \"XY\"\n",
			headings: "Issue tracker", wants: []string{"tracker.kind is already set in ", "/mine.toml: linear\n", "Linear, team XY\n", mine + "tracker.kind, tracker.default_team\n"},
			lacks: []string{"default_team is already"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.repo {
				f.repo(t, "app")
			}
			f.dropIn(t, tc.dropIn)
			out := f.mustAnswer(t, nil)
			want := strings.TrimPrefix(tc.headings+", Summary", ", ")
			if got := headings(out); got != want {
				t.Errorf("headings %q, want %q\n%s", got, want, out)
			}
			contains(t, out, tc.wants...)
			lacks(t, out, tc.lacks...)
			load(t)
		})
	}

	t.Run("a no with none left", func(t *testing.T) {
		f := newFixture(t)
		f.dropIn(t, folders+profile+noIssue+branch)
		out, err := f.run(false, "n")
		if err == nil || err.Error() != "nothing was written" {
			t.Errorf("err = %v", err)
		}
		lacks(t, out, "Section to change")
		check(t, f.ConfigFile, "")
	})
}

// After a no, each section can be changed, and proposes what was answered before.
func TestGoBack(t *testing.T) {
	const (
		issue   = "https://linear.app/acme/issue/ABC-12"
		linear  = "\n[tracker]\nkind = \"linear\"\ndefault_team = \"ABC\"\nid_pattern = \"ABC-[0-9]+\"\nurl_template = \"https://linear.app/acme/issue/{id}\"\n"
		prefix  = "\n[branch]\nstandalone_template = \"work/{task}\"\n"
		sectQ   = "Section to change (1-4), or Enter to stop without writing: "
		app     = "[repos.app]\nkind = \"git\"\n"
		changed = "\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nreviewer = { harness = \"agy\", model = \"gemini-4-neon\", effort = \"high\" }\n"
	)
	first := []string{"", "", "app", "", issue, "work", "n"} // the answers to all four sections, and a no
	all := defaultPaths + linear + prefix
	other := strings.ReplaceAll(strings.ReplaceAll(linear, "ABC", "XY"), "acme", "other")
	for _, tc := range []struct {
		name    string
		answers []string // after first
		config  string   // what comes before the profile
		profile string   // defaultProfile's roles if empty
		repos   string
		wants   []string // after first
		summary []string
	}{
		{
			name: "Enter keeps the folders and repos", answers: []string{"1", "", "", "", "y"}, config: all, repos: app,
			wants: []string{sectQ + "\n1/4  Folders and repos\nCode folder [~/Code]: ", "Numbers or names to register, all, or none [app]: "},
		},
		{
			name: "no repos", answers: []string{"1", "", "", "none", "y"}, config: all, summary: []string{"  Repos     none to register\n"},
		},
		{
			name: "another code folder", answers: []string{"1", "~/src", "", "", "y"},
			config: strings.Replace(all, "~/Code", "~/src", 1), wants: []string{"Tasks folder [~/src/tasks]: ", "Numbers or names to register, or all [none]: "},
			summary: []string{"code ~/src, tasks ~/src/tasks\n", "none to register"},
		},
		{
			name: "a code folder without repos", answers: []string{"1", "~/empty", "", "y"},
			config: strings.Replace(all, "~/Code", "~/empty", 1), summary: []string{"none to register"},
		},
		{
			name: "the tasks folder, twice", answers: []string{"1", "", "~/a", "", "n", "1", "", "", "", "y"},
			config: strings.Replace(all, "{code_dir}/tasks", "~/a", 1), repos: app, wants: []string{"Tasks folder [~/a]: "},
		},
		{
			name: "a role, twice", answers: []string{"2", "reviewer", "", "gemini-4-neon", "low", "", "n", "2", "reviewer", "", "", "high", "", "y"},
			config: all, profile: changed, repos: app, summary: []string{"  reviewer     agy          gemini-4-neon  high           independent check\n"},
		},
		{
			name: "Enter keeps the tracker", answers: []string{"3", "", "y"}, config: all, repos: app,
			wants:   []string{"\n3/4  Issue tracker\nPaste the URL of any issue, none for no tracker, or Enter to keep Linear, team ABC: "},
			summary: []string{"https://linear.app/acme/issue/ABC-12\n"},
		},
		{
			name: "another tracker", answers: []string{"3", "ABC-12", "https://linear.app/other/issue/XY-3", "y"}, config: defaultPaths + other + prefix, repos: app,
			wants:   []string{"/issue/ABC-123; Enter keeps Linear, team ABC\n"},
			summary: []string{"Linear, team XY, issue links like https://linear.app/other/issue/XY-3\n", "XY-[0-9]+\n"},
		},
		{
			name: "from Linear to GitHub", answers: []string{"3", githubIssueURL, "y"}, config: defaultPaths + githubTable + prefix, repos: app,
			wants:   []string{"  → GitHub, issues in acme/app\n"},
			summary: []string{"  Tracker   GitHub, issues in acme/app\n  Branches "},
		},
		{
			name: "to GitHub and back", answers: []string{"3", githubIssueURL, "n", "3", issue, "y"}, config: all, repos: app,
			wants: []string{"Paste the URL of any issue, none for no tracker, or Enter to keep GitHub, issues in acme/app: "},
		},
		{
			name: "Enter keeps GitHub", answers: []string{"3", githubIssueURL, "n", "3", "ABC-12", "", "y"}, config: defaultPaths + githubTable + prefix, repos: app,
			wants: []string{"/issue/ABC-123; Enter keeps GitHub, issues in acme/app\n"},
		},
		{
			name: "from GitHub to no tracker", answers: []string{"3", githubIssueURL, "n", "3", "none", "y"}, config: defaultPaths + prefix, repos: app,
			summary: []string{"  Tracker   none\n"},
		},
		{
			name: "no tracker, then one again", answers: []string{"3", "none", "n", "3", issue, "y"}, config: all, repos: app,
			wants: []string{"  → no tracker\n", "  Tracker   none\n", "Paste the URL of any issue, or Enter for no tracker: "},
		},
		{
			name: "no tracker", answers: []string{"3", "none", "y"}, config: defaultPaths + prefix, repos: app, summary: []string{"  Tracker   none\n"},
		},
		{
			name: "Enter keeps the prefix", answers: []string{"4", "", "y"}, config: all, repos: app,
			wants: []string{"Prefix, none for no prefix, or Enter for work: "}, summary: []string{"work/fix-login"},
		},
		{
			name: "no prefix", answers: []string{"4", "none", "y"}, config: defaultPaths + linear, repos: app,
			wants: []string{"  → branches like fix-login\n"}, summary: []string{"  Branches  <task>, such as fix-login\n"},
		},
		{
			name: "other answers than a section", answers: []string{"5", "0", "x", "4", "team/a", "y"}, config: strings.Replace(all, "work/", "team/a/", 1), repos: app,
			wants: []string{`"5" isn't the number of a section (1-4)`, `"0" isn't`, `"x" isn't`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.repo(t, "app")
			testutil.Git(t, f.Root, "init", "--quiet", filepath.Join(f.Home, "src", "tool"))
			out := f.mustRun(t, false, append(slices.Clone(first), tc.answers...)...)
			profile := defaultProfile
			if tc.profile != "" {
				profile = "\n[roles]\nprofile = \"default\"\n" + tc.profile
			}
			check(t, f.ConfigFile, header+tc.config+profile)
			check(t, f.reposFile, tc.repos)
			_, again, _ := strings.Cut(out, sectQ)
			contains(t, sectQ+again, tc.wants...)
			contains(t, lastSummary(t, out), tc.summary...)
			lacks(t, again, "moves into the profile", "reading agy's")
			load(t)
		})
	}

	t.Run("Enter stops", func(t *testing.T) {
		f := newFixture(t)
		f.repo(t, "app")
		for _, answers := range [][]string{{""}, {"3", "", "n", ""}} {
			out, err := f.run(false, append(slices.Clone(first), answers...)...)
			if err == nil || err.Error() != "nothing was written" {
				t.Errorf("err = %v\n%s", err, out)
			}
			check(t, f.ConfigFile, "")
			check(t, f.reposFile, "")
		}
	})
}

// With a tracker in config.d, none only removes what was answered.
func TestGoBackTrackerInDropIn(t *testing.T) {
	f := newFixture(t)
	f.dropIn(t, "[tracker]\nkind = \"linear\"\n")
	out := f.mustRun(t, false, "", "", "", "https://linear.app/acme/issue/ABC-12", "", "n", "3", "none", "y")
	contains(t, out, "Paste the URL of any issue, none to go without one, or Enter to keep Linear, team ABC: ", "  → Linear, as config.d sets it\n")
	check(t, f.ConfigFile, enterConfig)

	f = newFixture(t)
	f.dropIn(t, "[tracker]\nkind = \"github\"\n")
	out = f.mustRun(t, false, "", "", "", githubIssueURL, "", "n", "3", "none", "y")
	contains(t, out, "or Enter to keep GitHub, issues in acme/app: ", "  → GitHub, as config.d sets it\n")
	check(t, f.ConfigFile, enterConfig)
}

// An existing config without a default profile gets the roles, the repos and the summary.
func TestGoBackExistingConfig(t *testing.T) {
	const cfg = "# mine\n[branch]\nstandalone_template = \"me/{task}\"\n[roles.reviewer]\nharness = \"claude-code\"\n"
	f := newFixture(t)
	f.repo(t, "app")
	f.dropIn(t, "[profiles.default.roles]\nbuilder.effort = \"low\"\n")
	write(t, f.ConfigFile, cfg)
	out, err := f.run(false, "main", "", "app", "n", "")
	if err == nil || err.Error() != "nothing was written" {
		t.Errorf("err = %v\n%s", err, out)
	}
	check(t, f.ConfigFile, cfg)
	check(t, f.reposFile, "")

	out = f.mustRun(t, false, "main", "", "app", "n", "1", "own", "", "n", "1", "", "reviewer", "agy", "", "", "n", "2", "", "y")
	if got, want := headings(out), "1/2  What each role runs on, 2/2  Repos, Summary, 1/2  What each role runs on, Summary, 1/2  What each role runs on, Summary, 2/2  Repos, Summary"; got != want {
		t.Errorf("headings %q, want %q", got, want)
	}
	contains(t, out, "Section to change (1-2), or", "Name of the new default profile [default-2]: ", "Name of the new default profile [main]: ", "Name of the new default profile [own]: ")
	for _, once := range []string{"a profile named default exists already", "roles.reviewer.harness = "} {
		if n := strings.Count(out, once); n != 1 {
			t.Errorf("%q %d times:\n%s", once, n, out)
		}
	}
	summary := lastSummary(t, out)
	contains(t, summary, "  Repos     app\n", `in the new default profile "own"`+"\n", "independent check\n", "  Branches  me/<task>, such as me/fix-login\n\n",
		"  Files     ~/.config/mh/config.toml (changed as below)\n            ~/.config/mh/config.d/repos.toml (new)\n\n"+f.ConfigFile+" (- removed, + added):\n\n  - [roles.reviewer]\n")
	check(t, f.reposFile, "[repos.app]\nkind = \"git\"\n")
	if c := load(t); c.Roles.Profile != "own" || c.Profiles["own"].Roles["reviewer"]["harness"] != "agy" || c.Profiles["main"] != nil {
		t.Errorf("default profile %q, %+v", c.Roles.Profile, c.Profiles)
	}
}

// The wizard's only section has no number, but can still be changed.
func TestGoBackToTheOnlySection(t *testing.T) {
	f := newFixture(t)
	write(t, f.ConfigFile, "# mine\n")
	out := f.mustRun(t, false, "", "n", "1", "reviewer", "claude-code", "", "", "", "y")
	if got, want := headings(out), "What each role runs on, Summary, What each role runs on, Summary"; got != want {
		t.Errorf("headings %q, want %q\n%s", got, want, out)
	}
	contains(t, out, "Section to change (1), or Enter", "No unregistered repos in ")
	f.wrote(t, profileOf("claude-code", "", "", "claude-code"))
}

// The summary has all that a run without tmux writes, and the reviewer's note.
func TestSummaryNotes(t *testing.T) {
	for _, yes := range []bool{true, false} {
		t.Run(fmt.Sprintf("yes %v", yes), func(t *testing.T) {
			f := newFixture(t)
			f.path, f.withoutTmux = []string{"claude", "fx"}, true
			out := f.mustRun(t, yes, enter(questions)...)
			contains(t, lastSummary(t, out), "  Runner    the terminal, without tmux\n", "independent check\n\n  mh has no read-only arguments for fx,")
		})
	}
}

// run_as and permissions move into a new file, whose text isn't shown.
func TestSummaryRunModes(t *testing.T) {
	const dropIn = "[roles.builder]\nrun_as = \"process\"\npermissions = \"auto\"\n[roles.reviewer]\npermissions = \"full\"\n"
	for _, yes := range []bool{true, false} {
		t.Run(fmt.Sprintf("yes %v", yes), func(t *testing.T) {
			f := newFixture(t)
			f.dropIn(t, dropIn)
			out := f.mustRun(t, yes, enter(questions)...)
			contains(t, lastSummary(t, out), "independent check\n\n  builder: run_as process, permissions auto\n  reviewer: permissions full\n\n  Tracker ")
			f.wrote(t, "\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nbuilder = { run_as = \"process\", permissions = \"auto\" }\n"+
				"reviewer = { harness = \"agy\", permissions = \"full\" }\n")
		})
	}
}
