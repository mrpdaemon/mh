#!/bin/sh
# Run the lint, test and e2e targets at the same time, then print each one's
# output. Usage: check.sh <make command>. macOS's sh and make 3.81 must run it.

phases='lint test e2e'
dir=
pids=

# The live processes of all phases. On Linux they're found by a variable, since
# those in a toolbox container and those that tests detach (tmux servers,
# services) aren't below this script in the process tree. Its MH_TEST_ prefix gets
# it into the container and past testutil.Env. Elsewhere (macOS), each phase has a
# process group instead, and what tests detached can stay behind.
processes() {
	if [ -r /proc/self/environ ]; then
		grep -lsF "MH_TEST_CHECK=$dir" /proc/[0-9]*/environ | cut -d / -f 3
		return
	fi
	ps -A -o pid= -o ppid= -o pgid= -o stat= | awk -v groups="$pids" '
		BEGIN { n = split(groups, g); for (i = 1; i <= n; i++) group[g[i]] = 1 }
		$4 !~ /^Z/ { parent[$1] = $2; if ($3 in group) ours[$1] = 1 }
		END {
			do {
				found = 0
				for (p in parent)
					if (!(p in ours) && (parent[p] in ours)) { ours[p] = 1; found = 1 }
			} while (found)
			for (p in ours) print p
		}'
}

# Sort the phases by result, and write each one's header.
collect() {
	passed=
	failed=
	unfinished=
	elapsed=$(($(date +%s) - start))
	for phase in $phases; do
		if [ ! -s "$dir/$phase.status" ]; then
			unfinished="$unfinished $phase"
			echo "== $phase: interrupted (${elapsed}s)"
		elif read -r status seconds <"$dir/$phase.status" && [ "$status" = 0 ]; then
			passed="$passed $phase"
			echo "== $phase: ok (${seconds}s)"
		else
			failed="$failed $phase"
			echo "== $phase: FAILED (${seconds}s)"
		fi >"$dir/$phase.header"
	done
}

print_phases() {
	for phase in $passed $failed $unfinished; do
		cat "$dir/$phase.header" "$dir/$phase.out"
		echo
	done
}

# SIGINT comes first, since go then removes its temp files. It's repeated because
# a test that runs mh in process can catch one. The output is printed early, as
# whoever sent the signal may not wait long before SIGKILL.
interrupted() {
	trap '' HUP INT TERM PIPE
	if [ -n "$dir" ]; then
		collect
		printed=
		for sig in INT INT INT TERM TERM TERM KILL; do
			running=$(processes)
			[ -z "$running" ] || kill -s $sig $running 2>/dev/null
			if [ -z "$printed" ]; then
				print_phases 2>/dev/null
				echo "check: interrupted:$unfinished" 2>/dev/null
				printed=1
			elif [ -z "$running" ]; then
				break
			fi
			sleep 1
		done
		rm -rf "$dir"
	fi
	trap - "$1"
	kill -s "$1" $$
}

for sig in HUP INT TERM; do
	trap "interrupted $sig" $sig
done

start=$(date +%s)
dir=$(mktemp -d "${TMPDIR:-/tmp}/mh-check.XXXXXX") || exit 1
[ -r /proc/self/environ ] || set -m
for phase in $phases; do
	(
		MH_TEST_CHECK=$dir "$@" "$phase" >"$dir/$phase.out" 2>&1 </dev/null
		echo $? $(($(date +%s) - start)) >"$dir/$phase.status"
	) &
	pids="$pids $!"
done
set +m # or bash 3.2 hands the terminal to each command that follows
wait

trap 'rm -rf "$dir"; exit 1' HUP INT TERM
trap 'rm -rf "$dir"; trap - PIPE; kill -s PIPE $$' PIPE # as in make check | head
collect
print_phases
rm -rf "$dir"
failed="$failed$unfinished"
if [ -n "$failed" ]; then
	echo "check: FAILED:$failed"
	exit 1
fi
echo "check: ok (${elapsed}s)"
