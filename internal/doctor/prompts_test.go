package doctor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrompts(t *testing.T) {
	const builtIn = "built in"
	e, _ := setup(t, "")
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	put := func(name, text string) { t.Helper(); write(t, filepath.Join(roles, name), text) }
	wantIn(t, run(), "prompts", "ok coordinator: "+builtIn, "ok reviewer: "+builtIn, "ok builder: "+builtIn,
		"ok explorer: "+builtIn, "ok task-summary: "+builtIn, "ok find-task-repos: "+builtIn)

	put("_all.d/house.md", "House rules.")
	put("_all/sections/principles.md", "Mine.")
	put("_all/sections/nope.md", "x")
	put("coordinator/sections/design.md", "Mine.")
	put("coordinator/sections/gates.md", "x")
	put("coordinator/sections/pull-requests.md", "Mine.")
	put("reviewer.md", "Mine.")
	put("explorer.d/a.md", "x")
	put("tester.md", "x")
	wantIn(t, run(), "prompts",
		"ok coordinator: replaces principles, design, pull-requests; 1 addition",
		"warn reviewer: roles/reviewer.md replaces the whole prompt (and has 1 addition), so improvements in new versions of mh don't reach it [use additions in roles/reviewer.d/ or replace single sections, unless you want this]",
		"ok builder: replaces principles; 1 addition",
		"ok explorer: 2 additions",
		"ok task-summary: 1 addition",
		"ok find-task-repos: 1 addition",
		`warn roles/tester.md: ignored: there's no role "tester"; use one of coordinator, reviewer, builder, explorer, task-summary, find-task-repos, or _all [rename, move or remove ~/.config/mh/roles/tester.md]`,
		`warn roles/coordinator/sections/gates.md: ignored: the coordinator's section "gates" is protected and can't be replaced; roles/coordinator.d can add to it [rename, move or remove ~/.config/mh/roles/coordinator/sections/gates.md]`,
		`warn roles/_all/sections/nope.md: ignored: there's no shared text "nope"; it can replace principles, commit-message [rename, move or remove ~/.config/mh/roles/_all/sections/nope.md]`)
}

func TestUnreadablePrompts(t *testing.T) {
	e, _ := setup(t, "")
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	broken := func(name string) string {
		t.Helper()
		p := filepath.Join(roles, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("missing", p); err != nil {
			t.Fatal(err)
		}
		return "prompt customizations: stat " + p + ": no such file or directory; mh prints no prompt without it [make it readable, or remove it]"
	}
	reviewer := broken("reviewer.d/a.md")
	got := in(run(), "prompts")
	if len(got) != 6 || got[5] != "fail reviewer: "+reviewer {
		t.Errorf("prompts: %q", got)
	}
	remove(t, filepath.Join(roles, "reviewer.d"))
	every := broken("_all.d/a.md")
	wantIn(t, run(), "prompts", "fail every role: "+every)
}
