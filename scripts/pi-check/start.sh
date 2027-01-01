#!/bin/sh
# Starts a coordinator in the installed pi, with a fake model and a temporary home. README.md says how to use it.
set -eu

repo=$(cd "$(dirname "$0")/../.." && pwd)
for tool in pi node tmux git make pkill; do
	command -v "$tool" >/dev/null || { echo "$tool isn't on PATH" >&2; exit 1; }
done
pi=$(readlink -f "$(command -v pi)")
make -C "$repo" build

root=$(mktemp -d /tmp/mh-pi-check-XXXXXX)
home=$root/home/user
socket=$(basename "$root")
mkdir -p "$home/.config/mh" "$home/.pi/agent" "$home/tasks" "$root/bin" "$root/tmux" "$root/payloads"
cp "$repo/bin/mh" "$root/mh-real"

# Saves what the extension sends. With exec, mh is still pi's child, which is how mh finds pi's process.
cat > "$root/bin/mh" <<END
#!/bin/sh
echo "\$(date +%T.%3N) \$\$ mh \$*" >> $root/mh.log
if [ "\$1" = hook ]; then
	payload=$root/payloads/\$(date +%s%N)-\$2.json
	cat > "\$payload"
	exec $root/mh-real "\$@" < "\$payload"
fi
exec $root/mh-real "\$@"
END
# tmux would start a login shell, whose profile may change PATH.
printf '#!/bin/sh\nexec /bin/sh "$@"\n' > "$root/bin/shell"
cat > "$root/in" <<END
#!/bin/sh
exec env -i HOME=$home XDG_CONFIG_HOME=$home/.config XDG_DATA_HOME=$home/.local/share \\
	XDG_STATE_HOME=$home/.local/state XDG_CACHE_HOME=$home/.cache MH_CONFIG=$home/.config/mh/config.toml \\
	PI_CODING_AGENT_DIR=$home/.pi/agent PI_OFFLINE=1 PATH=$root/bin:$(dirname "$(command -v node)"):/usr/bin:/bin \\
	SHELL=$root/bin/shell TMUX_TMPDIR=$root/tmux TERM=xterm-256color LANG=C.UTF-8 HISTFILE=/dev/null \\
	GIT_CONFIG_GLOBAL=$root/gitconfig GIT_CONFIG_NOSYSTEM=1 MH_FAKE_SCRIPT=$root/fake-agent.json "\$@"
END
cat > "$root/stop" <<END
#!/bin/sh
$root/in tmux -L $socket kill-server 2>/dev/null
kill \$(cat $root/server.pid) 2>/dev/null
# Runs outlive a killed pi. mh gives a run's harness 10 seconds to end.
pkill -f '^$root/mh-real agent run '
sleep 2
tries=0
while pgrep -f '^$root/mh-real agent run ' >/dev/null && [ "\$tries" -lt 100 ]; do
	tries=\$((tries + 1))
	sleep 0.1
done
rm -rf $root
END
chmod +x "$root/bin/mh" "$root/bin/shell" "$root/in" "$root/stop"
trap '[ $? = 0 ] || "$root/stop"' EXIT
ln -s "$pi" "$root/bin/pi"
echo '{}' > "$root/fake-agent.json"
printf '[user]\n\tname = mh check\n\temail = mh-check@example.com\n[init]\n\tdefaultBranch = main\n' > "$root/gitconfig"

"$root/in" node "$repo/scripts/pi-check/fake-model.mjs" "$root" > "$root/server.out" 2>&1 &
echo $! > "$root/server.pid"
tries=0
until [ -s "$root/port" ]; do
	tries=$((tries + 1))
	[ "$tries" -lt 50 ] || { cat "$root/server.out" >&2; exit 1; }
	sleep 0.1
done

model='"reasoning": true, "contextWindow": 100000, "maxTokens": 8000'
cat > "$home/.pi/agent/models.json" <<END
{"providers": {"fake": {"baseUrl": "http://127.0.0.1:$(cat "$root/port")/v1", "api": "openai-completions", "apiKey": "none",
  "models": [{"id": "coordinator", $model}, {"id": "other", $model}, {"id": "builder", $model}]}}}
END
echo '{"defaultProvider": "fake", "defaultModel": "other", "compaction": {"keepRecentTokens": 200}}' > "$home/.pi/agent/settings.json"
cat > "$home/.config/mh/config.toml" <<END
[paths]
code_dir = "$home"
[repos.app]
path = "$home/app"
delivery = "merge"
[runner.tmux]
socket = "$socket"
[roles]
profile = "check"
[profiles.check.roles.coordinator]
harness = "pi"
model = "fake/coordinator"
effort = "medium"
[profiles.check.roles.builder]
harness = "pi"
model = "fake/builder"
[profiles.check.roles.explorer]
harness = "fake"
[profiles.check.roles.reviewer]
harness = "fake"
[harnesses.pi]
launch_args = [${PI_CHECK_ARGS:-}]
END
"$root/in" git init -q --bare "$root/app.git"
"$root/in" git clone -q "$root/app.git" "$home/app" 2>/dev/null
"$root/in" git -C "$home/app" commit -q --allow-empty -m "Start"
"$root/in" git -C "$home/app" push -q origin main

cd "$home"
"$root/in" mh task new demo --repos app --from "the pi check"
cat <<END

Folder:  $root
Watch:   $root/in tmux -L $socket attach -t home:demo
Run mh:  $root/in mh task status demo
Stop:    $root/stop
END
