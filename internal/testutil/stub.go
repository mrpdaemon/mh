package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

// stubClaude logs each call's arguments (each in brackets), working directory and MH_ROLE/MH_TASK
// to $STUB_LOG, and answers the `claude plugin` queries mh makes.
const stubClaude = `#!/bin/sh
{ printf 'ARGS'; printf ' [%s]' "$@"; printf '\nPWD %s\nENV %s %s\n' "$PWD" "$MH_ROLE" "$MH_TASK"; } >> "$STUB_LOG"
case "$*" in
"plugin marketplace list --json") echo "${STUB_MARKETPLACES:-[]}" ;;
"plugin list --json") echo "${STUB_PLUGINS:-[]}" ;;
"plugin validate "*) [ -n "$STUB_VALIDATE_FAIL" ] && { echo "invalid manifest" >&2; exit 1; } ;;
esac
exit 0
`

// StubClaude puts a fake claude first on PATH, so no test runs the real one,
// and returns the log file it writes to.
func StubClaude(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "claude"), stubClaude)
	if err := os.Chmod(filepath.Join(dir, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	log := filepath.Join(t.TempDir(), "claude.log")
	t.Setenv("STUB_LOG", log)
	return log
}
