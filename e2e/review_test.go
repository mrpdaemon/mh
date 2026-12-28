package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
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

// TestHarnessHelper runs mh as a harness does that starts each command through a
// detached copy of itself, which ends with the command.
func TestHarnessHelper(t *testing.T) {
	l := newLandRepo(t, "main")
	l.extra = strings.Replace(l.extra, `harness = "fake"`, `harness = ""`, 1)
	l.configure("")
	t.Setenv("MH_ROLE", "coordinator")
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	sessiontest.Put(t, l.taskDir, "coord", session.RoleCoordinator, os.Getpid())
	writeFile(t, filepath.Join(l.taskDir, "notes", "b.md"), "Review it all.\n")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := func(command string) string {
		t.Helper()
		cmd := exec.Command(self)
		cmd.Dir = l.taskDir
		cmd.Env = append(os.Environ(), harnessVar+"="+command)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", command, err, out)
		}
		return string(out)
	}

	// Without more to run, the shell would replace itself with mh in both cases.
	for name, format := range map[string]string{"shell": "%s; exit $?", "direct": "exec %s"} {
		helper(fmt.Sprintf(format, "mh agent begin reviewer --brief notes/b.md --out notes/"+name+".md"))
		if r := mustMH(t, l.taskDir, "task", "status", "--json"); !regexp.MustCompile(`"out": "notes/` + name + `\.md",[^}]*"state": "running"`).MatchString(r.stdout) {
			t.Errorf("%s: the review isn't running:\n%s", name, r.stdout)
		}
	}
	if out := helper("mh task roles --role builder.model=haiku; exit $?"); !strings.Contains(out, session.RolesNotice) {
		t.Errorf("the coordinator isn't recognized:\n%s", out)
	}
}

// TestFxSubagentReview runs a review as an fx subagent does: fx starts each command
// through a helper that ends with it, and mh has no record of fx's session.
func TestFxSubagentReview(t *testing.T) {
	e := testutil.Env(t)
	fx := harnessBinary(t, t.TempDir(), "fx")
	dir := filepath.Join(terminalSetup(t, e, "kind = \"terminal\"\n[roles]\ncoordinator.harness = \"fx\"\nreviewer.harness = \"fx\""), "t1")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	writeFile(t, filepath.Join(dir, "notes", "b.md"), "Review it all.\n")
	out := filepath.Join(dir, "notes", "review.md")
	file := func(name string) string { return filepath.Join(e.Root, name) }

	const begin = "mh agent begin reviewer --brief notes/b.md --out notes/review.md"
	logged := func(command, name string) string {
		return command + " > " + file(name) + " 2>&1; echo exit $? >> " + file(name) + "\n"
	}
	writeFile(t, file("marker"), "")
	coordinator := exec.Command(fx, "$mh-new-task")
	coordinator.Dir = dir
	coordinator.Env = append(os.Environ(), "MH_ROLE=coordinator", "MH_TASK_DIR="+dir, helperVar+"=1", harnessVar+"="+
		logged(begin, "begin")+
		"while [ -e "+file("marker")+" ]; do sleep 0.05; done\n"+ // ends with the test's folder too
		logged("sh "+file("finish.sh"), "finish")+
		logged("mh task roles --role builder.effort=low", "roles")+
		logged(begin, "again"))
	coordinator.Stderr = os.Stderr
	if err := coordinator.Start(); err != nil {
		t.Fatal(err)
	}
	end := func() { _ = coordinator.Process.Kill(); _ = coordinator.Wait() }
	t.Cleanup(end)
	reads := func(state string) {
		t.Helper()
		if r := mustMH(t, dir, "task", "status", "--json"); !regexp.MustCompile(`"out": "notes/review\.md",[^}]*"state": "` + state + `"`).MatchString(r.stdout) {
			t.Errorf("the review isn't %s:\n%s", state, r.stdout)
		}
	}

	begun := waitFile(t, file("begin"), "exit 0\n")
	reads("running")
	finish := regexp.MustCompile(`(?m)^mh agent finish --out notes/review\.md --review [0-9a-f]{8} <<'MHEND'\n<findings>\nMHEND\n`).FindString(begun)
	if finish == "" {
		t.Fatalf("begin printed no command to finish with:\n%s", begun)
	}
	const findings = "## Summary\n- Findings: 0 high, 0 medium, 0 low\n"
	writeFile(t, file("finish.sh"), strings.Replace(finish, "<findings>\n", findings, 1))
	if err := os.Remove(file("marker")); err != nil {
		t.Fatal(err)
	}
	waitFile(t, file("finish"), "exit 0\n")
	if b, err := os.ReadFile(out); err != nil || string(b) != findings {
		t.Errorf("findings = %q, %v", b, err)
	}

	// fx itself changes the roles, and mh recognizes it by its process.
	if got := waitFile(t, file("roles"), "exit "); !strings.Contains(got, session.RolesNotice) || !strings.HasSuffix(got, "exit 0\n") {
		t.Errorf("the coordinator isn't recognized:\n%s", got)
	}

	if again := waitFile(t, file("again"), "exit 0\n"); !strings.Contains(again, "\n- Earlier findings, to read first, since the new ones replace them: "+out+"\n") {
		t.Errorf("the second round doesn't name the findings:\n%s", again)
	}
	reads("running")
	var pids []int
	evs := readEvents(t, dir)
	if got := slices.DeleteFunc(eventTypes(evs), func(s string) bool { return !strings.HasPrefix(s, "run.") }); !slices.Equal(got, []string{events.RunStarted, events.RunFinished, events.RunStarted}) {
		t.Errorf("events %q", got)
	}
	for _, ev := range evs {
		if ev.Type == events.RunStarted {
			var d events.RunStartedData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				t.Fatal(err)
			}
			pids = append(pids, d.PID)
		}
	}
	if want := []int{coordinator.Process.Pid, coordinator.Process.Pid}; !slices.Equal(pids, want) {
		t.Errorf("the reviews run in processes %v, want fx's, %v", pids, want)
	}
	end()
	reads("interrupted")
	if recs, err := session.All(dir); err != nil || len(recs) > 0 {
		t.Errorf("session records: %+v, %v", recs, err)
	}
}
