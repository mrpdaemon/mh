package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
)

// TestSubagentFinalReview lands a task whose reviewer is the coordinator's
// subagent. The test does what the reviewer would, and since it's the process
// above mh, it also stands in for the coordinator's harness.
func TestSubagentFinalReview(t *testing.T) {
	l := newLandRepo(t, "main")
	l.extra = strings.Replace(l.extra, `harness = "fake"`, `harness = ""`, 1)
	l.configure("")
	t.Setenv("MH_ROLE", "coordinator")
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	sessiontest.Put(t, l.taskDir, "coord", session.RoleCoordinator, os.Getpid())
	writeFile(t, filepath.Join(l.taskDir, "notes", "b.md"), "Review it all.\n")
	out := filepath.Join(l.taskDir, "notes", "final-review.md")
	files := []string{"--brief", "notes/b.md", "--out", "notes/final-review.md"}

	command := regexp.MustCompile(`(?m)^mh agent finish --out notes/final-review\.md --review [0-9a-f]{8} <<'MHEND'\n<findings>\nMHEND\n`)
	// begin starts a review and returns the command that hands in its findings.
	begin := func(earlier bool) string {
		t.Helper()
		r := mustMH(t, l.taskDir, append([]string{"agent", "begin", "reviewer"}, files...)...)
		if named := strings.Contains(r.stdout, "- Earlier findings, to read first, since the new ones replace them: "+out+"\n"); named != earlier || !strings.Contains(r.stdout, "\nReview it all.\n") {
			t.Errorf("begin names earlier findings: %v, want %v:\n%s", named, earlier, r.stdout)
		}
		finish := command.FindString(r.stdout)
		if finish == "" {
			t.Fatalf("begin printed no command to finish with:\n%s", r.stdout)
		}
		return finish
	}
	finish := func(command, findings string) result {
		t.Helper()
		return shell(t, l.taskDir, strings.Replace(command, "<findings>\n", findings, 1))
	}
	const (
		findings = "## Summary\n- Findings: 0 high, 0 medium, 0 low\n"
		open     = "notes/final-review.md has begun, but the reviewer hasn't handed in its findings"
	)

	if r := mh(t, l.taskDir, nil, append([]string{"agent", "run", "reviewer"}, files...)...); r.code != 1 || !strings.Contains(r.stderr, "load them again with mh role coordinator") {
		t.Errorf("agent run: %+v", r)
	}

	head := l.work()
	first := begin(false)
	l.refused(l.land(head), open)
	if r := finish(first, "Looks fine.\n"); r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, `no "## Summary" line`) || exists(out) {
		t.Errorf("finish without a summary: %+v", r)
	}
	l.refused(l.land(head), open)
	if r := finish(first, findings); r.code != 0 || r.stdout != "findings: "+out+"\n\n"+findings || r.stderr != "" {
		t.Fatalf("finish: %+v", r)
	}

	head = l.commit("work.txt", "one\ntwo\nthree\n", "Address the findings")
	l.refused(l.land(head), "HEAD isn't the same change")

	if r := finish(begin(true), findings); r.code != 0 {
		t.Fatalf("finish again: %+v", r)
	}
	reviewed := head
	head = l.squash("Add work")
	before := l.remote()
	l.landed(before, l.land(head), head)
	l.recorded(l.record(l.base, head, 1, head, reviewed))
	begin(true)
}
