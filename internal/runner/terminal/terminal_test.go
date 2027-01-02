package terminal

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// ownSettings gives the test the git settings that mh gives to an agent.
func ownSettings(t *testing.T) {
	t.Helper()
	vars, err := gitx.AddNoHooks(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range vars {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
}

func TestOpen(t *testing.T) {
	var dir, argv0 string
	var argv, env []string
	r := &Runner{Exec: func(d, a0 string, a, e []string) error {
		dir, argv0, argv, env = d, a0, a, e
		return nil
	}}
	testutil.Env(t)
	t.Setenv("MH_ROLE", "stale")
	testutil.SetSSHVars(t)
	_, err := r.Open(context.Background(), runner.SessionSpec{
		Task: "t1", TaskDir: "/tasks/t1",
		Env:          map[string]string{"MH_TASK": "t1"},
		AgentEnv:     map[string]string{"MH_ROLE": "coordinator"},
		AgentUnset:   testutil.SSHVars,
		AgentCommand: []string{"sh", "-c", "true"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sh, _ := exec.LookPath("sh")
	if dir != "/tasks/t1" || argv0 != sh || !slices.Equal(argv, []string{"sh", "-c", "true"}) {
		t.Errorf("exec %q %q %v", dir, argv0, argv)
	}
	if !slices.Contains(env, "MH_ROLE=coordinator") || !slices.Contains(env, "MH_TASK=t1") || slices.Contains(env, "MH_ROLE=stale") {
		t.Errorf("env = %v", env)
	}
	testutil.CheckSSHVars(t, "agent", strings.Join(env, "\n"), false)
	if _, ok, _ := r.Find(context.Background(), "t1", "/tasks/t1"); ok {
		t.Error("Find found something")
	}
	if _, ok, _ := r.FindPane(context.Background(), "%1"); ok {
		t.Error("FindPane found something")
	}
	ownSettings(t)
	_, err = r.Open(context.Background(), runner.SessionSpec{AgentCommand: []string{"sh", "-c", "true"}, AgentWrapper: []string{"env", "A=b"}})
	wrapper, _ := exec.LookPath("env")
	if err != nil || argv0 != wrapper || !slices.Equal(argv, []string{"env", "A=b", "sh", "-c", "true"}) {
		t.Errorf("with a wrapper: %v, exec %q %v", err, argv0, argv)
	}
	if strings.Contains(strings.Join(env, "\n"), "GIT_CONFIG_COUNT") {
		t.Errorf("mh's settings for another agent are passed on: %q", env)
	}
	argv = nil
	if _, err := r.Open(context.Background(), runner.SessionSpec{AgentCommand: []string{"mh-no-such-binary"}, AgentWrapper: []string{"env"}}); err == nil || argv != nil {
		t.Errorf("a missing binary behind a wrapper: %v, ran %v", err, argv)
	}
	build := func() (runner.SessionSpec, error) { return runner.SessionSpec{AgentCommand: []string{"sh"}}, nil }
	if _, err := r.Relaunch(context.Background(), runner.Handle{}, "/tasks/t1", build); err == nil || argv != nil {
		t.Errorf("Relaunch = %v, ran %v", err, argv)
	}
	if _, err := r.Open(context.Background(), runner.SessionSpec{AgentCommand: []string{"mh-no-such-binary"}}); err == nil {
		t.Error("Open with a missing binary succeeded")
	}
}
