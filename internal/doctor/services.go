package doctor

import (
	"context"
	"io"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/service"
)

func (c *checker) checkServices(ctx context.Context) {
	if len(c.l.Config.Services) == 0 {
		return
	}
	m, err := service.New(c.l.Config, io.Discard)
	if err != nil {
		c.fail("services", "set $HOME", "not checked: %v", err)
		return
	}
	valid := map[string]*config.Service{}
	for name, s := range m.Services {
		if !c.invalidService(name) { // config reports it
			valid[name] = s
		}
	}
	m.Services = valid
	for _, r := range m.StatusAll(ctx) {
		key := config.KeyPath("services", r.Name)
		switch {
		case r.Err != nil:
			c.fail(r.Name, "correct "+key+".check, or what keeps it from running", "can't be checked: %v", r.Err)
		case r.State == service.StateStarting:
			c.ok(r.Name, "starting; mh started it (PID %d), and its check doesn't pass yet", r.PID)
		case r.State == service.StateDown && strings.TrimSpace(valid[r.Name].Start) != "":
			c.ok(r.Name, "down; mh starts it when it's needed")
		case r.State == service.StateDown:
			c.warn(r.Name, "start it yourself, or set "+key+".start so that mh does", "down, and it has no start command: its check failed (%s)", r.Failure)
		case r.PID != 0:
			c.ok(r.Name, "up; mh started it (PID %d)", r.PID)
		default:
			c.ok(r.Name, "up")
		}
	}
}

func (c *checker) invalidService(name string) bool {
	key := config.KeyPath("services", name)
	for _, ke := range keyErrors(c.loadErrs...) {
		if ke.Key == key || strings.HasPrefix(ke.Key, key+".") {
			return true
		}
	}
	return false
}
