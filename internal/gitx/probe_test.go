package gitx_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// BenchmarkProcessStart times process start from a Go test binary, for the git
// that MH_TEST_PROBE_GIT names. scripts/probe-runner.sh runs it and reads its output.
func BenchmarkProcessStart(b *testing.B) {
	git := os.Getenv("MH_TEST_PROBE_GIT")
	if git == "" {
		b.Skip("MH_TEST_PROBE_GIT is not set")
	}
	testutil.Env(b)
	repo := b.TempDir()
	start := func(b *testing.B, name string, args ...string) {
		b.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = repo
		if err := cmd.Run(); err != nil {
			b.Fatalf("%v: %v", cmd, err)
		}
	}
	start(b, git, "init", "-q")

	for _, bench := range []struct {
		name    string
		command []string
	}{
		{"true", []string{"/usr/bin/true"}},
		{"version", []string{git, "--version"}},
		{"rev-parse", []string{git, "rev-parse", "--is-inside-work-tree"}},
	} {
		b.Run(bench.name, func(b *testing.B) {
			start(b, bench.command[0], bench.command[1:]...) // the first start can be slower
			for b.Loop() {
				start(b, bench.command[0], bench.command[1:]...)
			}
		})
	}
}
