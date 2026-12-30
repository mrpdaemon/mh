package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestGitHubIssueReferences(t *testing.T) {
	for _, tc := range []struct{ name, tracker, issue string }{
		{"no tracker", "[tracker]\nkind = \"none\"\n", ""},
		{"linear", "[tracker]\nkind = \"linear\"\ndefault_team = \"ABC\"\nid_pattern = \"ABC-[0-9]+\"\nurl_template = \"https://linear.app/acme/issue/{id}\"\n", "ABC-7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testutil.Env(t)
			tasks := filepath.Join(e.Root, "tasks")
			app := testutil.Clone(t, testutil.Origin(t))
			writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n"+tc.tracker+"[repos.app]\npath = \""+app+"\"\n")

			url := "https://github.com/acme/widgets/issues/12"
			args := []string{"task", "new", "t1", "--repos", "app", "--no-run", "--from", url}
			if tc.issue != "" {
				args = append(args, "--issue", tc.issue)
			}
			mustMH(t, e.Root, args...)

			wantIssues := "acme/widgets#12"
			if tc.issue != "" {
				wantIssues = tc.issue + ", acme/widgets#12"
			}
			if status := mustMH(t, e.Root, "task", "status", "t1").stdout; !strings.Contains(status, "issues:       "+wantIssues+"\n") {
				t.Errorf("status:\n%s", status)
			}
			for _, hint := range []string{url, "ACME/WIDGETS#12"} {
				out := mustMH(t, e.Root, "task", "resolve", hint).stdout
				if !strings.HasPrefix(out, "found\n") || !strings.Contains(out, "t1\t"+filepath.Join(tasks, "t1")) {
					t.Errorf("resolve %q:\n%s", hint, out)
				}
			}
		})
	}
}

func TestIssuesOfTwoTrackers(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n"+
		"[tracker]\nkind = \"linear\"\nid_pattern = \"ABC-[0-9]+\"\nurl_template = \"https://linear.app/acme/issue/{id}\"\n"+
		"[trackers.other]\nkind = \"linear\"\nid_pattern = \"XY-[0-9]+\"\nurl_template = \"https://linear.app/other/issue/{id}\"\n"+
		"[trackers.github]\nkind = \"none\"\n"+ // its default id_pattern would match web-2 and DEF-1
		"[repos.app]\npath = \""+app+"\"\n")

	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run", "--from", "https://linear.app/other/issue/XY-7/fix-login")
	mustMH(t, e.Root, "task", "new", "t2", "--repos", "app", "--no-run", "--from", "abc-7")
	mustMH(t, e.Root, "task", "new", "xy-20-export", "--repos", "app", "--no-run")
	mustMH(t, e.Root, "task", "new", "web-2", "--repos", "app", "--no-run")
	mustMH(t, e.Root, "task", "add-issue", "web-2", "ABC-10")
	mustMH(t, e.Root, "task", "add-issue", "t1", "ABC-8", "xy-8", "acme/widgets#12")
	// Without a task's name, the first argument has to count as an issue.
	mustMH(t, filepath.Join(tasks, "t2"), "task", "add-issue", "https://linear.app/other/issue/XY-9")

	for name, want := range map[string]string{"t1": "XY-7, ABC-8, XY-8, acme/widgets#12", "t2": "ABC-7, XY-9", "web-2": "ABC-10"} {
		if status := mustMH(t, e.Root, "task", "status", name).stdout; !strings.Contains(status, "issues:       "+want+"\n") {
			t.Errorf("status of %s, want issues %s:\n%s", name, want, status)
		}
	}
	for hint, name := range map[string]string{
		"xy-7":                                "t1",
		"https://linear.app/other/issue/XY-8": "t1",
		"ABC-8":                               "t1",
		"https://linear.app/acme/issue/ABC-7": "t2",
		"XY-9":                                "t2",
		"XY-20":                               "xy-20-export",
	} {
		if out := mustMH(t, e.Root, "task", "resolve", hint).stdout; !strings.HasPrefix(out, "found\n") || !strings.Contains(out, name+"\t"+filepath.Join(tasks, name)) {
			t.Errorf("resolve %q, want %s:\n%s", hint, name, out)
		}
	}

	r := mh(t, e.Root, nil, "task", "add-issue", "t1", "DEF-1")
	if r.code != 2 || !strings.Contains(r.stderr, `"DEF-1" is not an issue: use an ID matching tracker.id_pattern ("ABC-[0-9]+") or trackers.other.id_pattern ("XY-[0-9]+"), a tracker issue URL, or `) {
		t.Errorf("an ID of no tracker: exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestShortGitHubIssues(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	write := func(trackers string) {
		writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n"+trackers+"[repos.app]\npath = \""+app+"\"\n")
	}
	refuses := func(code int, want string, args ...string) {
		t.Helper()
		if r := mh(t, e.Root, nil, args...); r.code != code || !strings.Contains(r.stderr, want) {
			t.Errorf("mh %q: exit %d, stderr %q; want exit %d and %q", args, r.code, r.stderr, code, want)
		}
	}
	hasIssues := func(name, want string) {
		t.Helper()
		if status := mustMH(t, e.Root, "task", "status", name).stdout; !strings.Contains(status, "issues:       "+want+"\n") {
			t.Errorf("status of %s, want issues %s:\n%s", name, want, status)
		}
	}

	const github = "[tracker]\nkind = \"github\"\ndefault_repo = \"acme/app\"\n"
	write(github)
	mustMH(t, e.Root, "task", "new", "fix-login", "--repos", "app", "--no-run", "--issue", "#12")
	mustMH(t, e.Root, "task", "new", "other", "--repos", "app", "--no-run", "--from", "#13")
	mustMH(t, e.Root, "task", "add-issue", "other", "#14")
	// Without a task's name, the first argument has to count as an issue.
	mustMH(t, filepath.Join(tasks, "other"), "task", "add-issue", "#15", "acme/lib#1")
	hasIssues("fix-login", "acme/app#12")
	hasIssues("other", "acme/app#13, acme/app#14, acme/app#15, acme/lib#1")
	for hint, name := range map[string]string{"#12": "fix-login", "#15": "other"} {
		if out := mustMH(t, e.Root, "task", "resolve", hint).stdout; !strings.HasPrefix(out, "found\n") || !strings.Contains(out, name+"\t"+filepath.Join(tasks, name)) {
			t.Errorf("resolve %q, want %s:\n%s", hint, name, out)
		}
	}
	refuses(2, `"ABC-1" is not an issue: use a GitHub issue as owner/repo#12, #12 or its URL`, "task", "add-issue", "other", "ABC-1")

	write(github + "[trackers.lib]\nkind = \"github\"\ndefault_repo = \"acme/lib\"\n")
	const both = `"#12" could be acme/app#12 (tracker.default_repo) or acme/lib#12 (trackers.lib.default_repo): write the issue in full`
	refuses(1, both, "task", "resolve", "#12")
	refuses(2, both, "task", "add-issue", "other", "#12")

	for _, trackers := range []string{"", "[tracker]\nkind = \"github\"\n"} {
		write(trackers)
		const full = `"#12" needs a default repo: write the issue in full, as 'owner/repo#12', or set default_repo`
		refuses(2, full, "task", "new", "refused", "--repos", "app", "--no-run", "--issue", "#12")
		refuses(1, full, "task", "resolve", "#12")
		refuses(1, full, "task", "status", "#12")
		refuses(2, full, "task", "add-issue", "#12")
		refuses(2, full, "task", "add-issue", "other", "#12")
	}
	if exists(filepath.Join(tasks, "refused")) {
		t.Error("a refused mh task new left a task folder")
	}
	mustMH(t, e.Root, "task", "new", "free-text", "--repos", "app", "--no-run", "--from", "#12")
	if status := mustMH(t, e.Root, "task", "status", "free-text").stdout; strings.Contains(status, "issues:") {
		t.Errorf("--from without a default repo recorded an issue:\n%s", status)
	}
}
