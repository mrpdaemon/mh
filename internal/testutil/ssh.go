package testutil

import (
	"slices"
	"strings"
	"testing"
)

// SSHVars are the variables that mh removes from agy's environment by default.
var SSHVars = []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"}

// SetSSHVars sets SSHVars, and SSH_AUTH_SOCK, which agy keeps, as in an SSH session.
func SetSSHVars(t testing.TB) {
	t.Helper()
	for _, name := range append(slices.Clone(SSHVars), "SSH_AUTH_SOCK") {
		t.Setenv(name, "test-"+name)
	}
}

// CheckSSHVars checks what SetSSHVars set in a process's environment, given as
// env prints it: SSH_AUTH_SOCK must be there, and SSHVars all with their values
// or none at all, not even empty.
func CheckSSHVars(t testing.TB, who, env string, want bool) {
	t.Helper()
	lines := strings.Split(env, "\n")
	check := func(name string, want bool) {
		t.Helper()
		i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, name+"=") })
		switch {
		case !want && i >= 0:
			t.Errorf("%s: %s is set: %q", who, name, lines[i])
		case want && i < 0:
			t.Errorf("%s: %s is missing", who, name)
		case want && lines[i] != name+"=test-"+name:
			t.Errorf("%s: %s has another value: %q", who, name, lines[i])
		}
	}
	check("SSH_AUTH_SOCK", true)
	for _, name := range SSHVars {
		check(name, want)
	}
}
