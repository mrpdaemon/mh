package gates

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestTreeEnv(t *testing.T) {
	ctx := context.Background()
	f := newBlockFixture(t)
	code := testutil.NewTreeCode(t, f.mainApp)
	code.Commit(t, f.app, "author")
	runs := func(env []string) []string {
		t.Helper()
		f.works(f.app, env, "status")
		f.works(f.app, env, "commit", "--quiet", "--allow-empty", "-m", "Empty")
		return code.Ran(t)
	}
	if ran := runs(os.Environ()); !slices.Contains(ran, "author pre-commit") || !slices.Contains(ran, "author fsmonitor") {
		t.Fatalf("control: ran %q", ran)
	}

	// A git alias that starts mh passes on the settings of its git -c like this.
	inherited := append(os.Environ(), "GIT_CONFIG_PARAMETERS='core.hooksPath'='.hooks' 'core.fsmonitor'='.hooks/fsmonitor'",
		"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=user.nickname", "GIT_CONFIG_VALUE_0=n", "GIT_CONFIG_KEY_1=core.hooksPath", "GIT_CONFIG_VALUE_1=.hooks")
	tree := func(env []string) []string {
		t.Helper()
		got, err := TreeEnv(ctx, f.c, f.dir, env)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, kv := range got {
			name, _, _ := strings.Cut(kv, "=")
			names = append(names, name)
		}
		slices.Sort(names)
		if unique := slices.Compact(slices.Clone(names)); len(unique) != len(names) {
			t.Errorf("names more than once: %q", names)
		}
		return got
	}
	env := tree(inherited)
	if ran := runs(env); ran != nil {
		t.Errorf("ran %q", ran)
	}
	f.blocked(f.app, env, "origin")
	f.blocked(f.lib, env, "origin")
	f.works(f.app, env, "fetch", "origin")
	if out, err := git(f.app, env, "config", "user.nickname"); err != nil || out != "n" {
		t.Errorf("the user's own entry: %v, %q", err, out)
	}
	if ran := code.Ran(t); ran != nil {
		t.Errorf("push and fetch ran %q", ran)
	}

	// A process of the session starts from that environment.
	if again := tree(env); !slices.Equal(again, env) {
		t.Errorf("on top of itself:\n%q\nwant\n%q", again, env)
	}

	// Hooks are off without anything to block, too.
	testutil.Git(t, f.app, "remote", "remove", "origin")
	testutil.Git(t, f.lib, "remote", "remove", "origin")
	code.Ran(t)
	if ran := runs(tree(os.Environ())); ran != nil {
		t.Errorf("without remotes: ran %q", ran)
	}
	if env, err := TreeEnv(ctx, f.c, f.dir, []string{"GIT_CONFIG_COUNT=x"}); err == nil || env != nil {
		t.Errorf("a bad count: %q, %v", env, err)
	}
}
