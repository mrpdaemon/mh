package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestDoctor(t *testing.T) {
	testutil.RequireGit(t)
	testutil.Env(t)
	bin := t.TempDir()
	for name, version := range map[string]string{"claude": "2.1.999", "agy": "1.6.2"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkMh(t, bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	noManagedSettings(t)

	const terminal = "runner.kind=terminal"
	code, out, errOut := run(t, "doctor", "--set", terminal, "--set", "bogus=1")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "\n  warn  bogus ") || !strings.Contains(out, "\n  warn  plugin ") ||
		!strings.HasSuffix(out, "\n0 failures, 2 warnings, 25 ok\n") {
		t.Errorf("only warnings: exit %d, stderr %q\n%s", code, errOut, out)
	}

	code, out, errOut = run(t, "doctor", "--set", terminal, "--set", "runner.split=stacked")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "\n  warn  runner.split ") || !strings.Contains(out, " fix: rename or remove it\n") {
		t.Errorf("a renamed key: exit %d, stderr %q\n%s", code, errOut, out)
	}

	code, out, errOut = run(t, "doctor", "--json", "--set", terminal, "--set", "tracker.kind=jira")
	var findings []map[string]string
	if err := json.Unmarshal([]byte(out), &findings); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	if code != ExitFailure || errOut != "" || findings[0]["status"] != "fail" || findings[0]["name"] != "tracker.kind" {
		t.Errorf("a failure: exit %d, stderr %q\n%s", code, errOut, out)
	}
	for _, f := range findings {
		for _, k := range []string{"group", "name", "status", "message", "fix"} {
			if _, ok := f[k]; !ok || len(f) != 5 {
				t.Errorf("keys of %v", f)
			}
		}
	}

	// A config that doesn't parse is a finding too.
	code, out, errOut = run(t, "doctor", "--set", "runner=1")
	if code != ExitFailure || errOut != "" || !strings.Contains(out, "fail  files") {
		t.Errorf("no config: exit %d, stderr %q\n%s", code, errOut, out)
	}
}

// linkMh puts this test binary on PATH as mh, if bin is on it.
func linkMh(t *testing.T, bin string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(bin, "mh")); err != nil {
		t.Fatal(err)
	}
}

// noManagedSettings keeps doctor from reading the system's Claude Code settings.
func noManagedSettings(t *testing.T) {
	t.Helper()
	managedDir = t.TempDir()
	t.Cleanup(func() { managedDir = "" })
}
