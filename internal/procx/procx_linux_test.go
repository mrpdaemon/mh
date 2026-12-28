package procx

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestParseStat(t *testing.T) {
	const tail = " S 41 42 43 34817 -1 4194304 100 0 0 0 1 2 0 0 20 0 1 0 12345 1000 200 18446744073709551615"
	for _, name := range []string{"claude", "2.1.357", "tmux: server", "a) S 1 (b", ")", "(", "", "new\nline"} {
		got, err := parseStat("77 (" + name + ")" + tail)
		want := stat{name, "S", 41, 43, 34817, 123450 * time.Millisecond}
		if err != nil || got != want {
			t.Errorf("%q: got %+v, %v; want %+v", name, got, err, want)
		}
	}
	for _, line := range []string{"", "77 claude S 1", ") (", "77 (claude) S 41", "77 (claude) S x" + tail[5:]} {
		if got, err := parseStat(line); err == nil {
			t.Errorf("%q: got %+v, want an error", line, got)
		}
	}
}

func TestOddName(t *testing.T) {
	testutil.Env(t)
	const name = "a) S 1 (b"
	exe := filepath.Join(t.TempDir(), name)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, exe); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), helperVar+"=wait")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		_ = cmd.Wait()
	})
	p, err := Get(cmd.Process.Pid)
	if err != nil || p.Name != name || p.PPID != os.Getpid() {
		t.Errorf("got %+v, %v; want name %q and PPID %d", p, err, name, os.Getpid())
	}
}
