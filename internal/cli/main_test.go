package cli

import (
	"os"
	"testing"

	"github.com/mrpdaemon/mh/internal/service"
)

// With MH_TEST_AS_MH=1 the test binary acts as mh, so the fake adapter's
// `{mh} internal fake-agent` works from tests.
func TestMain(m *testing.M) {
	service.DefaultInterval = "20ms"
	if os.Getenv("MH_TEST_AS_MH") == "1" {
		os.Exit(Execute("test", os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}
