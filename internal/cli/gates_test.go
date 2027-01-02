package cli

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// Every gated mh command refuses to run in a role's process, before it reads
// anything. So do mh task roles, rm-worktree, freeze, unfreeze, mh review add and
// refresh, and mh down, which the harness doesn't ask about.
func TestCommandsRefuseRoles(t *testing.T) {
	e := testutil.Env(t)
	if err := os.WriteFile(e.ConfigFile, []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range append(slices.Clone(gates.Always), gates.Command{"mh", "task", "roles"}, gates.Command{"mh", "task", "rm-worktree"},
		gates.Command{"mh", "task", "freeze"}, gates.Command{"mh", "task", "unfreeze"}, gates.Command{"mh", "down"}, gates.Command{"mh", "review", "refresh"}, gates.Command{"mh", "review", "add"}) {
		arg := "app"
		if slices.Contains(c, "add") {
			arg = "12"
		}
		args := append(c[1:len(c):len(c)], arg)
		for _, role := range []string{"builder", "explorer", "reviewer"} {
			t.Setenv("MH_ROLE", role)
			code, out, errOut := run(t, args...)
			want := "mh: " + strings.Join(c, " ") + " is refused for the " + role + " (MH_ROLE=" + role + "); only the coordinator does this\n"
			if code != ExitFailure || out != "" || errOut != want {
				t.Errorf("%s: exit %d, stdout %q, stderr %q, want %q", role, code, out, errOut, want)
			}
		}
		for _, role := range []string{"", "coordinator"} {
			t.Setenv("MH_ROLE", role)
			if _, _, errOut := run(t, args...); strings.Contains(errOut, "refused") {
				t.Errorf("%q: %q", role, errOut)
			}
		}
	}
}
