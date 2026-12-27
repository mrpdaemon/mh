package doctor

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestServices(t *testing.T) {
	e, bin := setup(t, "")
	if got := in(run(), "services"); len(got) != 0 {
		t.Errorf("without services: %q", got)
	}
	sh, err := exec.LookPath("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sh, filepath.Join(bin, "sh")); err != nil {
		t.Fatal(err)
	}
	// Each of these two passes only while the other one runs too.
	both := func(own, other string) string {
		return "cd " + e.Root + " && : > " + own + " && until test -f " + other + "; do sleep 0.01; done"
	}
	write(t, e.ConfigFile, `
[services.manual]
check = "echo refused; exit 7"
[services.needed]
check = "false"
start = "serve"
[services.one]
check = "`+both("1", "2")+`"
[services.two]
check = "`+both("2", "1")+`"
[services.invalid]
check = "true"
ready_timeout = "soon"
`)
	before := testutil.Tree(t, e.Home)
	findings := run()
	wantIn(t, findings, "services",
		"warn manual: down, and it has no start command: its check failed (exit status 7: refused) [start it yourself, or set services.manual.start so that mh does]",
		"ok needed: down; mh starts it when it's needed",
		"ok one: up",
		"ok two: up",
	)
	if after := testutil.Tree(t, e.Home); len(after) != len(before) {
		t.Error("doctor wrote something")
	}
	var groups []string
	for _, f := range findings {
		if len(groups) == 0 || groups[len(groups)-1] != f.Group {
			groups = append(groups, f.Group)
		}
	}
	if got := strings.Join(groups, " "); !strings.Contains(got, "roles services hooks") {
		t.Errorf("groups = %s", got)
	}

	remove(t, filepath.Join(bin, "sh"))
	if got := line(t, run(), "services", "needed"); !strings.HasPrefix(got, "fail needed: can't be checked: services.needed.check: ") {
		t.Errorf("without sh: %s", got)
	}
}
