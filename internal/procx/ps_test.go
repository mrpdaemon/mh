package procx

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func needPS(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/bin/ps"); err != nil {
		t.Skip("no /bin/ps")
	}
}

func TestParsePS(t *testing.T) {
	for _, tt := range []struct {
		name, out string
		want      Proc
	}{
		{"path with spaces", "  501 S+   ttys001 Tue Dec 22 21:44:01 2026     /Applications/My App.app/Contents/MacOS/My  App\n",
			Proc{7, 501, time.Date(2026, 12, 22, 21, 44, 1, 0, time.UTC), "My  App", false}},
		{"padded day, login shell", "1 Ss ttys001 Fri Jan  2 03:04:05 2026 -zsh\n",
			Proc{7, 1, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "-zsh", false}},
		{"session without a terminal", "501 Ss ?? Fri Jan  2 03:04:05 2026 /opt/tool\n",
			Proc{7, 501, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "tool", true}},
		{"Linux", "501 Ssl ? Fri Jan  2 03:04:05 2026 tool\n",
			Proc{7, 501, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "tool", true}},
		{"no terminal, in its parent's session", "501 S ?? Fri Jan  2 03:04:05 2026 tool\n",
			Proc{7, 501, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "tool", false}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePS(7, tt.out)
			if err != nil || got != tt.want {
				t.Errorf("got %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
	for _, out := range []string{
		"501 Z+ ttys001 Tue Dec 22 21:44:01 2026 (claude)\n",
		"501 Z+ ttys001 Tue Dec 22 21:44:01 2026     \n",
		"501 Z+ - (claude)\n",
		"  501 Z\n",
	} {
		if _, err := parsePS(7, out); !errors.Is(err, ErrGone) {
			t.Errorf("zombie %q: got %v, want ErrGone", out, err)
		}
	}
	for _, out := range []string{"", "\n", "501\n", "501 S ?? Tue Dec 22 21:44:01 2026\n", "x S ?? Tue Dec 22 21:44:01 2026 sh\n", "501 S ?? mar. 22 dez 21:44:01 2026 sh\n"} {
		if p, err := parsePS(7, out); err == nil || errors.Is(err, ErrGone) {
			t.Errorf("%q: got %+v, %v; want a parse error", out, p, err)
		}
	}
}

func TestPSAgreesWithGet(t *testing.T) {
	needPS(t)
	testutil.Env(t)
	t.Setenv("TZ", "America/New_York")
	detached, _ := start(t, testBinary(t), "wait", true)
	for _, pid := range []int{os.Getpid(), detached} {
		want, err := Get(pid)
		if err != nil {
			t.Fatal(err)
		}
		got, err := psGet(pid)
		if err != nil {
			t.Fatal(err)
		}
		if got.PID != want.PID || got.PPID != want.PPID || !SameStart(got.Start, want.Start) || got.detached != want.detached {
			t.Errorf("ps gives %+v, Get %+v", got, want)
		}
		if pid == detached && !got.detached {
			t.Errorf("%+v isn't detached", got)
		}
	}
}
