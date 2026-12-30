package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestPromptsFollowTheTracker has [tracker] on Linear and repo lib on GitHub issues.
func TestPromptsFollowTheTracker(t *testing.T) {
	e := testutil.Env(t)
	origin := testutil.Origin(t)
	app, lib := testutil.Clone(t, origin), testutil.Clone(t, origin)
	base := "[paths]\ntasks_dir = \"" + filepath.Join(e.Root, "tasks") + "\"\n" +
		"[tracker]\nkind = \"linear\"\ndefault_team = \"ABC\"\nid_pattern = \"ABC-[0-9]+\"\nurl_template = \"https://linear.app/acme/issue/{id}\"\n" +
		"[repos.app]\npath = \"" + app + "\"\n[repos.lib]\npath = \"" + lib + "\"\n"
	const github = "[trackers.github]\nkind = \"none\"\n"
	writeFile(t, e.ConfigFile, base)
	mustMH(t, e.Root, "task", "new", "in-app", "--repos", "app", "--no-run")
	mustMH(t, e.Root, "task", "new", "in-lib", "--repos", "lib", "--no-run")
	mustMH(t, e.Root, "task", "new", "in-both", "--repos", "app,lib", "--no-run")

	const (
		linear    = "Issues live in Linear, default team `ABC`."
		offer     = "### Offer to create an issue"
		gh        = "A GitHub issue, as a URL or `owner/repo#12`, is an issue"
		noTracker = "This task has no issue tracker of its own."
		others    = "- **Other trackers** in the config:\n"
		facts     = "- **Tracker:** `linear`, default team `ABC`; issue IDs match `ABC-[0-9]+`; issue URLs look like `https://linear.app/acme/issue/{id}`."
	)
	coordinator := func(name string) string {
		t.Helper()
		return mustMH(t, e.Root, "role", "coordinator", "--task", name).stdout
	}
	check := func(what, out string, has, hasNot []string) {
		t.Helper()
		for _, s := range has {
			if !strings.Contains(out, s) {
				t.Errorf("%s lacks %q", what, s)
			}
		}
		for _, s := range hasNot {
			if strings.Contains(out, s) {
				t.Errorf("%s has %q", what, s)
			}
		}
	}

	names := []string{"in-app", "in-lib", "in-both"}
	before := map[string]string{}
	for _, name := range names {
		before[name] = coordinator(name)
		check(name+" with only [tracker]", before[name],
			[]string{linear, offer, gh, facts + "\n", "gets no offer to create a tracker issue.\n\nIf any source can't be read"},
			[]string{others, noTracker, "other trackers"})
	}
	scoping := mustMH(t, e.Root, "role", "find-task-repos").stdout

	// A tracker of kind none that no repo names has nothing to say.
	writeFile(t, e.ConfigFile, base+github)
	for _, name := range names {
		if coordinator(name) != before[name] {
			t.Errorf("%s: an unused tracker changed the prompt", name)
		}
	}

	writeFile(t, e.ConfigFile, base+"tracker = \"github\"\n"+github)
	if coordinator("in-app") != before["in-app"] {
		t.Error("in-app: the tracker of another repo changed the prompt")
	}
	if mustMH(t, e.Root, "role", "find-task-repos").stdout != scoping {
		t.Error("find-task-repos doesn't have [tracker]")
	}
	check("in-lib", coordinator("in-lib"),
		[]string{gh, noTracker, "- **Tracker:** none. The task has the config's tracker `github`, which all of its repos name.\n" + others + "  - `default`: `linear`, "},
		[]string{"Linear", offer})
	check("in-both", coordinator("in-both"),
		[]string{linear, offer, gh, facts + " The task has the config's tracker `default`, since its repos' trackers differ (`default`, `github`)."},
		[]string{others, noTracker})

	mustMH(t, e.Root, "task", "tracker", "in-both", "--use", "github")
	check("in-both with a choice", coordinator("in-both"),
		[]string{gh, noTracker, "The task has the config's tracker `github`, chosen for it."}, []string{"Linear", offer})

	// Each task gets the offer of its own tracker.
	writeFile(t, e.ConfigFile, base+"tracker = \"github\"\n[trackers.github]\nkind = \"github\"\ndefault_repo = \"acme/app\"\n")
	const (
		linearOffer = "1. Ask which team, suggesting `ABC`."
		githubOffer = "1. Ask which repo, suggesting `acme/app`."
	)
	check("in-app next to a github tracker", coordinator("in-app"),
		[]string{linear, offer, linearOffer}, []string{githubOffer, "gh issue create"})
	check("in-lib with a github tracker", coordinator("in-lib"),
		[]string{offer, githubOffer, "gh issue create"}, []string{"Linear", linearOffer})
}
