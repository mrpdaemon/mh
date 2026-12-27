package fakeagent

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestRun(t *testing.T) {
	testutil.Env(t)
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	t.Setenv(EnvRecord, record)

	var out, errb bytes.Buffer
	if code := Run(nil, strings.NewReader("the prompt"), &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	var answer map[string]any
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer["response"] != DefaultResponse || answer["status"] != "SUCCESS" || answer["conversation_id"] != DefaultSession {
		t.Errorf("default answer %v", answer)
	}
	if !strings.Contains(DefaultResponse, "## Summary\n- Findings: 0 high, 0 medium, 0 low") {
		t.Error("default response isn't a zero-count findings document")
	}
	if b, _ := os.ReadFile(record); string(b) != "the prompt" {
		t.Errorf("recorded %q", b)
	}

	script := filepath.Join(dir, "script.json")
	if err := os.WriteFile(script, []byte(`{"response":"r","status":"ERROR","exit_code":4}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvScript, script)
	args := filepath.Join(dir, "args")
	t.Setenv(EnvArgs, args)
	out.Reset()
	if code := Run([]string{"--session", "s1", "--permissions", "auto", "--read-only"}, strings.NewReader(""), &out, &errb); code != 4 {
		t.Errorf("exit %d", code)
	}
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil || answer["response"] != "r" || answer["status"] != "ERROR" || answer["conversation_id"] != "s1" {
		t.Errorf("scripted answer %v, %v", answer, err)
	}
	if b, _ := os.ReadFile(args); string(b) != "--session s1 --permissions auto --read-only\n" {
		t.Errorf("recorded arguments %q", b)
	}
	for _, bad := range []string{"--nope", "extra"} {
		if code := Run([]string{bad}, strings.NewReader(""), &out, &errb); code != 2 {
			t.Errorf("%s: exit %d", bad, code)
		}
	}

	if err := os.WriteFile(script, []byte(`{"response":"r","commands":["echo hi; exit 3","true"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errb.Reset()
	if code := Run(nil, strings.NewReader(""), &out, &errb); code != 0 || errb.String() != "hi\n" {
		t.Errorf("commands: exit %d, stderr %q", code, errb.String())
	}
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil || answer["response"] != "r\necho hi; exit 3: exit status 3\ntrue: ok\n" {
		t.Errorf("commands: answer %v, %v", answer, err)
	}

	if err := os.WriteFile(script, []byte(`{bad`), 0o644); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	if code := Run(nil, strings.NewReader(""), &out, &errb); code != 1 || !strings.Contains(errb.String(), "script") {
		t.Errorf("bad script: exit %d, stderr %q", code, errb.String())
	}
}
