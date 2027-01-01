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
		vars, err := gitx.AddConfig(env, own)
		if err != nil {
			t.Fatal(err)
		}
		return append(env, vars...)
	}
	user := []string{"HOME=/h", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=u.v", "GIT_CONFIG_VALUE_0=w"}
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

// mh's git has the user's own entries of the environment, and not those of AddConfig.
func TestOwnConfigIsLeftOut(t *testing.T) {
	_, clone := setup(t)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "remote.user.url")
	t.Setenv("GIT_CONFIG_VALUE_0", "/user")
	vars, err := gitx.AddConfig(os.Environ(), []gitx.ConfigEntry{{Key: "remote.own.url", Value: "/own"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range vars {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	if got := testutil.Git(t, clone, "config", "remote.own.url"); got != "/own" {
		t.Errorf("git itself: %q", got)
	}
	urls, _, err := gitx.RemoteURLs(ctx, clone)
	if err != nil || !slices.Contains(urls, "/user") || slices.Contains(urls, "/own") {
		t.Errorf("%q, %v", urls, err)
	}
}
