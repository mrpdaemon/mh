package runner

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestQuote(t *testing.T) {
	argv := []string{"claude", "--model", "opus", "/mh:new-task it's a; test", "", "$HOME", "a\nb", "=x"}
	got := Quote(argv)
	want := `claude --model opus '/mh:new-task it'\''s a; test' '' '$HOME' 'a` + "\n" + `b' '=x'`
	if got != want {
		t.Fatalf("Quote = %q, want %q", got, want)
	}
	// A shell given the quoted line gets back the original argv.
	line, err := exec.Command("sh", "-c", `f() { for a in "$@"; do printf '[%s]' "$a"; done; }; f `+got).Output()
	if err != nil {
		t.Fatal(err)
	}
	var want2 strings.Builder
	for _, a := range argv {
		want2.WriteString("[" + a + "]")
	}
	if string(line) != want2.String() {
		t.Errorf("shell round trip = %q, want %q", line, want2.String())
	}
}

func TestEnviron(t *testing.T) {
	env := Environ([]string{"A=1", "MH_ROLE=x", "B=2"}, map[string]string{"MH_TASK": "t", "MH_ROLE": "a"}, map[string]string{"MH_ROLE": "coordinator"})
	want := []string{"A=1", "B=2", "MH_ROLE=coordinator", "MH_TASK=t"}
	if !slices.Equal(env, want) {
		t.Errorf("Environ = %v, want %v", env, want)
	}
	if got := strings.Join(EnvArgs(map[string]string{"B": "2", "A": "1"}), " "); got != "-e A=1 -e B=2" {
		t.Errorf("EnvArgs = %q", got)
	}
}
