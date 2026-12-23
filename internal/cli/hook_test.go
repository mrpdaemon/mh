package cli

import (
	"bytes"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

type panicReader struct{}

func (panicReader) Read([]byte) (int, error) { panic("boom") }

// Go exits with 2 on a panic, which the harness would take as an order to block.
func TestHookPanic(t *testing.T) {
	testutil.Env(t)
	var stdout, stderr bytes.Buffer
	if code := execute("test", []string{"hook", "stop"}, panicReader{}, &stdout, &stderr); code != ExitOK || stdout.Len()+stderr.Len() > 0 {
		t.Errorf("exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
}
