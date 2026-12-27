package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// run runs mh with stdin that isn't a terminal.
func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = execute("1.2.3-test", args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func TestVersion(t *testing.T) {
	code, out, errOut := run(t, "version")
	if code != ExitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if out != "mh 1.2.3-test\n" {
		t.Errorf("stdout %q", out)
	}
}

func TestNoArgsPrintsHelp(t *testing.T) {
	code, out, _ := run(t)
	if code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "Usage:") {
		t.Errorf("expected help on stdout, got %q", out)
	}
}

func TestUsageErrors(t *testing.T) {
	testutil.Env(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unknown command", []string{"frobnicate"}, `unknown command "frobnicate"`},
		{"unknown flag", []string{"--bogus"}, "unknown flag: --bogus"},
		{"unknown subcommand flag", []string{"version", "--bogus"}, "unknown flag: --bogus"},
		{"extra args", []string{"version", "extra"}, "unknown command"},
		{"unknown group subcommand", []string{"completion", "bogus"}, `unknown command "bogus" for "mh completion"`},
		{"unknown cleanup subcommand", []string{"cleanup", "delte"}, `unknown command "delte" for "mh cleanup"`},
		{"doctor with an argument", []string{"doctor", "extra"}, "unknown command"},
		{"doctor with a bad --set", []string{"doctor", "--set", "x"}, "want key=value"},
		{"cleanup without a repo name", []string{"cleanup", "--repo", ""}, "--repo must not be empty"},
		{"cleanup delete without a name", []string{"cleanup", "delete", "--force"}, "name at least one <repo>:<branch> or --worktree"},
		{"cleanup delete without a colon", []string{"cleanup", "delete", "app"}, `"app" isn't <repo>:<branch>`},
		{"cleanup delete without a repo", []string{"cleanup", "delete", "app:b", ":b"}, `":b" isn't <repo>:<branch>`},
		{"cleanup delete without a branch", []string{"cleanup", "delete", "app:"}, `"app:" isn't <repo>:<branch>`},
		{"cleanup delete with an empty path", []string{"cleanup", "delete", "app:b", "--worktree", ""}, "--worktree must not be empty"},
		{"builtin args", []string{"completion", "bash", "extra"}, "extra"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := run(t, tc.args...)
			if code != ExitUsage {
				t.Fatalf("exit %d, want %d; stderr %q", code, ExitUsage, errOut)
			}
			if out != "" {
				t.Errorf("unexpected stdout %q", out)
			}
			if !strings.Contains(errOut, tc.want) || !strings.Contains(errOut, "--help") {
				t.Errorf("stderr %q, want it to contain %q and a --help hint", errOut, tc.want)
			}
		})
	}
}

func TestCompletionStillWorks(t *testing.T) {
	code, out, errOut := run(t, "completion", "bash")
	if code != ExitOK || !strings.Contains(out, "bash completion") {
		t.Errorf("exit %d, stderr %q, stdout starts %.80q", code, errOut, out)
	}
}

func TestSuggestion(t *testing.T) {
	_, _, errOut := run(t, "versio")
	if !strings.Contains(errOut, "Did you mean this?") || !strings.Contains(errOut, "version") {
		t.Errorf("stderr %q, want a suggestion for version", errOut)
	}
}
