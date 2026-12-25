package hook

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// runAs is run with a harness argument.
func (f *fixture) runAs(harness, event, stdin string) string {
	f.t.Helper()
	in := strings.NewReader(stdin)
	var out bytes.Buffer
	Run(f.t.Context(), Input{
		Event: event, Harness: harness, Stdin: in, Stdout: &out, Getenv: func(k string) string { return f.env[k] },
		PID: f.h.hook, Now: f.now, Version: "1.2.3-test",
	})
	if in.Len() > 0 {
		f.t.Errorf("%s left %d bytes of stdin unread", event, in.Len())
	}
	return out.String()
}

func TestHarnessArgument(t *testing.T) {
	f := setup(t)
	f.log = "stop " + recordedID + `: unknown harness "future"`
	f.progress(badFM)
	if out := f.runAs("future", "stop", f.payload("Stop")); out != "" {
		t.Errorf("an unknown harness got %s", out)
	}
	f.wantEvents()

	f.progress(validFM)
	if out := f.runAs("claude-code", "stop", f.payload("Stop")); out != "" {
		t.Errorf("printed %s", out)
	}
	f.wantEvents(slices.Concat([]string{f.started("coordinator", ""), claimed}, validEvents, []string{turnEnded})...)
}
