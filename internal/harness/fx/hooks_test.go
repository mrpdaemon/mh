package fx

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const hooksPath = ".fx/hooks.json"

// The events and commands are those that internal/hook takes.
func TestHooks(t *testing.T) {
	type hook struct {
		Type, Command string
		Timeout       int
	}
	var file struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []hook
		}
	}
	if err := json.Unmarshal([]byte(hooks), &file); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"SessionStart": "session-start", "SessionEnd": "session-end", "UserPromptSubmit": "prompt-submit",
		"PreModelRequest": "model-call", "PreToolUse": "pre-tool", "PermissionRequest": "permission-request",
		"PostToolUse": "post-tool", "PostToolBatch": "post-tool", "Stop": "stop", "StopFailure": "turn-aborted",
		"Interrupt": "turn-aborted", "PostCompact": "compacted",
	}
	if got := slices.Sorted(maps.Keys(file.Hooks)); !slices.Equal(got, slices.Sorted(maps.Keys(want))) {
		t.Errorf("events %q", got)
	}
	for event, groups := range file.Hooks {
		w := hook{"command", "mh hook " + want[event] + " fx", 10}
		matcher := ""
		switch event {
		case "Stop":
			w.Timeout = 30
		case "PreToolUse":
			matcher = "shell"
		}
		if len(groups) != 1 || groups[0].Matcher != matcher || !slices.Equal(groups[0].Hooks, []hook{w}) {
			t.Errorf("%s: %+v, want %+v for %q", event, groups, w, matcher)
		}
	}
	if found, own := parseHooks([]byte(hooks)); len(found) != len(want) || !own {
		t.Errorf("parseHooks: %q, own %v", found, own)
	}
}

func TestHookState(t *testing.T) {
	old := hookTimeout
	t.Cleanup(func() { hookTimeout = old })
	const start, end = `{"kind":"hook_list","enabled":true,"trust_refused":null,"hooks":[`, `],"problems":[]}`
	own := func(status string) string {
		return `{"id":"a","event":"Stop","command":"mh hook stop fx","layer":"project","status":"` + status + `"}`
	}
	const users = `{"command":"lint","layer":"project","status":"runs"}`
	for name, tt := range map[string]struct {
		script string
		want   State
	}{
		"fails":             {"echo unknown command >&2; exit 2", Unsupported},
		"not JSON":          {"echo 0.0.21", Unsupported},
		"another kind":      {`echo '{"kind":"other","enabled":true}'`, Unsupported},
		"hangs":             {"exec sleep 60", Unknown},
		"killed":            {"kill -9 $$", Unknown},
		"off":               {`echo '{"kind":"hook_list","enabled":false,"hooks":[` + own("waiting") + `]}'`, Off},
		"no hooks":          {`echo '` + start + end + `'`, On},
		"run":               {`echo '` + start + own("runs") + end + `'`, On},
		"wait":              {`echo '` + start + own("runs") + "," + own("waiting") + end + `'`, Untrusted},
		"changed":           {`echo '` + start + own("changed") + end + `'`, Untrusted},
		"file without mh's": {`echo '` + start + users + end + `'`, On},
		"file with some":    {`echo '` + start + users + "," + own("runs") + end + `'`, On},
		"another's waits":   {`echo '` + start + own("runs") + `,{"command":"lint","layer":"project","status":"waiting"},{"command":"mh hook stop fx","layer":"user","status":"waiting"}` + end + `'`, On},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.Env(t)
			bin, dir := t.TempDir(), t.TempDir()
			calls := filepath.Join(bin, "calls")
			put(t, filepath.Join(bin, "fx"), "#!/bin/sh\necho \"$PWD $*\" >> '"+calls+"'\n"+tt.script+"\n")
			if err := os.Chmod(filepath.Join(bin, "fx"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if strings.HasPrefix(name, "file ") {
				put(t, filepath.Join(dir, hooksPath), "{}")
			}
			hookTimeout = old
			if name == "hangs" {
				hookTimeout = 50 * time.Millisecond
			}
			for range 2 {
				if got := HookState(context.Background(), dir); got != tt.want || got.Applies() != (tt.want == On || tt.want == Untrusted) {
					t.Errorf("state %d, want %d", got, tt.want)
				}
			}
			wantReports := tt.want == On && name != "file without mh's"
			if reports, trust := config.ReportsSessions("fx", dir), config.NeedsTrust("fx", dir); reports != wantReports || trust != (tt.want == Untrusted) {
				t.Errorf("reports sessions: %v, needs trust: %v", reports, trust)
			}
			if b, err := os.ReadFile(calls); tt.want != Unknown && (err != nil || string(b) != dir+" hook list --json\n") {
				t.Errorf("calls %q, %v; want one", b, err)
			}
		})
	}
	t.Setenv("PATH", t.TempDir())
	if got := HookState(context.Background(), t.TempDir()); got != Unknown {
		t.Errorf("without fx: state %d", got)
	}
}

// hooked is a task whose fx has hooks.
type hooked struct {
	t   *testing.T
	dir string
	in  harness.Launch
	log string
	run func() harness.TaskFiles // WriteTaskFiles, in a command of its own
	// check returns CheckTaskFiles' stale files and its warnings.
	check     func() (stale []string, warnings []harness.FileWarning)
	generated func() map[string][]byte // GeneratedFiles
}

func fxWithHooks(t *testing.T, mode string) *hooked {
	t.Helper()
	_, dir, load := fxTask(t)
	f := &hooked{t: t, dir: dir, in: harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"}, log: testutil.StubAgent(t, "fx") + ".hooks"}
	t.Setenv("STUB_FX_HOOKS", mode)
	l, ctx := mustLoad(t, load), context.Background()
	f.generated = func() map[string][]byte {
		t.Helper()
		forgetHooks(dir)
		files, err := Harness{}.GeneratedFiles(ctx, l, f.in)
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	f.run = func() harness.TaskFiles {
		t.Helper()
		forgetHooks(dir)
		res, err := Harness{}.WriteTaskFiles(ctx, l, f.in)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	f.check = func() ([]string, []harness.FileWarning) {
		t.Helper()
		forgetHooks(dir)
		stale, warnings, err := Harness{}.CheckTaskFiles(ctx, l, f.in)
		if err != nil {
			t.Fatal(err)
		}
		return stale, warnings
	}
	return f
}

// calls returns what fx was asked since the last time.
func (f *hooked) calls() []string {
	f.t.Helper()
	b, err := os.ReadFile(f.log)
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	if err := os.RemoveAll(f.log); err != nil {
		f.t.Fatal(err)
	}
	return strings.Fields(strings.ReplaceAll(strings.ReplaceAll(string(b), f.dir+": hook ", ""), " --json", ""))
}

func (f *hooked) read() string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, hooksPath))
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *hooked) wantStale(want ...string) {
	f.t.Helper()
	if stale, warnings := f.check(); !slices.Equal(stale, want) || len(warnings) > 0 {
		f.t.Errorf("stale %q, warnings %+v; want %q", stale, warnings, want)
	}
}

func (f *hooked) wantCalls(want ...string) {
	f.t.Helper()
	if got := f.calls(); !slices.Equal(got, want) {
		f.t.Errorf("fx was asked %q, want %q", got, want)
	}
}

func TestTrustHooks(t *testing.T) {
	f := fxWithHooks(t, "on")
	trusted := []string{"trusted mh's hooks for fx in t1"}
	if stale, _ := f.check(); !slices.Contains(stale, hooksPath) || !slices.IsSorted(stale) {
		t.Errorf("before the first launch: stale %q", stale)
	}
	f.calls()
	res := f.run()
	if len(res.Warnings) > 0 || !slices.Equal(res.Notes, trusted) || len(res.LaunchNotes) > 0 || f.read() != hooks {
		t.Errorf("first: %+v, file %q", res, f.read())
	}
	f.wantCalls("list", "list", "trust", "list")
	f.wantStale()
	f.calls()
	if res := f.run(); len(res.Warnings)+len(res.Notes) > 0 {
		t.Errorf("again: %+v", res)
	}
	f.wantCalls("list")

	// Another version's file.
	other := strings.Replace(hooks, "mh hook compacted fx", "mh hook compact fx", 1)
	put(t, filepath.Join(f.dir, hooksPath), other)
	f.wantStale(hooksPath)
	if res := f.run(); len(res.Warnings)+len(res.Notes) > 0 || f.read() != hooks { // trusted before
		t.Errorf("another version: %+v, file %q", res, f.read())
	}

	t.Setenv("STUB_FX_TRUST_FAIL", "1")
	if err := os.RemoveAll(strings.TrimSuffix(f.log, ".hooks") + ".trust"); err != nil {
		t.Fatal(err)
	}
	res = f.run()
	if len(res.Notes) > 0 || len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0], "fx doesn't run mh's hooks in t1, and may refuse prompts there, until you run fx hook trust in ") ||
		!strings.HasSuffix(res.Warnings[0], ": fx hook trust failed: exit status 1: can't write hooks-trust.json") {
		t.Errorf("trust fails: %+v", res)
	}
}

func TestHooksOff(t *testing.T) {
	f := fxWithHooks(t, "off")
	res := f.run()
	want := []string{"fx's hooks are off: fx config set experimental.hooks true turns them on"}
	if len(res.Warnings)+len(res.Notes) > 0 || !slices.Equal(res.LaunchNotes, want) || f.read() != hooks {
		t.Errorf("%+v, file %q", res, f.read())
	}
	f.wantCalls("list")
}

// Once fx has no hooks any more, mh's file goes, but not one with the user's hooks.
func TestHooksGone(t *testing.T) {
	f := fxWithHooks(t, "on")
	f.run()
	t.Setenv("STUB_FX_HOOKS", "")
	gone := func(name string) {
		t.Helper()
		want := []string{"removed mh's hooks for fx from t1, since fx hook list doesn't work, as in an fx without hooks"}
		f.wantStale(hooksPath)
		if res := f.run(); len(res.Warnings)+len(res.LaunchNotes) > 0 || !slices.Equal(res.Notes, want) || f.read() != "" {
			t.Errorf("%s: %+v, file %q", name, res, f.read())
		}
		f.wantStale()
		if _, ok := f.generated()[hooksPath]; ok {
			t.Errorf("%s: GeneratedFiles still has the hook file", name)
		}
	}
	gone("mh's")
	put(t, filepath.Join(f.dir, hooksPath), hooks)
	gone("without a record")

	const mine = `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "make lint"}]}]}}`
	put(t, filepath.Join(f.dir, hooksPath), mine)
	f.wantStale()
	if res := f.run(); len(res.Warnings) > 0 || f.read() != mine {
		t.Errorf("the user's: %+v, file %q", res, f.read())
	}
}

// An fx that doesn't answer isn't one without hooks.
func TestHooksUnknown(t *testing.T) {
	f := fxWithHooks(t, "on")
	f.run()
	t.Setenv("PATH", t.TempDir())
	f.wantStale()
	if res := f.run(); len(res.Warnings)+len(res.Notes) > 0 || f.read() != hooks {
		t.Errorf("%+v, file %q", res, f.read())
	}
}

func TestForeignHooks(t *testing.T) {
	const left = "fx doesn't run mh's hooks in t1, and may refuse prompts there, until you run fx hook trust in "
	mine := `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "make lint"}]}]}}`
	both := strings.Replace(hooks, `"command": "mh hook stop fx", "timeout": 30}`, `"command": "mh hook stop fx", "timeout": 30}, {"type": "command", "command": "make lint"}`, 1)
	for name, tt := range map[string]struct {
		file, mcp string
		lacks     bool   // the file lacks hooks of mh
		why       string // why mh doesn't trust the folder; "" if there's nothing to trust
	}{
		"only the user's": {mine, "", true, ""},
		"not JSON":        {"hooks", "", true, ""},
		"both":            {both, "", false, hooksPath + " isn't only mh's"},
		"MCP servers":     {hooks, "{}", false, "trust would also cover the servers in its .mcp.json"},
		"both, and MCP servers": {both, "{}", false,
			hooksPath + " isn't only mh's and trust would also cover the servers in its .mcp.json"},
	} {
		t.Run(name, func(t *testing.T) {
			f := fxWithHooks(t, "on")
			put(t, filepath.Join(f.dir, hooksPath), tt.file)
			if tt.mcp != "" {
				put(t, filepath.Join(f.dir, ".mcp.json"), tt.mcp)
			}
			res := f.run()
			if f.read() != tt.file {
				t.Errorf("the file is now %q", f.read())
			}
			if slices.Contains(f.calls(), "trust") || len(res.Notes) > 0 {
				t.Errorf("mh trusted the folder: %+v", res)
			}
			var lacks, untrusted int
			for _, w := range res.Warnings {
				switch {
				case strings.Contains(w, "it lacks some of mh's hooks. To get mh's version, move your own hooks to ~/.fx/hooks.json"):
					lacks++
				case strings.HasPrefix(w, left) && strings.HasSuffix(w, ": mh left that to you, since "+tt.why):
					untrusted++
				default:
					t.Errorf("warning %q", w)
				}
			}
			if (lacks == 1) != tt.lacks || (untrusted == 1) != (tt.why != "") {
				t.Errorf("warnings %q", res.Warnings)
			}
			stale, warnings := f.check()
			if len(stale) > 0 || (len(warnings) == 1) != tt.lacks || tt.lacks && warnings[0].Fix != moveHooks {
				t.Errorf("check: stale %q, warnings %+v", stale, warnings)
			}
		})
	}
}

// mh hook checks the files without running fx.
func TestCheckInHook(t *testing.T) {
	f := fxWithHooks(t, "on")
	f.run()
	f.calls()
	f.in.InHook = true
	f.wantStale()
	if err := os.Remove(filepath.Join(f.dir, hooksPath)); err != nil {
		t.Fatal(err)
	}
	f.wantStale() // the installed fx may have no hooks
	f.generated()
	f.wantCalls()
}

func TestTrustLeftToUser(t *testing.T) {
	const waits = `{"command":"lint","layer":"user","status":"waiting"}`
	for name, tt := range map[string]struct{ env, value, why string }{
		"new hook":             {"STUB_FX_OTHER_HOOKS", waits, "trust would also cover other new or changed hooks, which fx hook list shows"},
		"changed hook":         {"STUB_FX_OTHER_HOOKS", strings.Replace(waits, "waiting", "changed", 1), "trust would also cover other new or changed hooks, which fx hook list shows"},
		"mh's, but the user's": {"STUB_FX_OTHER_HOOKS", strings.Replace(waits, "lint", "mh hook stop fx", 1), "trust would also cover other new or changed hooks, which fx hook list shows"},
		"refused":              {"STUB_FX_REFUSED", "true", "fx says that trust was refused there"},
		"trusted hook":         {"STUB_FX_OTHER_HOOKS", strings.Replace(waits, "waiting", "runs", 1), ""},
		"refused, as text":     {"STUB_FX_REFUSED", `"2026-12-29"`, "fx says that trust was refused there"},
		"refused, as object":   {"STUB_FX_REFUSED", "{}", "fx says that trust was refused there"},
		"not refused":          {"STUB_FX_REFUSED", "null", ""},
		"refused is false":     {"STUB_FX_REFUSED", "false", ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := fxWithHooks(t, "on")
			t.Setenv(tt.env, tt.value)
			res := f.run()
			trusted := slices.Contains(f.calls(), "trust")
			if f.read() != hooks || trusted != (tt.why == "") || trusted != (len(res.Notes) == 1) || trusted != (len(res.Warnings) == 0) {
				t.Fatalf("trusted: %v, %+v, file %q", trusted, res, f.read())
			}
			if !trusted && !strings.HasSuffix(res.Warnings[0], ": mh left that to you, since "+tt.why) {
				t.Errorf("warnings %q", res.Warnings)
			}
		})
	}
}

// A refresh keeps a trusted file if mh wouldn't have fx trust the new one.
func TestRefreshKeepsHooks(t *testing.T) {
	older := strings.Replace(hooks, "mh hook compacted fx", "mh hook compact fx", 1)
	for name, tt := range map[string]struct {
		change  func(t *testing.T, f *hooked)
		launch  bool
		trusted bool // the old file
		kept    bool
	}{
		"MCP servers": {func(t *testing.T, f *hooked) { put(t, filepath.Join(f.dir, ".mcp.json"), "{}") }, false, true, true},
		"the user's changed hooks": {func(t *testing.T, _ *hooked) {
			t.Setenv("STUB_FX_OTHER_HOOKS", `{"command":"lint","layer":"user","status":"changed"}`)
		}, false, true, true},
		"refused":      {func(t *testing.T, _ *hooked) { t.Setenv("STUB_FX_REFUSED", "true") }, false, true, true},
		"nothing else": {func(*testing.T, *hooked) {}, false, true, false},
		"not trusted":  {func(t *testing.T, f *hooked) { put(t, filepath.Join(f.dir, ".mcp.json"), "{}") }, false, false, false},
		"a launch":     {func(t *testing.T, f *hooked) { put(t, filepath.Join(f.dir, ".mcp.json"), "{}") }, true, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := fxWithHooks(t, "on")
			put(t, filepath.Join(f.dir, hooksPath), older)
			if tt.trusted {
				if _, err := runHook(context.Background(), f.dir, "trust"); err != nil {
					t.Fatal(err)
				}
			}
			tt.change(t, f)
			f.in.Refresh = !tt.launch
			stale, _ := f.check()
			f.calls()
			res := f.run()
			if kept := f.read() == older; kept != tt.kept || kept == slices.Contains(stale, hooksPath) || !kept && f.read() != hooks {
				t.Errorf("kept: %v, stale before %q, file %q", kept, stale, f.read())
			}
			warned := slices.ContainsFunc(res.Warnings, func(w string) bool {
				return strings.Contains(w, "is out of date, but mh kept it for this session: ") && strings.HasSuffix(w, ". The next launch writes the new one")
			})
			if warned != tt.kept || tt.kept && (len(res.Warnings) != 1 || slices.Contains(f.calls(), "trust")) {
				t.Errorf("warnings %q", res.Warnings)
			}
		})
	}
}

// The file goes with the others when the coordinator leaves an fx with hooks.
func TestHooksInGeneratedFiles(t *testing.T) {
	f := fxWithHooks(t, "on")
	f.run()
	removed, warnings := harness.RemoveGenerated(f.dir, f.generated(), nil)
	if !slices.Contains(removed, hooksPath) || len(warnings) > 0 || f.read() != "" {
		t.Errorf("removed %q, warnings %q", removed, warnings)
	}
}
