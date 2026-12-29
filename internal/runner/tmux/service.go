package tmux

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner"
)

// Window options of a service's window: the service's name, and the pane that it runs in.
const (
	serviceOption     = "@mh_service"
	servicePaneOption = "@mh_service_pane"
)

// shellWait is how long RunService waits for the shell to come back after the
// service's last process ended.
const shellWait = time.Second

// RunService types a command into the shell of the service's window and presses
// Enter. It opens the window in session if there's none, or if something else
// runs in its pane. A window that it uses again is cleared first.
func (r *Runner) RunService(ctx context.Context, session, service, dir string, argv []string) (runner.Handle, error) {
	keys := Pane{Keys: runner.Quote(argv), Submit: true}
	h, p, err := r.idleServicePane(ctx, service)
	if err != nil {
		return runner.Handle{}, err
	}
	if p.id != "" && p.starting {
		// The old command is already submitted, so C-u can't clear it and another
		// typed there would queue behind it. Up withdrew the old start file before
		// releasing its lock, so replace the window with a fresh one.
		if _, err := r.run(ctx, "kill-window", "-t", h.Window); err != nil && !noServer(err) && !stderrHas(err, "can't find window") {
			return runner.Handle{}, err
		}
	} else if p.id != "" {
		if p.inMode { // copy mode would take the keys
			if _, err := r.run(ctx, "send-keys", "-t", p.id, "-X", "cancel"); err != nil {
				return runner.Handle{}, err
			}
		}
		for _, args := range [][]string{{"send-keys", "-t", p.id, "C-u"}, {"send-keys", "-R", "-t", p.id}, {"clear-history", "-t", p.id}} {
			if _, err := r.run(ctx, args...); err != nil {
				return runner.Handle{}, err
			}
		}
		return h, r.typeKeys(ctx, p.id, keys)
	}
	// The window gets its name only once it's marked, so that Find never takes it for a task's.
	w := WindowSpec{Session: session, Name: "mh-service", Dir: dir, Panes: []Pane{keys}}
	return r.openWindow(ctx, w, func(h runner.Handle, panes []string) error {
		for _, args := range [][]string{
			{"set-option", "-w", "-t", h.Window, serviceOption, service},
			{"set-option", "-w", "-t", h.Window, servicePaneOption, panes[0]},
			{"rename-window", "-t", h.Window, literal(service)},
		} {
			if _, err := r.run(ctx, args...); err != nil {
				return err
			}
		}
		return nil
	})
}

// idleServicePane returns the service's pane if it's at a shell or still starting,
// or else an empty pane. A starting pane isn't a busy program, but its
// already-submitted command can't be replaced with C-u, and tmux may report the
// shell's name before its child has exec'd it.
func (r *Runner) idleServicePane(ctx context.Context, service string) (runner.Handle, pane, error) {
	for deadline := time.Now().Add(shellWait); ; {
		h, id, err := r.servicePane(ctx, service)
		if err != nil || id == "" {
			return runner.Handle{}, pane{}, err
		}
		panes, err := r.panes(ctx)
		if err != nil {
			return runner.Handle{}, pane{}, err
		}
		i := slices.IndexFunc(panes, func(p pane) bool { return p.id == id && p.window == h.Window })
		if i >= 0 && !panes[i].dead {
			p := panes[i]
			p.starting = starting(p.pid, p.server)
			if p.starting || procx.IsShell(p.command) {
				return h, p, nil
			}
		}
		if i < 0 || panes[i].dead || time.Now().After(deadline) {
			return runner.Handle{}, pane{}, nil
		}
		select {
		case <-ctx.Done():
			return runner.Handle{}, pane{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// servicePane returns the service's window and pane. If it has several windows,
// that's the one opened last. The pane is empty if there's none.
func (r *Runner) servicePane(ctx context.Context, service string) (h runner.Handle, id string, err error) {
	out, err := r.run(ctx, "list-windows", "-a", "-F", "#{session_name}\t#{window_id}\t#{"+serviceOption+"}\t#{"+servicePaneOption+"}")
	if err != nil {
		if noServer(err) {
			err = nil
		}
		return runner.Handle{}, "", err
	}
	last := -1
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[2] != service {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(f[1], "@")); err == nil && n > last {
			last, h, id = n, runner.Handle{Session: f[0], Window: f[1]}, f[3]
		}
	}
	return h, id, nil
}

// ServiceOutput returns the service's window, and the text in its pane with some of its history.
func (r *Runner) ServiceOutput(ctx context.Context, service string) (runner.Handle, string, error) {
	h, id, err := r.servicePane(ctx, service)
	if err == nil && id == "" {
		err = fmt.Errorf("service %s has no tmux window", service)
	}
	if err != nil {
		return runner.Handle{}, "", err
	}
	text, err := r.run(ctx, "capture-pane", "-p", "-J", "-S", "-200", "-t", id)
	return h, text, err
}
