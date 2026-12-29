package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

// stubAgent logs each call's arguments (each in brackets), working directory and MH_ROLE/MH_TASK
// to $STUB_LOG and its environment to $STUB_LOG.env, and answers the `claude plugin` queries mh
// makes, and the ones for the models of agy, fx and pi. With $STUB_MODELS set, the latter print the
// file in that folder that's named as the command, if there's one, or print <command>.fail to
// stderr and exit with 1. For a headless run (-p, or fx ask) it saves stdin to $STUB_LOG.stdin, prints the file $STUB_RESULT, and
// $STUB_STDERR to stderr if set, and exits with $STUB_EXIT. With $STUB_STAY set, any other call adds its PID and tmux pane to that file and
// keeps running.
const stubAgent = `#!/bin/sh
/usr/bin/env > "$STUB_LOG.env"
PATH=$PATH:/usr/bin:/bin # for a test that sets a PATH without them
models() {
	f=${STUB_MODELS:-/nonexistent}/${0##*/}
	[ -f "$f.fail" ] && { cat "$f.fail" >&2; exit 1; }
	if [ -f "$f" ]; then cat "$f"; else printf "$1"; fi
}
{ printf 'ARGS'; printf ' [%s]' "$@"; printf '\nPWD %s\nENV %s %s\n' "$PWD" "$MH_ROLE" "$MH_TASK"; } >> "$STUB_LOG"
case "$*" in
"plugin marketplace list --json") echo "${STUB_MARKETPLACES:-[]}" ;;
"plugin list --json") echo "${STUB_PLUGINS:-[]}" ;;
"plugin validate "*) [ -n "$STUB_VALIDATE_FAIL" ] && { echo "invalid manifest" >&2; exit 1; } ;;
"models") models 'stub-model\tStub Model\n' ;;
"models --json") models '{"models":[{"id":"stub/model","efforts":["low","high"]}]}\n' ;;
"--list-models "*) models 'provider  model\nstub      model\n' ;;
"-p "* | *" -p "* | "ask "*) cat > "$STUB_LOG.stdin"; [ -n "$STUB_STDERR" ] && cat "$STUB_STDERR" >&2; cat "$STUB_RESULT" || exit 99; exit "${STUB_EXIT:-0}" ;;
esac
[ -z "$STUB_STAY" ] && exit 0
echo "$$ $TMUX_PANE" >> "$STUB_STAY"
exec sleep 1000
`

// StubAgent puts a fake agent CLI called name first on PATH, and returns the
// log file it writes to. Stubs in one test all write to the last one's log.
func StubAgent(t testing.TB, name string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, name), stubAgent)
	if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	log := filepath.Join(t.TempDir(), name+".log")
	t.Setenv("STUB_LOG", log)
	return log
}

// StubClaude is StubAgent for claude, so no test runs the real one.
func StubClaude(t testing.TB) string {
	t.Helper()
	return StubAgent(t, "claude")
}
