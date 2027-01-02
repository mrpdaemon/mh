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
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
	"github.com/mrpdaemon/mh/prompts"
)

// ownFiles are the files of the type's folder whose path below it begins with one of the prefixes.
func ownFiles(t *testing.T, typ *tasktype.Type, prefixes ...string) []string {
	t.Helper()
	_, files, err := templates(typ)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		own, ok := strings.CutPrefix(f, typeDir(typ))
		if ok && slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(own, p) }) {
			out = append(out, f)
		}
	}
	return out
}

func TestManifest(t *testing.T) {
	types := append(tasktype.All(), tasktypetest.New())
	for _, typ := range types {
		var names []string
		for _, f := range ownFiles(t, typ, "roles/"+RoleCoordinator+"/", "playbooks/") {
			names = append(names, sectionName(f))
		}
		if len(names) == 0 {
			t.Errorf("%s has no sections of its own", typ.Name)
		}
		if got := sectionNames(typ, RoleCoordinator); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(names))) {
			t.Errorf("%s's playbooks and roles have the sections %q, but its folder has %q", typ.Name, got, names)
		}

		// Sections with the same name would share their phases and their replacement.
		for _, role := range typ.Roles {
			seen := map[string]bool{}
			for _, name := range sectionNames(typ, role) {
				if name == "" || seen[name] {
					t.Errorf("%s's %s: the section name %q is empty or not unique", typ.Name, role, name)
				}
				seen[name] = true
			}
		}

		sections := typ.Prompts.Phases[RoleCoordinator]
		if len(typ.Prompts.Phases) != 1 {
			t.Errorf("%s has phases for other roles than the coordinator", typ.Name)
		}
		for _, name := range names {
			if _, ok := sections[name]; !ok {
				t.Errorf("%s's section %s isn't in Prompts.Phases", typ.Name, name)
			}
		}
		used := map[string]bool{}
		for name, phases := range sections {
			if !slices.Contains(names, name) {
				t.Errorf("%s's Prompts.Phases names %s, which doesn't exist", typ.Name, name)
			}
			if phases != nil && len(phases) == 0 {
				t.Errorf("%s's section %s belongs to neither the core nor a phase", typ.Name, name)
			}
			for _, p := range phases {
				used[p] = true
			}
		}
		for _, p := range typ.Phases {
			if !used[p] {
				t.Errorf("%s's phase %s has no section", typ.Name, p)
			}
		}
		for role, protected := range typ.Prompts.Protected {
			for _, name := range protected {
				if !slices.Contains(sectionNames(typ, role), name) {
					t.Errorf("%s protects the %s's section %s, which doesn't exist", typ.Name, role, name)
				}
			}
		}
	}

	_, files, err := templates(tasktype.Development)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasPrefix(f, "types/") && !slices.ContainsFunc(types, func(typ *tasktype.Type) bool { return strings.HasPrefix(f, typeDir(typ)) }) {
			t.Errorf("%s is for no type", f)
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
	for _, phase := range slices.Concat(tasktype.Development.Phases, []string{PhaseAll}) {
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
	for _, phase := range tasktype.Review.Phases {
		for _, reviewer := range []string{config.RunProcess, config.RunSubagent} {
			d := reviewPhase(phase, false)
			if reviewer == config.RunSubagent {
				withSubagentReviewer(d, d.Harness)
			}
			lines := strings.Count(render(t, d), "\n")
			d.PhaseOnly = true
			if size := len(render(t, d)); lines >= 400 || size >= 8500 {
				t.Errorf("a review in %s with the reviewer as a %s renders to %d lines, and alone to %d bytes, want under 400 and 8500", phase, reviewer, lines, size)
			}
		}
	}
	github := largeData("outline")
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
	_, files, err := templates(tasktype.Development)
	if err != nil {
		t.Fatal(err)
	}
	var sections []string
	for _, typ := range tasktype.All() {
		own := ownFiles(t, typ, "roles/"+RoleCoordinator+"/", "playbooks/")
		if len(own) != len(typ.Prompts.Phases[RoleCoordinator]) {
			t.Errorf("checking %s's sections %q", typ.Name, own)
		}
		sections = append(sections, own...)
	}
	for _, f := range files {
		if !slices.Contains(sections, f) && !strings.HasPrefix(f, "shared/") && !strings.HasSuffix(f, "/coordinator.md") {
			continue
		}
		b, _ := fs.ReadFile(prompts.FS, f)
		if m := numberedRef.FindString(fenced.ReplaceAllString(string(b), "")); m != "" {
			t.Errorf("%s has a numbered reference %q", f, m)
		}
	}
	for _, phase := range tasktype.Development.Phases {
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

func TestReviewCrossReferences(t *testing.T) {
	for _, phase := range tasktype.Review.Phases {
		for _, d := range []*Data{
			reviewPhase(phase, false),
			withProcesses(reviewPhase(phase, false), RoleExplorer),
			withSubagentReviewer(reviewPhase(phase, false), "claude-code"),
		} {
			out := render(t, d)
			for _, m := range quotedRef.FindAllStringSubmatch(out, -1) {
				if !strings.Contains(out, "\n## "+m[1]+"\n") {
					t.Errorf("%s refers to %q, which it doesn't contain", phase, m[1])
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
		if got := Covers(tasktype.Development, tc.loaded, tc.phase); got != tc.want {
			t.Errorf("Covers(%q, %q) = %v", tc.loaded, tc.phase, got)
		}
	}
}

func TestCoversByType(t *testing.T) {
	survey := tasktypetest.New()
	for _, tc := range []struct {
		loaded, phase string
		want          bool
	}{
		{"collect", "collect", true},
		{"collect", "sort", false},
		{"sort", "shelved", true},
		{"shelved", "sort", false},
		{"all", "sort", true},
		{"sort", "all", false},
		{"design", "design", false}, // development's
		{"all", "design", false},
	} {
		if got := Covers(survey, tc.loaded, tc.phase); got != tc.want {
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
	tasktypetest.Register(t)
	writeFile(t, task.FilePath(filepath.Join(tasks, "sur")), "schema = 5\ntype = \"survey\"\nname = \"sur\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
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
	check("a survey without progress.md", Request{Task: "sur"}, "collect", false, "")
	check("--phase in a survey", Request{Task: "sur", Phase: "sort"}, "sort", true, "")
	inSurvey := filepath.Join(tasks, "sur", frontmatter.FileName)
	writeFile(t, inSurvey, "---\nphase: sort\napproved: 2026-01-15\n---\n")
	check("a survey's phase", Request{Task: "sur"}, "sort", false, "")
	writeFile(t, inSurvey, "---\nphase: design\n---\n")
	check("development's phase in a survey", Request{Task: "sur"}, "all", false, `unknown phase "design"; use one of collect, sort, shelved`)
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
