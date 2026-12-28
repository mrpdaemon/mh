// Package e2e builds the mh binary once and drives it as a user would. These
// tests only run under `make e2e`, which sets MH_E2E=1, so `make test` doesn't
// run them a second time. A run of all tests gives each one its own process, see
// runPool; `make e2e TESTFLAGS=-parallel=1` runs them all in one.
package e2e

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const testVersion = "e2e-test"

var mhBin string

func TestMain(m *testing.M) {
	if command := os.Getenv(harnessVar); command != "" {
		os.Exit(actAsHarness(command))
	}
	if os.Getenv("MH_E2E") != "1" {
		fmt.Println("skipping e2e tests: MH_E2E is not 1 (run `make e2e`)")
		os.Exit(0)
	}
	flag.Parse()
	if bin := os.Getenv(workerVar); bin != "" {
		mhBin = bin
		_ = os.Unsetenv(workerVar)
		os.Exit(m.Run())
	}
	os.Exit(buildAndRun(m))
}

func buildAndRun(m *testing.M) int {
	dir, err := os.MkdirTemp("", "mh-e2e-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	mhBin = filepath.Join(dir, "mh")
	ldflags := "-X main.version=" + testVersion + " -X github.com/mrpdaemon/mh/internal/service.DefaultInterval=50ms"
	build := exec.Command("go", "build", "-ldflags", ldflags, "-o", mhBin, "./cmd/mh")
	build.Dir = ".."
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "building mh: %v\n", err)
		return 1
	}
	if size := poolSize(); size > 1 {
		return runPool(size)
	}
	return m.Run()
}
