package prompt

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/prompts"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/")

// agySampleData is a task whose coordinator runs in agy, reviewed by Claude Code.
func agySampleData(role string) *Data {
	d := sampleData(role, true, "none")
	d.Harness = "agy"
	d.Models = Models{}
	d.Reviewer.Harness, d.Reviewer.Model = "claude-code", "opus"
	return d
}

func sampleData(role string, withTask bool, trackerKind string) *Data {
	d := &Data{
		Role:     role,
		Version:  "test",
		Identity: Identity{"Pat", "pat", "[agent driven review on behalf of Pat - human review to follow]"},
		Paths:    Paths{"/code", "/code/tasks"},
		Models:   Models{"opus", "opus"},
		Reviewer: Reviewer{"agy", "gemini-x", ReviewerCommand, "30m"},
		Tracker:  Tracker{Kind: trackerKind, IDPattern: "[A-Z][A-Z0-9]+-[0-9]+"},
		Repos: []Repo{
			{Name: "api", Label: "API", Path: "/code/api", Kind: "github", DefaultBranch: "main", Delivery: "pr", MergeStyle: "squash", Scoping: true},
			{Name: "lib", Label: "lib", Path: "/code/lib", Kind: "git", DefaultBranch: "main", Delivery: "merge",
				MergeStyle: "squash", FinalReview: true, SlowInit: true, Scoping: true},
		},
		Resolution: Resolution{Status: "none", Cwd: "/home/pat"},
		Harness:    "claude-code",
	}
	if role == RoleReviewer {
		d.Harness = "agy"
	}
	if role == RoleCoordinator {
		d.Phase = PhaseAll
	}
	if role == RoleFindTaskRepos {
		d.Repos = append(d.Repos, Repo{Name: "infra", Label: "Infra", Path: "/code/infra", Kind: "github", DefaultBranch: "main", Delivery: "pr", Scoping: false})
	}
	if trackerKind == "linear" {
		d.Tracker.DefaultTeam = "ABC"
		d.Tracker.URLTemplate = "https://linear.app/ws/issue/{id}"
	}
	if withTask {
		d.Resolution = Resolution{Status: "found", Cwd: "/code/tasks/fix-foo", Matches: []string{"fix-foo"}}
		d.Task = &Task{
			Name: "fix-foo", FullName: "fix-foo", Dir: "/code/tasks/fix-foo",
			Issues: []string{"ABC-12"}, Source: "ABC-12", Playbook: "coordinated",
			Worktrees: []Worktree{
				{Dir: "api", Path: "/code/tasks/fix-foo/api", Repo: "api", Branch: "fix-foo",
					Base: "origin/main", Delivery: "pr", DefaultBranch: "main"},
				{Dir: "lib", Path: "/code/tasks/fix-foo/lib", Repo: "lib", Branch: "fix-foo",
					Base: "origin/main", Delivery: "merge", DefaultBranch: "main", SlowInit: true},
			},
		}
		if role == RoleBuilder {
			d.Step = 2
		}
	}
	return d
}

// definitionData turns d into the data for a generated subagent definition.
func definitionData(d *Data) *Data {
	d.Definition, d.Step = true, 0
	return d
}

func phaseData(phase string, only bool) *Data {
	d := sampleData(RoleCoordinator, true, "none")
	d.Phase, d.PhaseOnly = phase, only
	return d
}

// largeData is a coordinator's task with many repos and worktrees.
func largeData(phase string) *Data {
	d := sampleData(RoleCoordinator, true, "linear")
	d.Phase = phase
	for i := range 6 {
		name := fmt.Sprintf("repo%d", i)
		d.Repos = append(d.Repos, Repo{Name: name, Label: name, Path: "/code/" + name, Kind: "git", DefaultBranch: "main", Delivery: "merge",
			MergeStyle: "squash", FinalReview: true})
		d.Task.Worktrees = append(d.Task.Worktrees, Worktree{Dir: name, Repo: name, Branch: "fix-foo", Base: "origin/main", Delivery: "merge", DefaultBranch: "main"})
	}
	return d
}

func render(t *testing.T, d *Data) string {
	t.Helper()
	var b bytes.Buffer
	if err := Render(&b, d); err != nil {
		t.Fatalf("render %s: %v", d.Role, err)
	}
	return b.String()
}

type variant struct {
	role     string
	withTask bool
	tracker  string
}

func (v variant) name() string {
	task := "notask"
	if v.withTask {
		task = "task"
	}
	return fmt.Sprintf("%s-%s-%s", v.role, task, v.tracker)
}

// The other roles' sections don't mention the tracker.
func variants() []variant {
	var out []variant
	for _, role := range Roles {
		trackers := []string{"none"}
		if role == RoleCoordinator || role == RoleTaskSummary || role == RoleFindTaskRepos {
			trackers = []string{"none", "linear"}
		}
		tasks := []bool{false, true}
		if role == RoleFindTaskRepos {
			tasks = []bool{false}
		}
		for _, withTask := range tasks {
			for _, tk := range trackers {
				out = append(out, variant{role, withTask, tk})
			}
		}
	}
	return out
}

func TestGolden(t *testing.T) {
	golden := map[string]*Data{}
	for _, v := range variants() {
		golden[v.name()] = sampleData(v.role, v.withTask, v.tracker)
	}
	for _, role := range []string{RoleCoordinator, RoleBuilder, RoleExplorer} {
		golden[role+"-task-none-agy"] = agySampleData(role)
	}
	for _, role := range []string{RoleBuilder, RoleExplorer} {
		golden[role+"-definition"] = definitionData(sampleData(role, true, "none"))
		golden[role+"-definition-agy"] = definitionData(agySampleData(role))
	}
	for _, phase := range Phases() {
		golden["coordinator-phase-"+phase] = phaseData(phase, false)
		golden["coordinator-only-"+phase] = phaseData(phase, true)
	}
	warned := phaseData(PhaseAll, false)
	warned.PhaseWarning = "`progress.md` has no front matter"
	golden["coordinator-phase-unknown"] = warned
	for name, d := range golden {
		t.Run(name, func(t *testing.T) {
			out := render(t, d)
			if strings.Contains(out, "<no value>") {
				t.Error("rendered <no value>")
			}
			if strings.Contains(out, "\n\n\n") {
				t.Error("rendered blank-line runs")
			}
			path := filepath.Join("testdata", name+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run make golden)", err)
			}
			if out != string(want) {
				t.Errorf("output differs from %s; run make golden and review the diff", path)
			}
		})
	}
}

// templatePaths returns the built-in templates of d's sections, without shared texts.
func templatePaths(t *testing.T, d *Data) []string {
	t.Helper()
	sections, err := Sections(d)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range sections {
		if s.Kind != KindShared {
			out = append(out, s.template)
		}
	}
	return out
}

func TestSectionOrder(t *testing.T) {
	d := sampleData(RoleCoordinator, true, "none")
	got := templatePaths(t, d)
	want := []string{
		"roles/coordinator/10-locate.md", "roles/coordinator/15-state.md", "roles/coordinator/20-resume.md",
		"roles/coordinator/25-gates.md", "roles/coordinator/30-sources.md", "roles/coordinator/40-task-doc.md",
		"roles/coordinator/50-design.md", "roles/coordinator/60-approval.md",
		"playbooks/coordinated/10-coordinate.md", "playbooks/coordinated/20-steps.md",
		"playbooks/coordinated/25-reviews.md", "playbooks/coordinated/30-parallelism.md",
		"playbooks/coordinated/40-deliver.md", "playbooks/coordinated/50-delivered.md",
		"harness/claude-code/coordinator.md", "facts/coordinator.md.tmpl",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sections:\n%s", strings.Join(got, "\n"))
	}

	d = sampleData(RoleReviewer, true, "none")
	if got := templatePaths(t, d); got[len(got)-2] != "roles/reviewer/40-format.md" {
		t.Errorf("reviewer (agy) got a harness add-on: %v", got)
	}

	d = sampleData(RoleCoordinator, true, "none")
	d.Task.Playbook = "nope"
	if _, err := Sections(d); err == nil || !strings.Contains(err.Error(), `unknown playbook "nope"`) {
		t.Errorf("unknown playbook: %v", err)
	}
	d.Role = "nope"
	if _, err := Sections(d); err == nil {
		t.Error("unknown role rendered")
	}
}

func TestVariants(t *testing.T) {
	d := sampleData(RoleCoordinator, false, "none")
	d.Resolution = Resolution{Status: "ambiguous", Cwd: "/code/tasks", Matches: []string{"a", "b"}}
	if out := render(t, d); !strings.Contains(out, "Candidates: `a`, `b`.") {
		t.Error("ambiguous resolution doesn't list candidates")
	}
	d.Role = RoleTaskSummary
	if out := render(t, d); !strings.Contains(out, "it's one of the tasks that match this session: `a`, `b`. Ask") ||
		!strings.Contains(out, "**Task:** several match this session.") ||
		strings.Contains(out, "nothing to go by") || strings.Contains(out, "none found") {
		t.Errorf("task-summary with an ambiguous resolution:\n%s", out)
	}

	d = sampleData(RoleBuilder, true, "none")
	d.Step = 0
	out := render(t, d)
	if strings.Contains(out, "step-N") || strings.Contains(out, "step-0") {
		t.Error("builder without a step renders a step notes path")
	}
	if !strings.Contains(out, "the notes file your brief names") {
		t.Error("builder without a step lacks the brief-named notes file")
	}
	d.Step = 3
	if out := render(t, d); !strings.Contains(out, "`/code/tasks/fix-foo/notes/step-3-impl.md`") {
		t.Error("builder notes path isn't absolute under the task folder")
	}

	d = sampleData(RoleCoordinator, true, "none")
	d.Identity = Identity{}
	d.Reviewer.Model = ""
	d.Repos = nil
	out = render(t, d)
	if strings.Contains(out, "**User:**") || strings.Contains(out, "with model") || !strings.Contains(out, "none registered") {
		t.Errorf("empty identity, reviewer model or repos rendered oddly:\n%s", out[strings.Index(out, "## Facts"):])
	}

	// find-task-repos: all repos scoping=true omits Skipped repos.
	d = sampleData(RoleFindTaskRepos, false, "none")
	d.Repos = d.Repos[:2]
	out = render(t, d)
	facts := out[strings.Index(out, "## Facts"):]
	if !strings.Contains(facts, "`api` (API):") || !strings.Contains(facts, "`lib`:") ||
		strings.Contains(facts, "Skipped repos") || strings.Contains(facts, "none configured for scoping.") {
		t.Errorf("find-task-repos all scoping:\n%s", facts)
	}
	if strings.Contains(out, "Linear") || !strings.Contains(out, "No issue tracker is configured.") {
		t.Errorf("find-task-repos tracker none:\n%s", out)
	}

	// find-task-repos: all repos scoping=false shows none configured and lists Skipped repos.
	d = sampleData(RoleFindTaskRepos, false, "linear")
	d.Repos = []Repo{
		{Name: "infra", Label: "Infra", Path: "/code/infra", Kind: "github", DefaultBranch: "main", Delivery: "pr", Scoping: false},
		{Name: "ops", Label: "ops", Path: "/code/ops", Kind: "git", DefaultBranch: "main", Delivery: "merge", Scoping: false},
	}
	out = render(t, d)
	facts = out[strings.Index(out, "## Facts"):]
	if !strings.Contains(facts, "- **Repos to inspect** (main checkouts, read-only): none configured for scoping.") ||
		!strings.Contains(facts, "- **Skipped repos** (`scoping = false`): `infra` (Infra), `ops`.") {
		t.Errorf("find-task-repos all skipped:\n%s", facts)
	}
	if !strings.Contains(out, "Issues live in Linear, default team `ABC`.") || !strings.Contains(facts, "**Tracker:** `linear`, default team `ABC`") {
		t.Errorf("find-task-repos tracker linear:\n%s", out)
	}

	// find-task-repos: zero repos shows none configured and omits Skipped repos.
	d = sampleData(RoleFindTaskRepos, false, "none")
	d.Repos = nil
	out = render(t, d)
	facts = out[strings.Index(out, "## Facts"):]
	if !strings.Contains(facts, "- **Repos to inspect** (main checkouts, read-only): none configured for scoping.") ||
		strings.Contains(facts, "Skipped repos") {
		t.Errorf("find-task-repos zero repos:\n%s", facts)
	}
}

func TestSubagentModelsFact(t *testing.T) {
	for _, tc := range []struct {
		models Models
		want   string
	}{
		{Models{"b", "e"}, "`b` for builders, `e` for explorers."},
		{Models{"", "e"}, "the harness's default for builders, `e` for explorers."},
		{Models{"b", ""}, "`b` for builders, the harness's default for explorers."},
		{Models{}, "the harness's default for builders, the harness's default for explorers."},
	} {
		d := sampleData(RoleCoordinator, true, "none")
		d.Models = tc.models
		if out := render(t, d); !strings.Contains(out, "\n- **Subagent models:** "+tc.want+"\n") {
			t.Errorf("%+v: the facts lack %q", tc.models, tc.want)
		}
	}
}

func TestLandingFacts(t *testing.T) {
	d := sampleData(RoleCoordinator, true, "none")
	d.Repos = []Repo{
		{Name: "a", Label: "a", Path: "/a", Kind: "git", DefaultBranch: "main", Delivery: "merge", MergeStyle: "rebase"},
		{Name: "b", Label: "b", Path: "/b", Kind: "github", DefaultBranch: "main", Delivery: "pr", MergeStyle: "squash", FinalReview: true},
	}
	want := "  - `a`: `/a`; git, delivery `merge`, default branch `main`; lands as `rebase`, final review optional\n" +
		"  - `b`: `/b`; github, delivery `pr`, default branch `main`\n"
	if out := render(t, d); !strings.Contains(out, want) {
		t.Errorf("the facts lack\n%s", want)
	}
}

func TestTrackerTextDependsOnKind(t *testing.T) {
	none := render(t, sampleData(RoleCoordinator, true, "none"))
	linear := render(t, sampleData(RoleCoordinator, true, "linear"))
	if strings.Contains(none, "Linear") || strings.Contains(none, "linear") {
		t.Error("tracker none mentions Linear")
	}
	if !strings.Contains(linear, "Linear") || !strings.Contains(linear, "Offer to create an issue") {
		t.Error("tracker linear lacks Linear instructions")
	}
}

// Design §11.1.
func TestFileSet(t *testing.T) {
	want := []string{
		"facts/builder.md.tmpl", "facts/coordinator.md.tmpl", "facts/explorer.md.tmpl", "facts/find-task-repos.md.tmpl",
		"facts/reviewer.md.tmpl", "facts/task-summary.md.tmpl",
		"harness/agy/builder.md", "harness/agy/coordinator.md", "harness/agy/explorer.md",
		"harness/claude-code/builder.md", "harness/claude-code/coordinator.md", "harness/claude-code/explorer.md",
		"playbooks/coordinated/10-coordinate.md", "playbooks/coordinated/20-steps.md",
		"playbooks/coordinated/25-reviews.md", "playbooks/coordinated/30-parallelism.md",
		"playbooks/coordinated/40-deliver.md", "playbooks/coordinated/50-delivered.md",
		"roles/builder/10-role.md", "roles/builder/20-brief-rules.md", "roles/builder/30-handoff.md",
		"roles/coordinator/10-locate.md", "roles/coordinator/15-state.md", "roles/coordinator/20-resume.md",
		"roles/coordinator/25-gates.md", "roles/coordinator/30-sources.md", "roles/coordinator/40-task-doc.md",
		"roles/coordinator/50-design.md", "roles/coordinator/60-approval.md",
		"roles/explorer/10-role.md", "roles/explorer/20-report.md",
		"roles/find-task-repos/10-role.md",
		"roles/reviewer/10-role.md", "roles/reviewer/20-scope.md", "roles/reviewer/30-read-only.md", "roles/reviewer/40-format.md",
		"roles/task-summary/10-role.md",
		"shared/commit-message.md", "shared/file-protocol.md", "shared/gates.md", "shared/phase.md", "shared/principles.md",
	}
	_, got, err := templates()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("prompt files:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Design §11.4: only harness sections may name harness tools.
var toolNames = regexp.MustCompile(`\b(Agent tool|SendMessage|Bash|AskUserQuestion|TodoWrite|WebFetch|Grep|Glob|Claude Code|run_in_background|` +
	`agy|BypassSandbox|invoke_subagent|send_message|run_command|read_file|write_file|edit_file|manage_task|` +
	`WaitMsBeforeAsync|NotificationTimeoutSeconds|mh-(builder|explorer))\b|(^|[^\w/])/(clear|compact|(mh[:-])?(new-task|task-summary|find-task-repos))\b`)

func TestNoToolNamesOutsideHarness(t *testing.T) {
	for _, bad := range []string{"use the Agent tool", "suggest `/clear`", "run /new-task", "call SendMessage.",
		"run `/mh-new-task`", "run `/mh:new-task`", "run `/mh:task-summary`",
		"run /find-task-repos", "run `/mh:find-task-repos`", "run `/mh-find-task-repos`",
		"set `BypassSandbox: true`", "with `invoke_subagent`"} {
		if !toolNames.MatchString(bad) {
			t.Fatalf("toolNames misses %q", bad)
		}
	}
	_, names, err := templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if strings.HasPrefix(n, "harness/") {
			continue
		}
		b, _ := fs.ReadFile(prompts.FS, n)
		if m := toolNames.FindString(string(b)); m != "" {
			t.Errorf("%s names harness tool %q; move it to harness/", n, m)
		}
	}
}

// The front matter example has to stay valid as the parser changes (design M1 §7.5).
func TestFrontMatterExample(t *testing.T) {
	out := render(t, sampleData(RoleCoordinator, true, "none"))
	_, rest, found := strings.Cut(out, "```yaml\n")
	example, _, closed := strings.Cut(rest, "```\n")
	if !found || !closed {
		t.Fatal("no yaml example in the coordinator prompt")
	}
	r := frontmatter.Parse([]byte(example))
	if r.State != frontmatter.OK {
		t.Fatalf("example is %s: %v", r.State, r.Errors)
	}
	if w := r.Warnings([]string{"api", "api-step-2"}); len(w) > 0 {
		t.Errorf("example has warnings: %v", w)
	}
}
