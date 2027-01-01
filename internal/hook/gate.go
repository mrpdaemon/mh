package hook

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/task"
)

// gateEvent runs before each shell command, if the harness has a gate. It isn't a pipeline, as it
// needs no session: whether a command is gated is the same for every role, subagent
// and payload that has one.
const gateEvent = "pre-tool"

const gateTimeout = 5 * time.Second // of loading the config, well within the hook's 10 s

// The reasons to ask when mh can't tell whether a command is gated.
const (
	uncheckedCommand = "mh asks the user, since it couldn't check this command."
	uncheckedPush    = "mh asks the user, since it couldn't check this push: its config or the task's can't be loaded."
)

// gate has the harness ask the user before a gated command (design M2 §8.2).
func (r *run) gate(d dialect) error {
	var reason string
	var active bool
	if err := safely(func() error { reason, active = r.judge(d); return nil }); err != nil {
		if !d.asksUnchecked {
			return err
		}
		r.fail(err)
		reason, active = uncheckedCommand, true
	}
	if !active {
		return nil
	}
	return r.write(d.gate(&r.payload, reason))
}

// judge returns the reason to ask the user, or "" for a command that isn't
// gated. active is false outside active tasks, where the call gets no answer.
func (r *run) judge(d dialect) (reason string, active bool) {
	r.dialect, r.payload = d, d.read(r.in.Stdin)
	if r.findTask(); r.taskDir == "" {
		return "", false
	}
	cmd := gates.Match(r.payload.CommandLine, slices.Concat(gates.Always, gates.Issues, gates.PRs))
	push := gates.Match(r.payload.CommandLine, gates.Pushes)
	if !r.managed && !r.confirmTask() {
		unsure := d.asksUnchecked && (push != nil || !r.payload.HasCommand)
		if cmd == nil && !unsure {
			return "", false
		}
		// Without a tasks_dir, mh can't tell whether the task is active, so it asks.
		if paths, _ := loadPaths(); filepath.IsAbs(paths.TasksDir) {
			return "", false
		}
	}
	if !r.payload.HasCommand && !r.payload.NoCommand {
		r.fail(fmt.Errorf("the payload has no %s", d.commandField))
		if d.asksUnchecked {
			return uncheckedCommand, true
		}
	}
	if cmd == nil && push != nil { // most commands don't push, and don't need the config
		var gated, known bool
		r.fail(safely(func() (err error) { gated, known, err = r.gatesPushes(); return err }))
		if gated {
			cmd = push
		} else if !known && d.asksUnchecked {
			return uncheckedPush, true
		}
	}
	if cmd == nil {
		return "", true
	}
	return "mh asks the user before every `" + strings.Join(cmd, " ") + "`.", true
}

// gatesPushes reports whether the task's pushes are gated. known is false if mh
// can't load what it needs to tell.
func (r *run) gatesPushes() (gated, known bool, err error) {
	f, err := task.Load(r.taskDir)
	if err != nil {
		return false, false, err
	}
	if gates.Untrusted(f) { // gated whatever the config says
		return true, true, nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, gateTimeout)
	defer cancel()
	l, err := config.Load(ctx, config.Options{})
	if l == nil {
		return false, false, err
	}
	return gates.GatesPushes(l.Config, f), true, err // an invalid config still says how the repos deliver
}
