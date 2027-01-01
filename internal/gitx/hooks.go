package gitx

import (
	"context"
	"os"
)

// NoHooks returns the settings that keep git from running hooks and a file system
// monitor. With a relative path in the user's config, git would run the ones in the
// worktree, whoever wrote them. Hooks that the config names with hook.<name>.command,
// filters and merge drivers still run.
func NoHooks() []ConfigEntry {
	return []ConfigEntry{{"core.hooksPath", os.DevNull}, {"core.fsmonitor", "false"}}
}

type noHooksKey struct{}

// WithoutHooks makes every git command that's run with the context use NoHooks.
func WithoutHooks(ctx context.Context) context.Context {
	return context.WithValue(ctx, noHooksKey{}, true)
}

// contextArgs returns the arguments that ctx puts before a git command.
func contextArgs(ctx context.Context) []string {
	if ctx.Value(noHooksKey{}) == nil {
		return nil
	}
	var args []string
	for _, e := range NoHooks() {
		args = append(args, "-c", e.Key+"="+e.Value)
	}
	return args
}
