package prompt

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
	"github.com/mrpdaemon/mh/prompts"
)

func TestManifest(t *testing.T) {
	_, files, err := templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if _, ok := sectionPhases[f]; !ok && (strings.HasPrefix(f, "roles/coordinator/") || strings.HasPrefix(f, "playbooks/")) {
			t.Errorf("%s isn't in sectionPhases", f)
		}
	}
	used := map[string]bool{}
	for f, phases := range sectionPhases {
		if !slices.Contains(files, f) {
			t.Errorf("sectionPhases names %s, which doesn't exist", f)
		}
		if phases != nil && len(phases) == 0 {
			t.Errorf("%s belongs to neither the core nor a phase", f)
		}
		for _, p := range phases {
			used[p] = true
			if !slices.Contains(Phases(), p) {
				t.Errorf("%s has unknown phase %q", f, p)
			}
		}
	}
	for _, p := range Phases() {
		if !used[p] {
			t.Errorf("phase %s has no section", p)
		}
	}
}

func TestSectionsByPhase(t *testing.T) {
	core := []string{"10-locate.md", "15-state.md", "20-resume.md", "25-gates.md", "27-agents.md"}
	notes := []string{"coordinator.md", "coordinator.md.tmpl"}
	deliver := []string{"10-coordinate.md", "25-reviews.md", "40-deliver.md", "45-pull-requests.md", "50-delivered.md"}
	for phase, want := range map[string][]string{
		"outline":           {"30-sources.md", "40-task-doc.md"},
		"design":            {"50-design.md", "60-approval.md"},
		"awaiting-approval": {"50-design.md", "60-approval.md"},
		"implementing":      {"10-coordinate.md", "20-steps.md", "25-reviews.md", "30-parallelism.md"},
		"delivering":        deliver,
		"rollout":           deliver,
		"done":              {"50-delivered.md"},
	} {
		for _, only := range []bool{false, true} {
			got := templatePaths(t, phaseData(phase, only))
			for i := range got {
				got[i] = filepath.Base(got[i])
			}
			w := want
			if !only {
				w = slices.Concat(core, want, notes)
			}
			if !slices.Equal(got, w) {
				t.Errorf("%s, only %v: %q, want %q", phase, only, got, w)
			}
		}
	}
	for _, phase := range []string{"", "nope"} {
		if _, err := Sections(phaseData(phase, false)); err == nil || !strings.Contains(err.Error(), "unknown phase") {
			t.Errorf("phase %q: %v", phase, err)
		}
	}
}

// Design M1 §12.1. A phase alone has to fit in the reason of a blocked turn end, except
// that a task with a GitHub issue or a pr repo gets the command instead when it's
// delivered (M3 §19).
func TestCoordinatorLength(t *testing.T) {
	longest, largest, largestPR := 0, map[string]int{}, map[string]int{}
	for _, phase := range append(Phases(), PhaseAll) {
		limit := 400
		if phase == PhaseAll {
			limit = 600
		}
		for _, processes := range [][]string{nil, {RoleBuilder}, {RoleExplorer}, {RoleBuilder, RoleExplorer}} {
			for _, reviewer := range []string{config.RunProcess, config.RunSubagent} {
				data := func() *Data {
					d := withProcesses(largeData(phase), processes...)
					if reviewer == config.RunSubagent {
						withSubagentReviewer(d, d.Harness)
					}
					return d
				}
				merge, pr := mergeOnly(data()), withBothStackings(data())
				for name, d := range map[string]*Data{
					"only merge repos":                    merge,
					"pr repos":                            pr,
					"only merge repos and a GitHub issue": withGitHubIssues(mergeOnly(data()), "acme/widgets#12"),
					"pr repos and a GitHub issue":         withGitHubIssues(withBothStackings(data()), "acme/widgets#12"),
				} {
					n := strings.Count(render(t, d), "\n")
					if n >= limit {
						t.Errorf("%s with %s, processes %q and the reviewer as a %s renders to %d lines, want under %d", phase, name, processes, reviewer, n, limit)
					}
					longest = max(longest, n)
				}
				if phase == PhaseAll {
					continue
				}
				merge.PhaseOnly, pr.PhaseOnly = true, true
				n := len(render(t, merge))
				if n >= 8500 {
					t.Errorf("%s alone with only merge repos, processes %q and the reviewer as a %s renders to %d bytes, want under 8500", phase, processes, reviewer, n)
				}
				largest[reviewer] = max(largest[reviewer], n)
				largestPR[reviewer] = max(largestPR[reviewer], len(render(t, pr)))
			}
		}
	}
	github := largeData(frontmatter.PhaseOutline)
	github.Tracker = sampleData(RoleCoordinator, true, config.TrackerGitHub).Tracker
	lines := strings.Count(render(t, github), "\n")
	github.PhaseOnly = true
	size := len(render(t, github))
	if lines >= 400 || size >= 8500 {
		t.Errorf("outline with a github tracker renders to %d lines, and alone to %d bytes, want under 400 and 8500", lines, size)
	}
	t.Logf("outline with a github tracker: %d lines, alone %d bytes", lines, size)
	t.Logf("the longest is %d lines; the largest phase alone, by how the reviewer runs: %v bytes, and with pr repos %v", longest, largest, largestPR)
}

var (
	numberedRef = regexp.MustCompile(`(?im)\b(steps?|sections?) \d|^#+ \d+\.`)
	quotedRef   = regexp.MustCompile(`\b(?:see|as in|in) "([^"]+)"`)
	fenced      = regexp.MustCompile("(?s)```.*?```")
)

// A phase shows only some sections, so they refer to each other by name, and
// only to the core, their own phases, or a phase they name.
func TestCrossReferences(t *testing.T) {
	for _, bad := range []string{"Go to step 3.", "as in step 8:", "## 7. Coordinate", "see section 2"} {
		if !numberedRef.MatchString(bad) {
			t.Fatalf("numberedRef misses %q", bad)
		}
	}
	_, files, err := templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		_, section := sectionPhases[f]
		if !section && !strings.HasPrefix(f, "shared/") && !strings.HasSuffix(f, "/coordinator.md") {
			continue
		}
		b, _ := fs.ReadFile(prompts.FS, f)
		if m := numberedRef.FindString(fenced.ReplaceAllString(string(b), "")); m != "" {
			t.Errorf("%s has a numbered reference %q", f, m)
		}
	}
	for _, phase := range Phases() {
		for _, d := range []*Data{
			phaseData(phase, false),
			withProcesses(phaseData(phase, false), RoleBuilder, RoleExplorer),
			withSubagentReviewer(phaseData(phase, false), "claude-code"),
			withGitHubIssues(phaseData(phase, false), "acme/widgets#12"),
			withGitHubIssues(deliveredBy(phaseData(phase, false), "pr", config.StackingManual, false), "acme/widgets#12"),
			withGitHubIssues(withBothStackings(phaseData(phase, false)), "acme/widgets#12"),
			mergeOnly(phaseData(phase, false)),
			deliveredBy(phaseData(phase, false), "pr", config.StackingManual, false),
			withBothStackings(phaseData(phase, false)),
			withSubagentReviewer(withProcesses(phaseData(phase, false), RoleBuilder, RoleExplorer), "claude-code"),
		} {
			out := render(t, d)
			for _, line := range strings.Split(out, "\n") {
				for _, m := range quotedRef.FindAllStringSubmatch(line, -1) {
					heading := regexp.MustCompile(`(?m)^#+ ` + regexp.QuoteMeta(m[1]) + `$`)
					if !heading.MatchString(out) && !strings.Contains(line, "`implementing` and `delivering` phases") &&
						!strings.Contains(line, "`delivering` and `rollout` phases") {
						t.Errorf("%s refers to %q, which it doesn't contain", phase, m[1])
					}
				}
			}
		}
	}
}

func TestCovers(t *testing.T) {
	for _, tc := range []struct {
		loaded, phase string
		want          bool
	}{
		{"design", "design", true},
		{"design", "awaiting-approval", true},
		{"awaiting-approval", "design", true},
		{"delivering", "rollout", true},
		{"rollout", "delivering", true},
		{"delivering", "done", true},
		{"done", "delivering", false},
		{"outline", "design", false},
		{"implementing", "delivering", false},
		{"delivering", "implementing", false},
		{"all", "implementing", true},
		{"all", "all", true},
		{"implementing", "all", false},
		{"", "design", false},
		{"nope", "design", false},
		{"all", "nope", false},
	} {
		if got := Covers(tc.loaded, tc.phase); got != tc.want {
			t.Errorf("Covers(%q, %q) = %v", tc.loaded, tc.phase, got)
		}
	}
}

func TestBuildPhase(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "one")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeFile(t, task.FilePath(dir), "schema = 1\nname = \"one\"\n")
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	progress := filepath.Join(dir, frontmatter.FileName)
	check := func(name string, r Request, phase string, only bool, warning string) {
		t.Helper()
		if r.Role == "" {
			r.Role = RoleCoordinator
		}
		d, _, err := Build(context.Background(), l, r)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if d.Phase != phase || d.PhaseOnly != only || !strings.Contains(d.PhaseWarning, warning) || (warning == "") != (d.PhaseWarning == "") {
			t.Errorf("%s: phase %q, only %v, warning %q", name, d.Phase, d.PhaseOnly, d.PhaseWarning)
		}
		if warning != "" && !strings.Contains(render(t, d), "\n\n**Warning:** mh can't tell the task's phase: "+d.PhaseWarning) {
			t.Errorf("%s: the header lacks the warning", name)
		}
	}
	one := Request{Task: "one"}

	check("no task", Request{Cwd: e.Root}, "outline", false, "")
	check("no progress.md", one, "outline", false, "")
	writeFile(t, progress, "# Progress\n")
	check("missing", one, "all", false, "`progress.md` has no front matter")
	writeFile(t, progress, "---\nphase: nope\n---\n")
	check("invalid", one, "all", false, "the front matter is invalid (progress.md front matter, line 2: ")
	writeFile(t, progress, "---\nphase: nope\nother: 1\n---\n")
	check("two errors", one, "all", false, "; 1 more)")
	check("a phase despite invalid front matter", Request{Task: "one", Phase: "design"}, "design", true, "")
	writeFile(t, progress, "---\nphase: delivering\napproved: 2026-01-15\n---\n")
	check("ok", one, "delivering", false, "")
	check("--phase", Request{Task: "one", Phase: "outline"}, "outline", true, "")
	check("--phase all", Request{Task: "one", Phase: "all"}, "all", false, "")
	check("another role", Request{Role: RoleBuilder, Task: "one"}, "", false, "")

	if err := os.Remove(progress); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(progress, 0o755); err != nil {
		t.Fatal(err)
	}
	check("unreadable", one, "all", false, "`progress.md` can't be read (")
}
