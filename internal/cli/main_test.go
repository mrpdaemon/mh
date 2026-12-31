package cli

import (
	"errors"
	"os"
	"testing"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/service"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
)

var errNoHarness = errors.New("the tests have no harness")

// With MH_TEST_AS_MH=1 the test binary acts as mh, so the fake adapter's
// `{mh} internal fake-agent` works from tests. Otherwise mh sees no harness unless
// a test sets one with setHarness, whatever started the test binary. A type that the test
// registered with tasktypetest exists in that mh too.
func TestMain(m *testing.M) {
	service.DefaultInterval = "20ms"
	if os.Getenv("MH_TEST_AS_MH") == "1" {
		if os.Getenv(tasktypetest.EnvName) != "" {
			tasktype.Register(tasktypetest.New())
		}
		os.Exit(Execute("test", os.Args[1:], os.Stdout, os.Stderr))
	}
	procx.StubHarness(func(int) (procx.Proc, error) { return procx.Proc{}, errNoHarness })
	os.Exit(m.Run())
}

func TestNoHarnessByDefault(t *testing.T) {
	if p, err := procx.Harness(os.Getpid()); !errors.Is(err, errNoHarness) {
		t.Errorf("got %+v, %v; TestMain must stub the lookup", p, err)
	}
}
