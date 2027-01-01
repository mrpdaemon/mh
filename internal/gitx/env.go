package gitx

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// ConfigEntry is a git setting that's in no config file.
type ConfigEntry struct{ Key, Value string }

type pushBlockKey struct{}

// underPushBlock makes git commands keep the entries of AddConfig.
func underPushBlock(ctx context.Context) context.Context {
	return context.WithValue(ctx, pushBlockKey{}, true)
}

// setEnv gives cmd mh's environment, without the entries of AddConfig unless it's a
// push: those that block pushes can also break a fetch and hide a remote's URL.
func setEnv(ctx context.Context, cmd *exec.Cmd) {
	if ctx.Value(pushBlockKey{}) == nil {
		cmd.Env = StripConfig(os.Environ())
	}
}

const (
	configCount = "GIT_CONFIG_COUNT"
	configKey   = "GIT_CONFIG_KEY_"
	configValue = "GIT_CONFIG_VALUE_"
)

// ownEntries is the key of the entry that AddConfig puts before mh's own, with their
// number. Unlike a variable of its own, it stays right if another program adds entries
// or replaces them all.
const ownEntries = "mh.ownEntries"

// AddConfig returns the variables to append to env so that git commands use entries. The
// GIT_CONFIG_* entries that env has stay in effect. mh's own git commands, except for
// git push, leave these entries out.
func AddConfig(env []string, entries []ConfigEntry) ([]string, error) {
	n, err := countConfig(env)
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	var add []string
	for _, e := range append([]ConfigEntry{{ownEntries, strconv.Itoa(len(entries))}}, entries...) {
		add = append(add, fmt.Sprintf("%s%d=%s", configKey, n, e.Key), fmt.Sprintf("%s%d=%s", configValue, n, e.Value))
		n++
	}
	return append(add, fmt.Sprintf("%s=%d", configCount, n)), nil
}

// StripConfig returns env without the entries of AddConfig. The others are renumbered.
func StripConfig(env []string) []string {
	n, err := countConfig(env)
	if err != nil || n == 0 {
		return env // git reports a bad count itself
	}
	vars := map[string]string{}
	marked := false
	for _, kv := range env {
		if name, v, _ := strings.Cut(kv, "="); strings.HasPrefix(name, configKey) || strings.HasPrefix(name, configValue) {
			vars[name] = v
			marked = marked || v == ownEntries
		}
	}
	if !marked {
		return env
	}
	renamed := map[string]string{} // "" for what goes
	kept, own := 0, 0
	for i := range n {
		key, value := configKey+strconv.Itoa(i), configValue+strconv.Itoa(i)
		if own == 0 && vars[key] == ownEntries {
			own = 1
			if size, err := strconv.Atoi(vars[value]); err == nil && size > 0 {
				own += min(size, n)
			}
		}
		if own > 0 {
			own--
			renamed[key], renamed[value] = "", ""
			continue
		}
		renamed[key], renamed[value] = configKey+strconv.Itoa(kept), configValue+strconv.Itoa(kept)
		kept++
	}
	if kept == n {
		return env
	}
	stripped := make([]string, 0, len(env))
	for _, kv := range env {
		name, v, _ := strings.Cut(kv, "=")
		if name == configCount {
			continue
		}
		if to, ok := renamed[name]; !ok {
			stripped = append(stripped, kv)
		} else if to != "" {
			stripped = append(stripped, to+"="+v)
		}
	}
	if kept > 0 {
		stripped = append(stripped, fmt.Sprintf("%s=%d", configCount, kept))
	}
	return stripped
}

// countConfig returns how many GIT_CONFIG_KEY_<n> entries env has.
func countConfig(env []string) (int, error) {
	count := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, configCount+"="); ok {
			count = v // the last one wins, as in os/exec
		}
	}
	if count == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(count)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s is %q, not a number", configCount, count)
	}
	return n, nil
}
