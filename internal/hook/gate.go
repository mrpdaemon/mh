package hook

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/task"
)

// gateEvent runs before each of agy's shell commands. It isn't a pipeline, as it
// needs no session: its answer is the same for every role, subagent and payload
// that has a command.
const gateEvent = "pre-tool"

const gateTimeout = 5 * time.Second // of loading the config, well within the hook's 10 s

// gate has agy ask the user before a gated command (design M2 §8.2). Its other
// answer has no decision, and must never be "allow".
func (r *run) gate() error {
	r.dialect, r.payload = agy, readAgy(r.in.Stdin)
	if r.findTask(); r.taskDir == "" {
		return nil
	}
	line := r.payload.CommandLine
	cmd := gates.Match(line, gates.Always)
	if !r.managed && !r.confirmTask() {
		if cmd == nil {
			return nil
		}
		// Without a tasks_dir, mh can't tell whether the task is active, so it asks.
		if paths, _ := loadPaths(); filepath.IsAbs(paths.TasksDir) {
			return nil
		}
	}
	if line == "" {
		r.fail(errors.New("the payload has no toolCall.args.CommandLine"))
	}
	if cmd == nil {
		r.fail(safely(func() (err error) { cmd, err = r.gatedPush(line); return err }))
	}
	var out agyOutput
	if cmd != nil {
		out.Decision, out.Reason = "force_ask", "mh asks the user before every `"+strings.Join(cmd, " ")+"`."
	}
	return r.write(out)
}

// gatedPush loads the config only if line pushes, since most commands don't.
func (r *run) gatedPush(line string) (gates.Command, error) {
	cmd := gates.Match(line, gates.Pushes)
	if cmd == nil {
		return nil, nil
	}
	f, err := task.Load(r.taskDir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.ctx, gateTimeout)
	defer cancel()
	l, err := config.Load(ctx, config.Options{})
	if l == nil {
		return nil, err
	}
	if !gates.GatesPushes(l.Config, f.Worktrees) {
		cmd = nil
	}
	return cmd, err // an invalid config still says how the repos deliver
}
