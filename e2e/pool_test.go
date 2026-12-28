package e2e

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// workerVar makes the test binary a worker of the pool: it holds the path of
// the mh to test. testutil.Env unsets it, since it isn't an MH_TEST_* variable.
const workerVar = "MH_E2E_BIN"

const maxWorkers = 8

// poolSize returns how many tests to run at once, or 1 if this process has to
// run them itself: for a selection of tests, and for flags that need all tests
// in one process.
func poolSize() int {
	for _, name := range []string{
		"run", "skip", "list", "bench", "fuzz", "failfast", "shuffle",
		"coverprofile", "gocoverdir", "cpuprofile", "memprofile", "blockprofile", "mutexprofile", "trace",
	} {
		if f := flag.Lookup("test." + name); f.Value.String() != f.DefValue {
			return 1
		}
	}
	return min(flag.Lookup("test.parallel").Value.(flag.Getter).Get().(int), maxWorkers)
}

// runPool runs each top-level test in a process of its own, size at a time, and
// prints their output in the order of the tests. The tests can't use t.Parallel,
// since they change the environment.
func runPool(size int) int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	list := exec.Command(self, "-test.list=.")
	list.Env, list.Stderr = append(os.Environ(), workerVar+"="+mhBin), os.Stderr
	out, err := list.Output()
	if err != nil {
		fmt.Fprintf(os.Stderr, "listing the tests: %v\n", err)
		return 1
	}
	var names []string
	for _, name := range strings.Fields(string(out)) {
		if !strings.HasPrefix(name, "Benchmark") {
			names = append(names, name)
		}
	}

	type result struct {
		out string
		ok  bool
	}
	results := make([]chan result, len(names))
	next := make(chan int, len(names))
	for i := range names {
		results[i] = make(chan result, 1)
		next <- i
	}
	close(next)
	var deadline time.Time
	if timeout := flag.Lookup("test.timeout").Value.(flag.Getter).Get().(time.Duration); timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	for range size {
		go func() {
			for i := range next {
				out, ok := runWorker(self, names[i], deadline)
				results[i] <- result{out, ok}
			}
		}()
	}
	code, last := 0, "PASS"
	for _, c := range results {
		r := <-c
		fmt.Print(r.out)
		if !r.ok {
			code, last = 1, "FAIL"
		}
	}
	fmt.Println(last)
	return code
}

// lastLine is a test binary's own result. With -json, it starts with a marker.
var lastLine = regexp.MustCompile(`(?m)^\x16?(PASS|FAIL)\n\z`)

// runWorker runs one test with this process's flags, and returns its output
// without the last line. It passes on only the time left, so that a test that
// hangs reports itself before go test kills this process. Once the deadline has
// passed, it doesn't start the test. A zero deadline is none.
func runWorker(self, name string, deadline time.Time) (string, bool) {
	var timeout time.Duration
	if !deadline.IsZero() {
		if timeout = time.Until(deadline); timeout <= 0 {
			return fmt.Sprintf("--- FAIL: %s (not started: -timeout has passed)\n", name), false
		}
	}
	args := []string{"-test.timeout=" + timeout.String()}
	flag.Visit(func(f *flag.Flag) {
		if f.Name != "test.run" && f.Name != "test.testlogfile" && f.Name != "test.timeout" {
			args = append(args, "-"+f.Name+"="+f.Value.String())
		}
	})
	cmd := exec.Command(self, append(args, "-test.run=^"+name+"$")...)
	cmd.Env = append(os.Environ(), workerVar+"="+mhBin)
	cmd.WaitDelay = 10 * time.Second // for a process that a test left behind with the worker's output open
	b, err := cmd.CombinedOutput()
	out := lastLine.ReplaceAllString(string(b), "")
	if err != nil && !strings.Contains(out, "--- FAIL: "+name+" ") {
		out += fmt.Sprintf("--- FAIL: %s (%v)\n", name, err)
	}
	return out, err == nil
}
