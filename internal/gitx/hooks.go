package gitx

import (
	"context"
	"os"
)

// hookEvents are all events that git knows (githooks(5)).
var hookEvents = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit", "prepare-commit-msg", "commit-msg",
	"post-commit", "pre-rebase", "post-checkout", "post-merge", "pre-push", "pre-receive", "update", "proc-receive", "post-receive",
	"post-update", "reference-transaction", "receive-report", "push-to-checkout", "pre-auto-gc", "post-rewrite", "sendemail-validate",
	"fsmonitor-watchman", "p4-changelist", "p4-prepare-changelist", "p4-post-changelist", "p4-pre-submit", "post-index-change",
}

// NoHooks returns the settings that keep git from running hooks and a file system
// monitor. With a relative path in the user's config, git would run the ones in the
// worktree, whoever wrote them. What still runs:
//   - filters and merge drivers;
//   - in git 2.54, hooks that the config names with hook.<name>.command. They're new there,
//     but hook.<event>.enabled came with 2.55. Older versions ignore it;
//   - in later versions, those of an event if the config also has hook.<event>.command, as
//     if the event were a hook's name. git then takes the setting for that hook alone.
func NoHooks() []ConfigEntry {
	off := []ConfigEntry{{"core.hooksPath", os.DevNull}, {"core.fsmonitor", "false"}}
	for _, event := range hookEvents {
		off = append(off, ConfigEntry{"hook." + event + ".enabled", "false"})
	}
	return off
}

type noHooksKey struct{}

// WithoutHooks makes every git command that's run with the context use NoHooks.
func WithoutHooks(ctx context.Context) context.Context {
	return context.WithValue(ctx, noHooksKey{}, true)
}

// contextOptions returns the options that ctx adds to a git command. Unlike entries in the
// environment, they win over those of a git -c that mh runs under.
func contextOptions(ctx context.Context) []string {
	if ctx.Value(noHooksKey{}) == nil {
		return nil
	}
	var options []string
	for _, e := range NoHooks() {
		options = append(options, "-c", e.Key+"="+e.Value)
	}
	return options
}
