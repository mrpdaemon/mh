#!/bin/sh
# Measure what a process start costs on this machine, from sh and from a Go test
# binary, and print it as Markdown tables. On GitHub's Macs, also time three
# git-heavy packages with and without Spotlight. The workflow "probe" runs it.
# macOS's sh and make 3.81 must run it.

cd "$(dirname "$0")/.." || exit 1
export LC_ALL=C

starts=300
ab_pkgs='./internal/landing ./internal/cleanup ./internal/task' # three at once, as CI does on 3 CPUs
failed=

dir=$(mktemp -d "${TMPDIR:-/tmp}/mh-probe.XXXXXX") || exit 1
trap 'rm -rf "$dir"' EXIT
trap 'exit 1' HUP INT TERM
report=$dir/report.md

say() {
	printf '%s\n' "$*" >>"$report"
}

# Print the report so far, so that a job that's cancelled later keeps it.
publish() {
	cat "$report"
	[ -z "$GITHUB_STEP_SUMMARY" ] || cat "$report" >>"$GITHUB_STEP_SUMMARY"
	: >"$report"
}

progress() {
	echo "probe: $*" >&2
}

# Show the output of what failed, and carry on: a Mac is too hard to get to lose
# the other numbers.
failure() {
	failed=1
	progress "FAILED: $*"
	cat "$dir/out" >&2
}

# row <started from> <total in s, empty if it failed> <command...>
row() {
	from=$1
	total=$2
	shift 2
	if [ -n "$total" ]; then
		say "$(echo "$total" | awk -v n=$starts '{ printf "| %6.2f ms | %6d | %6.2f s", $1 * 1000 / n, n, $1 }') | $(printf '%-12s' "$from") | \`$*\` |"
	else
		say "|    failed |      - |        - | $(printf '%-12s' "$from") | \`$*\` |"
	fi
}

# Time a command's starts from sh. bash does the timing, since sh may lack `time`.
from_sh() {
	progress "$starts starts from sh: $*"
	"$@" >"$dir/out" 2>&1 # the first start can be slower
	if total=$(cd "$dir/repo" && bash -c 'TIMEFORMAT=%3R; { time "$@" >"$0" 2>&1; } 2>&1' "$dir/out" \
		sh -c 'i=0; while [ $i -lt '$starts' ]; do "$@" || exit; i=$((i + 1)); done' sh "$@"); then
		row sh "$total" "$@"
	else
		failure "$*"
		row sh '' "$@"
	fi
}

# go_row <benchmark> <command...>: a row from the benchmark output in $dir/out.
go_row() {
	total=$(awk -v name="BenchmarkProcessStart/$1" -v n=$starts '
		{ sub(/-[0-9]+$/, "", $1) }
		$1 == name && $2 == n && $4 == "ns/op" { printf "%.6f", $3 * n / 1e9 }' "$dir/out")
	shift
	[ -n "$total" ] || failure "$* from Go"
	row 'Go test' "$total" "$@"
}

from_go() {
	progress "$starts starts each from a Go test binary: $1"
	MH_TEST_PROBE_GIT=$1 make test PKG=./internal/gitx RUN='^$$' \
		TESTFLAGS="-count=1 -bench=ProcessStart -benchtime=${starts}x" >"$dir/out" 2>&1
	[ -n "$2" ] || go_row true /usr/bin/true
	go_row version "$1" --version
	go_row rev-parse "$1" rev-parse --is-inside-work-tree
}

spotlight() {
	mdutil -a -s 2>&1 | tr -s '\n\t ' ' '
}

# Run the tests of $ab_pkgs at once. Sets $each to the time of each package as go
# reports it, without the build, and $sum to their sum, or to nothing if one failed.
ab_time() {
	progress "$ab_pkgs, $1"
	make test PKG="$ab_pkgs" TESTFLAGS=-count=1 >"$dir/out" 2>&1
	each=$(awk '$1 == "ok" { sub(/.*\//, "", $2); sub(/s$/, "", $3); printf "%s%s %.1f", sep, $2, $3; sep = ", " }' "$dir/out")
	sum=$(awk -v pkgs="$ab_pkgs" '
		$1 == "ok" { sub(/s$/, "", $3); sum += $3; n++ }
		END { if (n == split(pkgs, p, " ")) printf "%.1f", sum }' "$dir/out")
	[ -n "$sum" ] || failure "$ab_pkgs, $1"
	progress "$1: ${sum:-failed} ($each)"
}

ab_row() {
	ab_time "$1"
	say "$(printf '| %8s | %-44s | %s |' "${sum:-failed}" "$each" "$1")"
}

os=$(uname -s)
git_path=$(command -v git) || { echo 'probe: no git on PATH' >&2; exit 1; }
xcode_git=
if [ "$os" = Darwin ]; then
	memory=$(sysctl -n hw.memsize)
	version="macOS $(sw_vers -productVersion)"
	xcode_git=$(xcrun -f git) || progress 'xcrun finds no git'
	[ "$xcode_git" != "$git_path" ] || xcode_git=
else
	memory=$(awk '$1 == "MemTotal:" { printf "%.0f", $2 * 1024 }' /proc/meminfo)
	version=$(uname -r)
fi

# The repo's and the user's git config stay out of the numbers, as in mh's tests.
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
git init -q "$dir/repo" || exit 1

say "### Process start on $os $(uname -m)"
say
say "- System: $version${ImageVersion:+, runner image $ImageOS $ImageVersion}"
say "- CPUs: $(getconf _NPROCESSORS_ONLN), memory: $(echo "$memory" | awk '{ printf "%.1f GiB", $1 / 1024 ^ 3 }')"
say "- git on \`PATH\`: \`$git_path\`, $("$git_path" --version)"
[ -z "$xcode_git" ] || say "- git from \`xcrun -f git\`: \`$xcode_git\`, $("$xcode_git" --version)"
say
say '| per start | starts |    total | started from | command |'
say '|----------:|-------:|---------:|--------------|---------|'
from_sh /usr/bin/true
for git in "$git_path" ${xcode_git:+"$xcode_git"}; do
	from_sh "$git" --version
	from_sh "$git" rev-parse --is-inside-work-tree
done
from_go "$git_path" ''
[ -z "$xcode_git" ] || from_go "$xcode_git" skip-true

publish

# Only on a hosted runner: it turns Spotlight off for good.
if [ "$os" = Darwin ] && [ "$GITHUB_ACTIONS" = true ]; then
	say
	say "### Spotlight: \`make test PKG='$ab_pkgs' TESTFLAGS=-count=1\`"
	say
	before=$(spotlight)
	say '|  sum (s) | each package (s)                             | run |'
	say '|---------:|----------------------------------------------|-----|'
	ab_time 'warm-up, not measured'
	ab_row 'before, 1st'
	ab_row 'before, 2nd'
	progress 'sudo mdutil -a -i off'
	sudo mdutil -a -i off >&2 # the status below says whether it worked
	after=$(spotlight)
	ab_row 'after `mdutil -a -i off`, 1st'
	ab_row 'after `mdutil -a -i off`, 2nd'
	say
	say "- \`mdutil -a -s\` before: $before"
	say "- \`mdutil -a -s\` after: $after"
	publish
fi

if [ -n "$failed" ]; then
	echo 'probe: FAILED: see the output of what failed above' >&2
	exit 1
fi
