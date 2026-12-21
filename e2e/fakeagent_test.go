package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestFakeAgent(t *testing.T) {
	e := testutil.Env(t)
	cmd := exec.Command(mhBin, "internal", "fake-agent", "--session", "s1")
	cmd.Stdin = strings.NewReader("prompt")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("fake-agent: %v", err)
	}
	var answer map[string]any
	if err := json.Unmarshal(out, &answer); err != nil || answer["conversation_id"] != "s1" || answer["status"] != "SUCCESS" {
		t.Errorf("answer %s, %v", out, err)
	}

	script := filepath.Join(e.Root, "script.json")
	if err := os.WriteFile(script, []byte(`{"exit_code":5}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(mhBin, "internal", "fake-agent")
	cmd.Env = append(os.Environ(), "MH_FAKE_SCRIPT="+script)
	err = cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 5 {
		t.Errorf("scripted exit: %v", err)
	}

	help, _ := exec.Command(mhBin, "--help").Output()
	if strings.Contains(string(help), "internal") {
		t.Error("mh --help lists the hidden internal command")
	}
}
