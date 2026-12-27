package headless

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fakeagent"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// The test binary stands in for mh when the fake adapter runs it as
// `{mh} internal fake-agent …`.
func TestMain(m *testing.M) {
	if os.Getenv("MH_TEST_FAKEAGENT") == "1" {
		args := os.Args[1:]
		if len(args) < 2 || args[0] != "internal" || args[1] != "fake-agent" {
			os.Exit(99)
		}
		os.Exit(fakeagent.Run(args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func builtins(t *testing.T) map[string]*config.Headless {
	t.Helper()
	testutil.Env(t)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	adapters := map[string]*config.Headless{}
	for _, name := range []string{"agy", "claude-code", "fake", "fx"} {
		adapters[name] = l.Config.Harnesses[name].Headless
	}
	return adapters
}

func TestExpandBuiltins(t *testing.T) {
	h := builtins(t)
	const claude = "claude -p --output-format json"
	const claudeSettings = ` --settings {"autoMemoryEnabled":false,"verbose":false}`
	const claudeFlags = " --permission-mode auto --disallowedTools Edit,Write,NotebookEdit,Agent" + claudeSettings
	const agyReadOnly = ` --settings {"permissions":{"deny":["write_file(*)"]}}`
	for _, tc := range []struct {
		adapter  string
		access   string
		readOnly bool
		vars     map[string]string
		want     string
	}{
		{"agy", "auto", true, map[string]string{"model": "m1", "effort": "high", "session": "s1", "prompt": "do {model} it"},
			"agy --output-format json --model m1 --effort high --mode auto" + agyReadOnly + " --conversation s1 -p do {model} it"},
		{"agy", "full", true, map[string]string{"prompt": "p"},
			"agy --output-format json --dangerously-skip-permissions" + agyReadOnly + " -p p"},
		{"agy", "auto", false, map[string]string{"prompt": "p"}, "agy --output-format json --mode auto -p p"},
		{"agy", "full", false, map[string]string{"prompt": "p"}, "agy --output-format json --dangerously-skip-permissions -p p"},
		{"claude-code", "full", true, nil, claude + " --permission-mode bypassPermissions --disallowedTools Edit,Write,NotebookEdit,Agent" + claudeSettings},
		{"claude-code", "full", false, nil, claude + " --permission-mode bypassPermissions" + claudeSettings},
		{"claude-code", "auto", false, nil, claude + " --permission-mode auto" + claudeSettings},
		{"claude-code", "auto", true, nil, claude + claudeFlags},
		{"claude-code", "auto", true, map[string]string{"model": "opus"}, claude + " --model opus" + claudeFlags},
		{"claude-code", "auto", true, map[string]string{"effort": "high"}, claude + " --effort high" + claudeFlags},
		{"claude-code", "auto", true, map[string]string{"session": "s1"}, claude + " --resume s1" + claudeFlags},
		{"claude-code", "auto", true, map[string]string{"model": "opus", "effort": "high", "session": "s1"},
			claude + " --model opus --effort high --resume s1" + claudeFlags},
		{"fx", "auto", true, map[string]string{"model": "m1", "effort": "high", "session": "s1"},
			"fx ask --json --no-color --auto --model m1 --effort high --resume s1"},
		{"fx", "full", false, nil, "fx ask --json --no-color --full-access"},
		{"fake", "", false, map[string]string{"mh": "/bin/mh"}, "/bin/mh internal fake-agent"},
		{"fake", "full", true, map[string]string{"mh": "/bin/mh"}, "/bin/mh internal fake-agent --permissions full --read-only"},
		{"fake", "auto", false, map[string]string{"mh": "/bin/mh", "session": "s1"}, "/bin/mh internal fake-agent --session s1 --permissions auto"},
	} {
		argv, err := Expand(h[tc.adapter], tc.access, tc.readOnly, tc.vars)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(argv, " "); got != tc.want {
			t.Errorf("%s, access %q, read-only %v, %v:\n got %s\nwant %s", tc.adapter, tc.access, tc.readOnly, tc.vars, got, tc.want)
		}
	}
	settings := `{"permissions":{"deny":["write_file(*)"]}}`
	ro := &config.Headless{Argv: []string{"agy", "--settings", settings, "@ro", "{prompt}"},
		Groups: map[string][]string{"ro": {"--settings", settings, "--model", "{model}"}}}
	for model, want := range map[string]int{"": 4, "m": 8} {
		argv, err := Expand(ro, "", false, map[string]string{"prompt": "p", "model": model})
		if err != nil || len(argv) != want || argv[2] != settings || (model != "" && argv[4] != settings) {
			t.Errorf("inline JSON argv with model %q = %q, %v", model, argv, err)
		}
	}
	if len(h["agy"].Groups) == 0 || h["agy"].MaxArgBytes != 100000 {
		t.Errorf("agy adapter %+v", h["agy"])
	}
}

// Whatever @access and @read_only stand for is passed, or the run doesn't start.
func TestExpandLimits(t *testing.T) {
	for _, tc := range []struct {
		name     string
		h        config.Headless
		access   string
		readOnly bool
		want     string // the argv, or the error if it starts with a "!"
	}{
		{"an empty list", config.Headless{Argv: []string{"a", "@access"}, Access: config.Access{Full: []string{}}}, "full", false, "a"},
		{"a value that isn't offered", config.Headless{Argv: []string{"a", "@access"}, Access: config.Access{Full: []string{}}}, "auto", false,
			`!the adapter doesn't offer "auto" permissions`},
		{"no @access", config.Headless{Argv: []string{"a"}, Access: config.Access{Auto: []string{"b"}}}, "auto", false,
			`!the adapter doesn't offer "auto" permissions`},
		{"placeholders", config.Headless{Argv: []string{"a", "@access", "@read_only"}, Access: config.Access{Auto: []string{"{model}"}}, ReadOnly: []string{"x{model}"}},
			"auto", true, "a m xm"},
		{"an empty placeholder in access", config.Headless{Argv: []string{"a", "@access"}, Access: config.Access{Auto: []string{"{effort}"}}}, "auto", false,
			"!@access needs a value for {effort}"},
		{"an empty placeholder in read_only", config.Headless{Argv: []string{"a", "@read_only"}, ReadOnly: []string{"{effort}"}}, "", true,
			"!@read_only needs a value for {effort}"},
		{"argv alone", config.Headless{Argv: []string{"a", "b"}}, "", true, "a b"},
		{"no read_only list", config.Headless{Argv: []string{"a", "@read_only"}}, "", true, "!argv uses undefined group @read_only"},
	} {
		argv, err := Expand(&tc.h, tc.access, tc.readOnly, map[string]string{"model": "m"})
		got := strings.Join(argv, " ")
		if err != nil {
			got = "!" + err.Error()
		}
		if got != tc.want {
			t.Errorf("%s: %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

func textAdapter(via string, argv ...string) *config.Headless {
	return &config.Headless{Argv: argv, PromptVia: via, Output: config.Output{Format: "text"}}
}

func TestPromptModes(t *testing.T) {
	testutil.Env(t)
	dir := t.TempDir()
	prompt := "a prompt with 'quotes', $VARS and {model}\n"
	for _, h := range []*config.Headless{
		textAdapter(ViaArg, "sh", "-c", `printf %s "$1"`, "sh", "{prompt}"),
		textAdapter(ViaStdin, "cat"),
		textAdapter(ViaFile, "cat", "{prompt_file}"),
	} {
		res, err := Run(context.Background(), h, Invocation{Prompt: prompt, PromptFile: filepath.Join(dir, "p.md"), Model: "m"})
		if err != nil {
			t.Fatalf("%s: %v", h.PromptVia, err)
		}
		if res.Failure() != "" || res.Output.Response != prompt {
			t.Errorf("%s: failure %q, response %q", h.PromptVia, res.Failure(), res.Output.Response)
		}
	}

	big := textAdapter(ViaArg, "true", "{prompt}")
	big.MaxArgBytes = 10
	if _, err := Run(context.Background(), big, Invocation{Prompt: strings.Repeat("x", 11)}); err == nil || !strings.Contains(err.Error(), "max_arg_bytes") {
		t.Errorf("arg size: %v", err)
	}
	if _, err := Run(context.Background(), textAdapter(ViaFile, "cat", "{prompt_file}"), Invocation{Prompt: "p"}); err == nil {
		t.Error("file mode without a path")
	}
	if _, err := Run(context.Background(), textAdapter(ViaStdin, filepath.Join(dir, "missing")), Invocation{}); err == nil {
		t.Error("missing executable started")
	}
}

func TestParse(t *testing.T) {
	o := config.Output{Format: "json", Response: []string{"result.text", "response"}, Session: "meta.id",
		Status: "status", Success: []string{"SUCCESS"}, Usage: "usage"}
	for _, tc := range []struct {
		name, in                  string
		response, session, status string
		ok                        bool
		usage                     string
		err                       bool
	}{
		{"first path", `{"result":{"text":"A"},"response":"B","meta":{"id":"s"},"status":"SUCCESS","usage":{"n":1}}`, "A", "s", "SUCCESS", true, `{"n":1}`, false},
		{"fallback path", `{"result":{"text":""},"response":"B","meta":{"id":7},"status":"SUCCESS"}`, "B", "7", "SUCCESS", true, "", false},
		{"failure status", `{"response":"B","status":"ERROR"}`, "B", "", "ERROR", false, "", false},
		{"missing status", `{"response":"B"}`, "B", "", "", false, "", false},
		{"non-string response", `{"response":{"x":1},"status":"SUCCESS"}`, "", "", "SUCCESS", true, "", false},
		{"not JSON", `Error: quota exceeded`, "", "", "", false, "", true},
		{"two values", `{"response":"a"} {"response":"b"}`, "", "", "", false, "", true},
		{"trailing text", "{\"response\":\"a\"}\nDone.\n", "", "", "", false, "", true},
		{"trailing brace", `{"response":"a"}}`, "", "", "", false, "", true},
		{"trailing whitespace", "{\"response\":\"a\",\"status\":\"SUCCESS\"}\n\n", "a", "", "SUCCESS", true, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Parse(o, []byte(tc.in))
			if tc.err {
				if err == nil {
					t.Errorf("parsed %+v", out)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if out.Response != tc.response || out.Session != tc.session || out.Status != tc.status || out.StatusOK != tc.ok || string(out.Usage) != tc.usage {
				t.Errorf("got %+v (usage %s)", out, out.Usage)
			}
		})
	}
	o.Error = []string{"error.message", "error"}
	for in, want := range map[string]string{
		`{"response":"x","error":{"message":"M"}}`: "M",
		`{"response":"x","error":"Name"}`:          "Name",
		`{"response":"x","error":{"code":1}}`:      "",
		`{"response":"x","error":null}`:            "",
	} {
		if out, err := Parse(o, []byte(in)); err != nil || out.Error != want || out.Response != "x" {
			t.Errorf("%s: %+v, %v; want error %q", in, out, err, want)
		}
	}
	o.Success = nil
	if out, err := Parse(o, []byte(`{"response":"x","status":"anything"}`)); err != nil || !out.StatusOK {
		t.Errorf("no success list: %+v, %v", out, err)
	}
	if out, err := Parse(config.Output{Format: "text"}, []byte("plain\n")); err != nil || out.Response != "plain\n" || !out.StatusOK {
		t.Errorf("text: %+v, %v", out, err)
	}
}

func TestFailureMessage(t *testing.T) {
	jsonOut := config.Output{Format: "json", Response: []string{"result"}, Status: "status", Success: []string{"ok"}}
	withError := jsonOut
	withError.Error = []string{"error"}
	response := func(s string) string {
		b, err := json.Marshal(map[string]string{"result": s, "status": "ok"})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, tc := range []struct {
		name   string
		out    config.Output
		stdout string
		res    Result
		want   string
	}{
		{"one line", jsonOut, response("No such model."), Result{ExitCode: 1}, "exit status 1: No such model."},
		{"first non-blank line", jsonOut, response("\n \t\r\n  Not logged in \r\nRun /login.\n"), Result{ExitCode: 1}, "exit status 1: Not logged in"},
		{"200 characters", jsonOut, response(strings.Repeat("é", 200)), Result{ExitCode: 1}, "exit status 1: " + strings.Repeat("é", 200)},
		{"201 characters", jsonOut, response(strings.Repeat("é", 201)), Result{ExitCode: 1}, "exit status 1: " + strings.Repeat("é", 199) + "…"},
		{"blank response", jsonOut, response(" \n"), Result{ExitCode: 1}, "exit status 1"},
		{"no response", jsonOut, `{"status":"error"}`, Result{ExitCode: 1}, "exit status 1"},
		{"no output", jsonOut, "", Result{ExitCode: 1}, "exit status 1"},
		{"not JSON", jsonOut, "Error: quota exceeded", Result{ExitCode: 1}, "exit status 1"},
		{"error", withError, `{"result":"Reading a.go.","error":"\nNo quota.\nMore."}`, Result{ExitCode: 1}, "exit status 1: No quota."},
		{"long error", withError, `{"result":"","error":"` + strings.Repeat("é", 201) + `"}`, Result{ExitCode: 1}, "exit status 1: " + strings.Repeat("é", 199) + "…"},
		{"blank error", withError, `{"result":"No such model.","error":" "}`, Result{ExitCode: 1}, "exit status 1: No such model."},
		{"error and exit 0", withError, `{"result":"Fine.","status":"ok","error":"Retried."}`, Result{}, ""},
		{"text", config.Output{Format: "text"}, "Here is the review.\n", Result{ExitCode: 1}, "exit status 1"},
		{"timeout", jsonOut, response("Stopped."), Result{ExitCode: -1, TimedOut: true, Timeout: time.Second}, "timed out after 1s"},
		{"cancelled", jsonOut, response("Stopped."), Result{ExitCode: -1, Cancelled: true}, "cancelled"},
		{"status", jsonOut, `{"result":"Stopped.","status":"error"}`, Result{}, `status "error"`},
		{"success", jsonOut, response("Fine."), Result{}, ""},
	} {
		tc.res.Output, tc.res.ParseErr = Parse(tc.out, []byte(tc.stdout))
		if got := tc.res.Failure(); got != tc.want {
			t.Errorf("%s: failure %q, want %q", tc.name, got, tc.want)
		}
	}
}

type fake struct {
	t      *testing.T
	h      *config.Headless
	dir    string
	record string
}

func newFake(t *testing.T) *fake {
	h := builtins(t)["fake"]
	dir := t.TempDir()
	return &fake{t: t, h: h, dir: dir, record: filepath.Join(dir, "record.md")}
}

func (f *fake) run(script string, inv Invocation) *Result {
	f.t.Helper()
	path := filepath.Join(f.dir, "script.json")
	if err := os.WriteFile(path, []byte(script), 0o644); err != nil {
		f.t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	inv.MH = exe
	// GORACE: under -race, each exit otherwise sleeps a second.
	inv.Env = append(inv.Env, "MH_TEST_FAKEAGENT=1", "GORACE=atexit_sleep_ms=0",
		fakeagent.EnvScript+"="+path, fakeagent.EnvRecord+"="+f.record)
	res, err := Run(context.Background(), f.h, inv)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func TestFakeAgent(t *testing.T) {
	f := newFake(t)
	var stdout, stderr bytes.Buffer
	res := f.run(`{"stderr":"progress\n"}`, Invocation{Prompt: "review this", Dir: f.dir, Stdout: &stdout, Stderr: &stderr})
	if res.Failure() != "" || res.Output.Response != fakeagent.DefaultResponse || res.Output.Session != fakeagent.DefaultSession {
		t.Errorf("default run: %q %+v", res.Failure(), res.Output)
	}
	if !bytes.Equal(stdout.Bytes(), res.Stdout) || stderr.String() != "progress\n" || !json.Valid(res.Output.Usage) {
		t.Errorf("copies: stdout %q, stderr %q, usage %s", stdout.String(), stderr.String(), res.Output.Usage)
	}
	if b, _ := os.ReadFile(f.record); string(b) != "review this" {
		t.Errorf("recorded prompt %q", b)
	}

	res = f.run(`{}`, Invocation{Prompt: "again", Session: "s-42"})
	if res.Output.Session != "s-42" || res.Argv[len(res.Argv)-1] != "s-42" {
		t.Errorf("resume: %+v, argv %v", res.Output, res.Argv)
	}

	touched := filepath.Join(f.dir, "touched.txt")
	res = f.run(`{"touch":["`+touched+`"]}`, Invocation{})
	if _, err := os.Stat(touched); err != nil || res.Failure() != "" {
		t.Errorf("touch: %v, %q", err, res.Failure())
	}

	for _, tc := range []struct{ script, want string }{
		{`{"exit_code":3,"response":"no quota left"}`, "exit status 3: no quota left"},
		{`{"status":"ERROR"}`, `status "ERROR"`},
		{`{"response":"  \n"}`, "empty response"},
		{`{"stdout":"oops, not json"}`, "unparseable output"},
	} {
		if got := f.run(tc.script, Invocation{}).Failure(); !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: failure %q, want %q", tc.script, got, tc.want)
		}
	}
	// The session survives a failed run.
	if res := f.run(`{"exit_code":1,"session_id":"kept"}`, Invocation{}); res.Output == nil || res.Output.Session != "kept" {
		t.Errorf("failed run's session: %+v", res.Output)
	}
}

// alive reports whether pid exists and isn't a zombie, which a container
// whose PID 1 doesn't reap orphans may leave behind.
func alive(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	fields := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	return len(fields) == 0 || fields[0] != "Z"
}

// waitGone waits for pid to exit, killing it at the end of the test either way.
func waitGone(t *testing.T, pidFile string) {
	t.Helper()
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d survived the run", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTimeoutKillsProcessGroup(t *testing.T) {
	f := newFake(t)
	pidFile := filepath.Join(f.dir, "child.pid")
	start := time.Now()
	res := f.run(`{"delay":"60s","child_pid_file":"`+pidFile+`"}`, Invocation{Timeout: 2 * time.Second, KillGrace: 2 * time.Second})
	if !res.TimedOut || res.Failure() != "timed out after 2s" || time.Since(start) > 15*time.Second {
		t.Fatalf("timed out %v, failure %q, after %s", res.TimedOut, res.Failure(), time.Since(start))
	}
	waitGone(t, pidFile)
}

func TestTimeoutEscalatesToSIGKILL(t *testing.T) {
	testutil.Env(t)
	h := textAdapter(ViaStdin, "sh", "-c", `trap "" TERM; sleep 60`)
	start := time.Now()
	res, err := Run(context.Background(), h, Invocation{Timeout: 200 * time.Millisecond, KillGrace: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || res.ExitCode != -1 || time.Since(start) > 10*time.Second {
		t.Errorf("timed out %v, exit %d, after %s", res.TimedOut, res.ExitCode, time.Since(start))
	}
}

// A helper that ignores SIGTERM dies too, even when the harness itself exits on it.
func TestTimeoutSweepsGroup(t *testing.T) {
	testutil.Env(t)
	pidFile := filepath.Join(t.TempDir(), "helper.pid")
	h := textAdapter(ViaStdin, "sh", "-c", `(trap "" TERM; exec sleep 60) >/dev/null 2>&1 & echo $! > "$1"; sleep 60`, "sh", pidFile)
	res, err := Run(context.Background(), h, Invocation{Timeout: 500 * time.Millisecond, KillGrace: 500 * time.Millisecond})
	if err != nil || !res.TimedOut {
		t.Fatalf("%+v, %v", res, err)
	}
	waitGone(t, pidFile)
}

// After a normal exit, leftovers are cleared out, and one holding stdout doesn't stall the run.
func TestExitSweepsGroup(t *testing.T) {
	testutil.Env(t)
	pidFile := filepath.Join(t.TempDir(), "leftover.pid")
	h := textAdapter(ViaStdin, "sh", "-c", `sleep 60 & echo $! > "$1"; echo hi`, "sh", pidFile)
	start := time.Now()
	res, err := Run(context.Background(), h, Invocation{KillGrace: 5 * time.Second})
	if err != nil || res.Failure() != "" || res.Output.Response != "hi\n" {
		t.Fatalf("%+v, %v", res, err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("run took %s; the leftover held it up", d)
	}
	waitGone(t, pidFile)
}

func TestCancel(t *testing.T) {
	testutil.Env(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res, err := Run(ctx, textAdapter(ViaStdin, "sh", "-c", "echo partial; sleep 60"), Invocation{KillGrace: time.Second})
	if err != nil || !res.Cancelled || res.Failure() != "cancelled" || string(res.Stdout) != "partial\n" {
		t.Errorf("%+v, %v", res, err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWriteErrorKeepsResult(t *testing.T) {
	f := newFake(t)
	res := f.run(`{}`, Invocation{Stdout: failingWriter{}})
	if res.WriteErr == nil || res.Failure() != "" || res.Output.Session != fakeagent.DefaultSession {
		t.Errorf("%+v", res)
	}
}

func TestDebugElidesPrompt(t *testing.T) {
	testutil.Env(t)
	t.Setenv("MH_DEBUG", "1")
	var buf bytes.Buffer
	DebugOut = &buf
	t.Cleanup(func() { DebugOut = os.Stderr })
	prompt := strings.Repeat("p", 100)
	h := textAdapter(ViaArg, "true", "--prompt={prompt}")
	if _, err := Run(context.Background(), h, Invocation{Prompt: prompt}); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "+ 'true' '--prompt=<prompt, 100 bytes>'\n" {
		t.Errorf("debug line %q", got)
	}
}

func TestUnsetEnv(t *testing.T) {
	testutil.Env(t)
	testutil.SetSSHVars(t)
	t.Setenv("CONTROL", "kept")
	h := textAdapter(ViaStdin, "env")
	for _, unset := range [][]string{nil, testutil.SSHVars} {
		res, err := Run(context.Background(), h, Invocation{UnsetEnv: unset})
		if err != nil || res.Failure() != "" {
			t.Fatalf("unset %q: %v, %+v", unset, err, res)
		}
		env := string(res.Stdout)
		testutil.CheckSSHVars(t, fmt.Sprintf("unset %q", unset), env, unset == nil)
		if !strings.Contains(env, "CONTROL=kept\n") {
			t.Errorf("unset %q: CONTROL is missing", unset)
		}
	}
	res, err := Run(context.Background(), h, Invocation{UnsetEnv: []string{"CONTROL"}, Env: []string{"CONTROL=added"}})
	if err != nil || !strings.Contains(string(res.Stdout), "CONTROL=added\n") {
		t.Errorf("Env doesn't win over UnsetEnv: %v", err)
	}
}
