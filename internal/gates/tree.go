package gates

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/runner"
)

// gitParameters is how git -c passes its settings on. git reads it after the GIT_CONFIG_*
// entries, so a setting there would win over mh's.
const gitParameters = "GIT_CONFIG_PARAMETERS"

// TreeEnv returns env for the session or a process of the task in taskDir, if that's
// Untrusted: with the block of PushBlock, and with git's hooks off. Unlike a list to append,
// it has no name twice, as exec needs it.
func TreeEnv(ctx context.Context, c *config.Config, taskDir string, env []string) ([]string, error) {
	env = gitx.StripConfig(runner.Unset(env, []string{gitParameters}))
	block, err := PushBlock(gitx.WithoutHooks(ctx), c, taskDir, env)
	if err != nil {
		return nil, err
	}
	off, err := gitx.AddNoHooks(slices.Concat(env, block))
	if err != nil {
		return nil, fmt.Errorf("can't turn off git hooks, since %w", err)
	}
	set := map[string]string{}
	for _, kv := range slices.Concat(block, off) {
		name, value, _ := strings.Cut(kv, "=")
		set[name] = value
	}
	return runner.Environ(env, set), nil
}
