package gitx_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestStripConfig(t *testing.T) {
	own := []gitx.ConfigEntry{{Key: "a.b", Value: "1"}, {Key: "c.d", Value: "x=y"}}
	add := func(env ...string) []string {
		t.Helper()
		vars, err := gitx.AddPushBlock(env, own)
		if err != nil {
			t.Fatal(err)
		}
		return append(env, vars...)
	}
	user := []string{"HOME=/h", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=u.v", "GIT_CONFIG_VALUE_0=w"}
	noHooks := func(env ...string) []string {
		t.Helper()
		vars, err := gitx.AddNoHooks(env)
		if err != nil {
			t.Fatal(err)
		}
		return append(env, vars...)
	}
	// What another program adds after mh's entries.
	later := append(add(user...), "GIT_CONFIG_KEY_4=l.m", "GIT_CONFIG_VALUE_4=n", "GIT_CONFIG_COUNT=5")

	for name, c := range map[string]struct{ env, want []string }{
		"none":     {user, user},
		"only own": {add("HOME=/h"), []string{"HOME=/h"}},
		"after the user's": {add(user...),
			[]string{"HOME=/h", "GIT_CONFIG_KEY_0=u.v", "GIT_CONFIG_VALUE_0=w", "GIT_CONFIG_COUNT=1"}},
		"before others": {later, []string{"HOME=/h", "GIT_CONFIG_KEY_0=u.v", "GIT_CONFIG_VALUE_0=w",
			"GIT_CONFIG_KEY_1=l.m", "GIT_CONFIG_VALUE_1=n", "GIT_CONFIG_COUNT=2"}},
		"added twice": {add(later...), []string{"HOME=/h", "GIT_CONFIG_KEY_0=u.v", "GIT_CONFIG_VALUE_0=w",
			"GIT_CONFIG_KEY_1=l.m", "GIT_CONFIG_VALUE_1=n", "GIT_CONFIG_COUNT=2"}},
		"no hooks":  {noHooks(add(user...)...), []string{"HOME=/h", "GIT_CONFIG_KEY_0=u.v", "GIT_CONFIG_VALUE_0=w", "GIT_CONFIG_COUNT=1"}},
		"bad count": {append(add(), "GIT_CONFIG_COUNT=x"), append(add(), "GIT_CONFIG_COUNT=x")},
	} {
		if got := gitx.StripConfig(slices.Clone(c.env)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}

	// A program that replaces all entries leaves mh's behind, beyond the count.
	replaced := append(add(), "GIT_CONFIG_KEY_0=u.v", "GIT_CONFIG_VALUE_0=w", "GIT_CONFIG_COUNT=1")
	if got := gitx.StripConfig(replaced); !slices.Contains(got, "GIT_CONFIG_KEY_0=u.v") || got[len(got)-1] != "GIT_CONFIG_COUNT=1" {
		t.Errorf("replaced: %q", got)
	}
}

// mh's git has the user's own entries of the environment and those that turn off hooks, but
// not the push block.
func TestPushBlockIsLeftOut(t *testing.T) {
	code, clone, wt, head, _ := prWorktree(t)
	setenv := func(vars []string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for _, kv := range vars {
			k, v, _ := strings.Cut(kv, "=")
			t.Setenv(k, v)
		}
	}
	origin := testutil.Git(t, clone, "config", "remote.origin.url")
	setenv([]string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=remote.user.url", "GIT_CONFIG_VALUE_0=/user"}, nil)
	setenv(gitx.AddPushBlock(os.Environ(), []gitx.ConfigEntry{{Key: "url./blocked:.insteadOf", Value: origin}}))
	code.Ran(t)
	fetch := func() {
		t.Helper()
		if err := gitx.FetchCommit(ctx, clone, "origin", "refs/pull/1/head:refs/mh/fetched"); err != nil {
			t.Error(err)
		}
	}
	fetch()
	if ran := code.Ran(t); !slices.Contains(ran, "user reference-transaction") {
		t.Errorf("control: fetch ran %q", ran)
	}
	testutil.Git(t, clone, "-c", "core.hooksPath="+os.DevNull, "update-ref", "-d", "refs/mh/fetched")

	setenv(gitx.AddNoHooks(os.Environ()))
	code.Ran(t)
	fetch()
	if err := gitx.WorktreeAddDetached(ctx, clone, wt, head); err != nil {
		t.Fatal(err)
	}
	if _, err := gitx.StatusPorcelain(ctx, wt); err != nil {
		t.Error(err)
	}
	if err := gitx.PushCommit(ctx, clone, head, "pushed"); err == nil || !strings.Contains(err.Error(), "'/blocked:") {
		t.Errorf("push: %v", err)
	}
	if ran := code.Ran(t); ran != nil {
		t.Errorf("ran %q", ran)
	}
	if urls, _, err := gitx.RemoteURLs(ctx, clone); err != nil || !slices.Contains(urls, "/user") {
		t.Errorf("%q, %v", urls, err)
	}
}

// Without a usable count, git might run hooks after all.
func TestWithoutHooksBadCount(t *testing.T) {
	_, clone := setup(t)
	t.Setenv("GIT_CONFIG_COUNT", " 0")
	if _, err := gitx.Head(ctx, clone); err != nil {
		t.Error(err)
	}
	if _, err := gitx.Head(gitx.WithoutHooks(ctx), clone); err == nil || !strings.Contains(err.Error(), `GIT_CONFIG_COUNT is " 0", not a number`) {
		t.Error(err)
	}
}
