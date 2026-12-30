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
