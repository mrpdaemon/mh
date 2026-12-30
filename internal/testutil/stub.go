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
//
// As fx, it answers mh's queries about hooks and live sessions as fx's dev build does if
// $STUB_FX_HOOKS is "on" or "off", and fails like a stable fx otherwise. It logs those calls only
// to $STUB_LOG.hooks. Hooks need trust, which it keeps in $STUB_LOG.trust: a copy of each
// trusted file, by folder. $STUB_FX_TRUST_FAIL makes trusting fail, $STUB_FX_OTHER_HOOKS is
// JSON for more hooks in the list, $STUB_FX_REFUSED its trust_refused, and $STUB_FX_LIVE the JSON
// list of the live sessions.
const stubAgent = `#!/bin/sh
path=$PATH
PATH=$PATH:/usr/bin:/bin # for a test that sets a PATH without them
case "$1 $2" in
"hook list" | "hook trust" | "sessions --live")
	printf '%s: %s\n' "$PWD" "$*" >> "$STUB_LOG.hooks"
	[ -n "$STUB_FX_HOOKS" ] || { echo "unknown command: $1" >&2; exit 1; }
	file="$PWD/.fx/hooks.json"
	trusted="$STUB_LOG.trust/$(printf %s "$PWD" | tr / _)"
esac
case "$1 $2" in
"hook list")
	enabled=true status=waiting
	[ "$STUB_FX_HOOKS" = off ] && enabled=false
	[ -f "$trusted" ] && { status=changed; cmp -s "$file" "$trusted" && status=runs; }
	hooks=
	[ -f "$file" ] && hooks=$(sed -n 's/^ *"\([A-Za-z]*\)":.*"command": "\([^"]*\)".*/{"id":"\1","event":"\1","command":"\2","layer":"project","status":"'$status'"}/p' "$file" | paste -sd , -)
	[ -n "$STUB_FX_OTHER_HOOKS" ] && hooks="${hooks:+$hooks,}$STUB_FX_OTHER_HOOKS"
	printf '{"kind":"hook_list","enabled":%s,"workspace":"%s","trust_refused":%s,"hooks":[%s],"problems":[]}\n' $enabled "$PWD" "${STUB_FX_REFUSED:-false}" "$hooks"
	exit ;;
"hook trust")
	[ -z "$STUB_FX_TRUST_FAIL" ] || { echo "can't write hooks-trust.json" >&2; exit 1; }
	mkdir -p "$STUB_LOG.trust" && cp "$file" "$trusted"
	exit ;;
"sessions --live") printf '{"kind":"live_sessions","sessions":%s}\n' "${STUB_FX_LIVE:-[]}"; exit ;;
esac
PATH=$path /usr/bin/env > "$STUB_LOG.env"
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
