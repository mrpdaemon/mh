package hook

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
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

const demoCwd = "/home/user/tasks/demo" // in the payloads of testdata/<harness>

// harnessFixture replays the payloads of a harness other than Claude Code.
type harnessFixture struct {
	*fixture
	harness string                   // also the folder in testdata
	event   func(name string) string // the event that a payload is for
}

func (f harnessFixture) payload(name string, replace ...string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", f.harness, name+".json"))
	if err != nil {
		f.t.Fatal(err)
	}
	s := strings.TrimSuffix(string(b), "\n")
	for pair := range slices.Chunk(append([]string{demoCwd, f.dir}, replace...), 2) {
		if !strings.Contains(s, pair[0]) {
			f.t.Fatalf("%s has no %s", name, pair[0])
		}
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}

func (f harnessFixture) call(name string, replace ...string) string {
	f.t.Helper()
	return f.runAs(f.harness, f.event(name), f.payload(name, replace...))
}

func (f harnessFixture) quiet(name string, replace ...string) {
	f.t.Helper()
	if out := f.call(name, replace...); out != "" {
		f.t.Errorf("%s printed %s", name, out)
	}
}

// silent checks that a call printed nothing.
func (f harnessFixture) silent(out string) {
	f.t.Helper()
	if out != "" {
		f.t.Errorf("printed %s", out)
	}
}

func (f harnessFixture) load(id string) *session.Record {
	f.t.Helper()
	r, err := session.Load(f.dir, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f harnessFixture) wantState(id, activity string, inTurn bool) {
	f.t.Helper()
	if r := f.load(id); !running(r) || r.Activity != activity || r.InTurn != inTurn {
		f.t.Errorf("%c: activity %s, in turn %v, ended %v; want %s, %v", id[0], r.Activity, r.InTurn, r.Ended, activity, inTurn)
	}
}

// wantLog compares the log, "<first character of the session> <type> <data>"
// per event, and empties it.
func (f harnessFixture) wantLog(want ...string) {
	f.t.Helper()
	l, err := events.Read(f.dir, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, ev := range l.Events {
		got = append(got, ev.Session[:1]+" "+ev.Type+" "+string(ev.Data))
	}
	if !slices.Equal(got, want) {
		f.t.Errorf("events\n %s\nwant\n %s", strings.Join(got, "\n "), strings.Join(want, "\n "))
	}
	if err := os.Remove(f.meta(events.FileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		f.t.Fatal(err)
	}
}

func (f harnessFixture) edit(name, content string) {
	f.t.Helper()
	write(f.t, filepath.Join(f.dir, name), content)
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
