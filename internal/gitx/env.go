package gitx

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

// ConfigEntry is a git setting that's in no config file.
type ConfigEntry struct{ Key, Value string }

type pushBlockKey struct{}

// underPushBlock makes git commands keep the entries of AddPushBlock.
func underPushBlock(ctx context.Context) context.Context {
	return context.WithValue(ctx, pushBlockKey{}, true)
}

// environ returns the environment of a git command. It's mh's own, except for the push
// block unless this is a push, since the block can also break a fetch and hide a remote's
// URL. mh's own environment may already turn off hooks, and that stays.
func environ(ctx context.Context) []string {
	if ctx.Value(pushBlockKey{}) != nil {
		return os.Environ()
	}
	return stripConfig(os.Environ(), pushBlockMark)
}

const (
	configCount = "GIT_CONFIG_COUNT"
	configKey   = "GIT_CONFIG_KEY_"
	configValue = "GIT_CONFIG_VALUE_"
)

// Each group of entries that mh adds follows an entry with one of these keys, whose value
// is the size of the group. Unlike a variable of its own, it stays right if another program
// adds entries or replaces them all.
const (
	pushBlockMark = "mh.pushBlock"
	noHooksMark   = "mh.noHooks"
)

// AddPushBlock returns the variables to append to env so that git commands use entries,
// which block pushes. The GIT_CONFIG_* entries that env has stay in effect. mh's own git
// commands leave these entries out, except for git push.
func AddPushBlock(env []string, entries []ConfigEntry) ([]string, error) {
	return addConfig(env, pushBlockMark, entries)
}

// AddNoHooks is AddPushBlock for the settings of NoHooks, which mh's own git commands keep.
func AddNoHooks(env []string) ([]string, error) {
	return addConfig(env, noHooksMark, NoHooks())
}

func addConfig(env []string, mark string, entries []ConfigEntry) ([]string, error) {
	n, err := countConfig(env)
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	var add []string
	for _, e := range append([]ConfigEntry{{mark, strconv.Itoa(len(entries))}}, entries...) {
		add = append(add, fmt.Sprintf("%s%d=%s", configKey, n, e.Key), fmt.Sprintf("%s%d=%s", configValue, n, e.Value))
		n++
	}
	return append(add, fmt.Sprintf("%s=%d", configCount, n)), nil
}

// HooksOff reports whether env has the entries of AddNoHooks.
func HooksOff(env []string) bool {
	return len(stripConfig(env, noHooksMark)) != len(env)
}

// StripConfig returns env without the entries of AddPushBlock and AddNoHooks. The others
// are renumbered.
func StripConfig(env []string) []string {
	return stripConfig(env, pushBlockMark, noHooksMark)
}

func stripConfig(env []string, marks ...string) []string {
	n, err := countConfig(env)
	if err != nil || n == 0 {
		return env // git reports a bad count itself
	}
	vars := map[string]string{}
	marked := false
	for _, kv := range env {
		if name, v, _ := strings.Cut(kv, "="); strings.HasPrefix(name, configKey) || strings.HasPrefix(name, configValue) {
			vars[name] = v
			marked = marked || slices.Contains(marks, v)
		}
	}
	if !marked {
		return env
	}
	renamed := map[string]string{} // "" for what goes
	kept, own := 0, 0
	for i := range n {
		key, value := configKey+strconv.Itoa(i), configValue+strconv.Itoa(i)
		if own == 0 && slices.Contains(marks, vars[key]) {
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
