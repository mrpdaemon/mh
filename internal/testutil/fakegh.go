package testutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
)

// asFakeGH makes a test binary act as gh. FakeGH's script sets it for that process only.
const asFakeGH = "MH_TEST_AS_FAKE_GH"

// In init rather than in each package's TestMain, so that every test can use FakeGH.
func init() {
	if os.Getenv(asFakeGH) == "1" {
		os.Exit(fakegh.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
}

// FakeGH puts a fake gh first on PATH, also for the mh that a test starts, and
// returns the GitHub behind it, which has no PRs yet. Call Env first.
func FakeGH(t testing.TB) *fakegh.Hub {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	gh := filepath.Join(bin, "gh")
	writeFile(t, gh, "#!/bin/sh\nexport "+asFakeGH+"=1\nexec '"+strings.ReplaceAll(self, "'", `'\''`)+"' \"$@\"\n")
	if err := os.Chmod(gh, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	state := t.TempDir()
	t.Setenv(fakegh.EnvDir, state)
	return fakegh.NewHub(t, state)
}
