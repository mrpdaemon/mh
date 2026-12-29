package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// stubServices adds services to the config: "a", whose process writes its PID to
// the file it returns, and "broken", which ends at once. They run in the
// background, and the test's cleanup stops a.
func stubServices(t *testing.T, e *testutil.Environment) (pidFile string) {
	t.Helper()
	pidFile = filepath.Join(e.Root, "a.pid")
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+`
[runner]
kind = "terminal"
[services.a]
check = 'read -r pid < "`+pidFile+`" && kill -0 "$pid"'
start = 'echo $$ > "`+pidFile+`"; exec sleep 100'
ready_timeout = "20s"
max_parallel = 0
[services.broken]
check = "echo refused; exit 7"
start = "echo first; echo no such model; exit 3"
`)
	t.Setenv("MH_TEST_AS_MH", "1")
	t.Cleanup(func() {
		if code, _, errOut := run(t, "service", "stop", "a"); code != ExitOK {
			t.Errorf("stopping a: exit %d, %s", code, errOut)
		}
	})
	return pidFile
}

func TestService(t *testing.T) {
	e := testutil.Env(t)
	pidFile := stubServices(t, e)
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"[services.manual]\ncheck = \"true\"\n")

	list := func(want string) {
		t.Helper()
		code, out, errOut := run(t, "service", "list")
		out = regexp.MustCompile(`  +`).ReplaceAllString(out, "  ") // the PID's width varies
		if code != ExitOK || out != want || errOut != "" {
			t.Errorf("list: exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
		}
	}
	list(`SERVICE  STATE  STARTED BY  MAX PARALLEL
a  down  -  no limit
broken  down  -  1
manual  up  not mh  1
`)

	// a starts before the failure, and manual isn't looked at after it.
	code, out, errOut := run(t, "service", "start", "manual", "broken", "a", "a")
	want := `mh: starting a; its output is in ~/.local/state/mh/services/a/log
mh: a is up after Ns
mh: starting broken; its output is in ~/.local/state/mh/services/broken/log
mh: broken ended before it was ready: its check failed (exit status 7: refused). Its output is in ~/.local/state/mh/services/broken/log. It ends with:
  first
  no such model
`
	errOut = regexp.MustCompile(`after \d+s`).ReplaceAllString(errOut, "after Ns")
	if code != ExitFailure || out != "" || errOut != want {
		t.Errorf("start: exit %d, stdout %q, stderr:\n%s\nwant:\n%s", code, out, errOut, want)
	}
	if code, _, errOut := run(t, "service", "start", "manual", "a"); code != ExitOK || errOut != "mh: a is already up\nmh: manual is already up\n" {
		t.Errorf("start again: exit %d, stderr %q", code, errOut)
	}

	pidText, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(pidText)))
	list(`SERVICE  STATE  STARTED BY  MAX PARALLEL
a  up  mh (PID ` + strconv.Itoa(pid) + `)  no limit
broken  down  -  1
manual  up  not mh  1
`)
	code, out, errOut = run(t, "service", "list", "--json")
	var infos []serviceInfo
	if err := json.Unmarshal([]byte(out), &infos); err != nil || code != ExitOK || errOut != "" {
		t.Fatalf("list --json: exit %d, %v, stderr %q, stdout %s", code, err, errOut, out)
	}
	if want := []serviceInfo{
		{Name: "a", State: "up", StartedByMh: true, PID: pid},
		{Name: "broken", State: "down", MaxParallel: 1, Failure: "exit status 7: refused"},
		{Name: "manual", State: "up", MaxParallel: 1},
	}; !reflect.DeepEqual(infos, want) {
		t.Errorf("list --json = %+v\nwant %+v", infos, want)
	}

	for _, tt := range []struct {
		name        string
		code        int
		out, errOut string
	}{
		{"a", ExitOK, "stopped a\n", "mh: stopping a (PID " + strconv.Itoa(pid) + ")\n"},
		{"a", ExitOK, "a isn't running\n", ""},
		{"manual", ExitFailure, "", "mh: manual is running, but mh didn't start it, so stop it yourself\n"},
	} {
		if code, out, errOut := run(t, "service", "stop", tt.name); code != tt.code || out != tt.out || errOut != tt.errOut {
			t.Errorf("stop %s: exit %d, stdout %q, stderr %q", tt.name, code, out, errOut)
		}
	}
}

func TestServiceArguments(t *testing.T) {
	e := testutil.Env(t)
	if code, out, _ := run(t, "service", "list"); code != ExitOK || out != "no services are configured\n" {
		t.Errorf("list without services: exit %d, %q", code, out)
	}
	if code, out, _ := run(t, "service", "list", "--json"); code != ExitOK || out != "[]\n" {
		t.Errorf("list --json without services: exit %d, %q", code, out)
	}
	if code, _, errOut := run(t, "service", "start", "a"); code != ExitFailure || errOut != "mh: unknown service \"a\"; no services are configured ("+e.ConfigFile+")\n" {
		t.Errorf("start without services: exit %d, stderr %q", code, errOut)
	}

	pidFile := stubServices(t, e)
	for _, args := range [][]string{{"start", "a", "nope"}, {"stop", "nope"}} {
		code, _, errOut := run(t, append([]string{"service"}, args...)...)
		if code != ExitFailure || errOut != "mh: unknown service \"nope\"; configured: a, broken ("+e.ConfigFile+")\n" {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
	if _, err := os.Stat(pidFile); err == nil {
		t.Error("a was started although another name is unknown")
	}
	for _, args := range [][]string{{"start"}, {"stop"}, {"stop", "a", "broken"}, {"list", "a"}, {"restart"}} {
		if code, _, errOut := run(t, append([]string{"service"}, args...)...); code != ExitUsage {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
	if _, out, _ := run(t, "__complete", "service", "start", "a", ""); !strings.HasPrefix(out, "broken\n") {
		t.Errorf("completion after a: %q", out)
	}
}

// TestTerminalServices starts what the coordinator and its subagents need
// before mh is replaced.
func TestTerminalServices(t *testing.T) {
	e, tasks := taskSetup(t)
	testutil.StubClaude(t)
	setTerminal(t, true)
	pidFile := stubServices(t, e)
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"[models]\nlocal = { id = \"sonnet\", needs = [\"a\"] }\n")
	testutil.SetProfile(t, e, "builder.model=local")
	launched := 0
	terminalExec = func(dir, _ string, argv, _ []string) error {
		launched++
		if _, err := os.Stat(pidFile); err != nil || dir != filepath.Join(tasks, "t1") || argv[0] != "claude" {
			t.Errorf("ran %q in %s, with a: %v", argv, dir, err)
		}
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	code, _, errOut := run(t, "task", "new", "t1", "--repos", "app")
	if code != ExitOK || launched != 1 || !strings.Contains(errOut, "mh: starting a; ") {
		t.Errorf("task new: exit %d, launched %d times, stderr %q", code, launched, errOut)
	}

	failing := []string{"--set", `harnesses.claude-code.needs=["broken"]`}
	code, _, errOut = run(t, append([]string{"task", "run", "t1"}, failing...)...)
	if code != ExitFailure || launched != 1 || !strings.Contains(errOut, "mh: broken ended before it was ready") || !strings.HasSuffix(errOut, "\n  no such model\nthe coordinator of t1 wasn't started; to try again: mh task run t1\n") {
		t.Errorf("task run: exit %d, launched %d times, stderr %q", code, launched, errOut)
	}
	code, _, errOut = run(t, append([]string{"task", "new", "t2", "--repos", "app"}, failing...)...)
	if code != ExitOK || launched != 1 || !strings.Contains(errOut, "mh: warning: broken ended") || !strings.HasSuffix(errOut, "\nmh: start it later with: mh task run t2\n") {
		t.Errorf("task new with a failure: exit %d, launched %d times, stderr %q", code, launched, errOut)
	}
}
