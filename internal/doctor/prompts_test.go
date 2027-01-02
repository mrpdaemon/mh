package doctor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
)

func TestPrompts(t *testing.T) {
	const builtIn = "built in"
	e, _ := setup(t, "")
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	put := func(name, text string) { t.Helper(); write(t, filepath.Join(roles, name), text) }
	wantIn(t, run(), "prompts", "ok development coordinator: "+builtIn, "ok development reviewer: "+builtIn, "ok development builder: "+builtIn,
		"ok development explorer: "+builtIn, "ok review coordinator: "+builtIn, "ok review reviewer: "+builtIn, "ok review explorer: "+builtIn, "ok task-summary: "+builtIn, "ok find-task-repos: "+builtIn, "ok cleanup-branches: "+builtIn)

	put("_all.d/house.md", "House rules.")
	put("_all/sections/principles.md", "Mine.")
	put("_all/sections/nope.md", "x")
	put("development/coordinator/sections/design.md", "Mine.")
	put("development/coordinator/sections/gates.md", "x")
	put("development/coordinator/sections/pull-requests.md", "Mine.")
	put("development/reviewer.md", "Mine.")
	put("explorer.d/a.md", "x")
	put("tester.md", "x")
	wantIn(t, run(), "prompts",
		"ok development coordinator: replaces principles, design, pull-requests; 1 addition",
		"warn development reviewer: roles/development/reviewer.md replaces the whole prompt (and has 1 addition), so improvements in new versions of mh don't reach it [use additions in roles/development/reviewer.d/ or replace single sections, unless you want this]",
		"ok development builder: replaces principles; 1 addition",
		"ok development explorer: 2 additions",
		"ok review coordinator: replaces principles; 1 addition",
		"ok review reviewer: 1 addition",
		"ok review explorer: 2 additions",
		"ok task-summary: 1 addition",
		"ok find-task-repos: 1 addition",
		"ok cleanup-branches: 1 addition",
		`warn roles/tester.md: ignored: there's no role "tester"; use one of coordinator, reviewer, builder, explorer, task-summary, find-task-repos, cleanup-branches, or _all [rename, move or remove ~/.config/mh/roles/tester.md]`,
		`warn roles/development/coordinator/sections/gates.md: ignored: the coordinator's section "gates" is protected and can't be replaced; roles/development/coordinator.d can add to it [rename, move or remove ~/.config/mh/roles/development/coordinator/sections/gates.md]`,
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
	if len(got) != 9 || got[8] != "fail development reviewer, review reviewer: "+reviewer {
		t.Errorf("prompts: %q", got)
	}
	remove(t, filepath.Join(roles, "reviewer.d"))
	every := broken("_all.d/a.md")
	wantIn(t, run(), "prompts", "fail every role: "+every)
}

// A section file outside a type's folder that has no effect in any type has one warning,
// which doesn't lead to a name that would stop the role there.
func TestUselessSections(t *testing.T) {
	e, _ := setup(t, "")
	tasktypetest.Register(t)
	sections := filepath.Join(filepath.Dir(e.ConfigFile), "roles", "coordinator", "sections")
	for name, want := range map[string]string{
		"nope":  `no type of task has a section "nope" of the coordinator; replacements belong in roles/<type>/coordinator/sections/`,
		"gates": `the coordinator's section "gates" is protected and can't be replaced; roles/coordinator.d can add to it`, // unknown in a survey
	} {
		write(t, filepath.Join(sections, name+".md"), "x")
		findings := run()
		got := slices.DeleteFunc(in(findings, "prompts"), func(l string) bool { return strings.HasPrefix(l, "ok ") })
		want = "warn roles/coordinator/sections/" + name + ".md: ignored: " + want + " [rename, move or remove ~/.config/mh/roles/coordinator/sections/" + name + ".md]"
		if !slices.Equal(got, []string{want}) || Failed(findings) {
			t.Errorf("%s:\n%s\nwant only\n%s", name, strings.Join(got, "\n"), want)
		}
		remove(t, sections)
	}
}

// Each type has a finding for each of its roles, and the roles that are in no type have one.
func TestPromptsByType(t *testing.T) {
	e, _ := setup(t, "")
	tasktypetest.Register(t)
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	put := func(name string) { t.Helper(); write(t, filepath.Join(roles, name), "x") }
	put("coordinator.d/a.md")
	put("survey/coordinator.d/b.md")
	put("survey/coordinator/sections/design.md")
	put("survey/builder.md")
	put("explorer/sections/nope.md")
	put("explorer/sections/untrusted.md") // only a review has it
	put("development/explorer.md")
	put("task-summary/sections/role.md")
	put("review/explorer/sections/untrusted.md")
	put("audit/coordinator.d/c.md")
	const known = "coordinator, reviewer, builder, explorer, task-summary, find-task-repos, cleanup-branches"
	wantIn(t, run(), "prompts",
		"ok development coordinator: 1 addition",
		"ok development reviewer: built in",
		"ok development builder: built in",
		"warn development explorer: roles/development/explorer.md replaces the whole prompt, so improvements in new versions of mh don't reach it [use additions in roles/development/explorer.d/ or replace single sections, unless you want this]",
		"ok review coordinator: 1 addition",
		"ok review reviewer: built in",
		"ok review explorer: built in",
		"ok survey coordinator: replaces design; 2 additions",
		"ok survey explorer: built in",
		"ok task-summary: replaces role",
		"ok find-task-repos: built in",
		"ok cleanup-branches: built in",
		`warn roles/audit: ignored: there's no role or type of task "audit"; use one of the roles `+known+`, one of the types development, review, survey, or _all [rename, move or remove ~/.config/mh/roles/audit]`,
		`warn roles/explorer/sections/nope.md: ignored: the explorer has no section "nope"; it can replace role, report [rename, move or remove ~/.config/mh/roles/explorer/sections/nope.md]`,
		`warn roles/explorer/sections/untrusted.md: ignored: the explorer's section "untrusted" is protected and can't be replaced; roles/explorer.d can add to it [rename, move or remove ~/.config/mh/roles/explorer/sections/untrusted.md]`,
		`warn roles/review/explorer/sections/untrusted.md: ignored: the explorer's section "untrusted" is protected and can't be replaced; roles/review/explorer.d can add to it [rename, move or remove ~/.config/mh/roles/review/explorer/sections/untrusted.md]`,
		`warn roles/survey/builder.md: ignored: the type survey has no role "builder"; use one of coordinator, explorer [rename, move or remove ~/.config/mh/roles/survey/builder.md]`)
}

func TestMisplacedPrompts(t *testing.T) {
	e, _ := setup(t, "")
	tasktypetest.Register(t)
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	for _, name := range []string{"coordinator/sections/design.md", "coordinator/sections/steps.md", "coordinator/sections/nope.md", "reviewer.md", "explorer.md"} {
		write(t, filepath.Join(roles, name), "x")
	}
	const problem = ": it isn't in the folder of a type of task, so mh prints no prompt for the "
	findings := run()
	got := in(findings, "prompts")
	if want := []string{
		"fail roles/coordinator/sections/design.md" + problem + "coordinator [move it to ~/.config/mh/roles/development/coordinator/sections/design.md" +
			" or ~/.config/mh/roles/survey/coordinator/sections/design.md, or copy it to each one that should have it]",
		"fail roles/coordinator/sections/steps.md" + problem + "coordinator [move it to ~/.config/mh/roles/development/coordinator/sections/steps.md]",
		"fail roles/reviewer.md" + problem + "reviewer [move it to ~/.config/mh/roles/development/reviewer.md or ~/.config/mh/roles/review/reviewer.md, or copy it to each one that should have it]",
		"ok development builder: built in",
	}; len(got) != 10 || !slices.Equal(got[:4], want) {
		t.Errorf("prompts:\n%s\nwant, among others:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !Failed(findings) {
		t.Error("it's no failure")
	}

	remove(t, filepath.Join(roles, "coordinator"))
	remove(t, filepath.Join(roles, "reviewer.md"))
	write(t, filepath.Join(roles, "reviewer", "sections", "format.md"), "x")
	findings = run()
	want := "warn roles/reviewer/sections/format.md: ignored: the reviewer's section \"format\" is protected and can't be replaced; roles/reviewer.d can add to it" +
		" [rename, move or remove ~/.config/mh/roles/reviewer/sections/format.md]"
	if got := in(findings, "prompts"); got[len(got)-1] != want || Failed(findings) {
		t.Errorf("a section that no type lets the user replace:\n%s\nwant, last:\n%s", strings.Join(got, "\n"), want)
	}
}
