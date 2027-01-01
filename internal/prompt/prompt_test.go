package prompt

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/prompts"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/")

func agySampleData(role string) *Data { return sampleDataIn("agy", role) }
func fxSampleData(role string) *Data  { return sampleDataIn("fx", role) }

// sampleDataIn is a task whose coordinator runs in harness, reviewed by Claude Code.
func sampleDataIn(harness, role string) *Data {
	d := sampleData(role, true, "none")
	d.Harness = harness
	d.Models = Models{}
	d.Builder.Harness, d.Builder.Model = harness, ""
	d.Explorer.Harness, d.Explorer.Model = harness, ""
	d.Reviewer.Harness, d.Reviewer.Model = "claude-code", "opus"
	return d
}

// piSampleData is a task whose coordinator runs in pi, so every role is a process,
// also the builder and the reviewer, which run in pi too.
func piSampleData(role string) *Data {
	d := withProcesses(sampleData(role, true, "none"), RoleBuilder, RoleExplorer)
	d.Harness = "pi"
	d.Models = Models{}
	d.Builder.Harness, d.Builder.Model = "pi", "local/model-x"
	d.Reviewer.Harness, d.Reviewer.Model = "pi", ""
	return d
}

func sampleData(role string, withTask bool, trackerKind string) *Data {
	d := &Data{
		Role:     role,
		Version:  "test",
		Identity: Identity{"Pat", "pat", "[agent driven review on behalf of Pat - human review to follow]"},
		Paths:    Paths{"/code", "/code/tasks"},
		Models:   Models{"opus", "opus"},
		Builder:  Agent{"builder", "claude-code", "opus", "subagent", "mh agent run builder", "2h"},
		Explorer: Agent{"explorer", "claude-code", "opus", "subagent", "mh agent run explorer", "30m"},
		Reviewer: Agent{"reviewer", "agy", "gemini-x", "process", "mh agent run reviewer", "30m"},
		Tracker:  Tracker{Kind: trackerKind, IDPattern: "[A-Z][A-Z0-9]+-[0-9]+"},
		Repos: []Repo{
			{Name: "api", Label: "API", Path: "/code/api", Kind: "github", DefaultBranch: "main", Delivery: "pr", MergeStyle: "squash", Stacking: "manual", Scoping: true},
			{Name: "lib", Label: "lib", Path: "/code/lib", Kind: "git", DefaultBranch: "main", Delivery: "merge",
				MergeStyle: "squash", Stacking: "manual", FinalReview: true, SlowInit: true, Scoping: true},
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
	if trackerKind == config.TrackerGitHub {
		d.Tracker.DefaultRepo = "acme/app"
	}
	if withTask {
		d.Resolution = Resolution{Status: "found", Cwd: "/code/tasks/fix-foo", Matches: []string{"fix-foo"}}
		d.Task = &Task{
			Name: "fix-foo", FullName: "fix-foo", Dir: "/code/tasks/fix-foo",
			Issues: []string{"ABC-12"}, Source: "ABC-12", Playbook: "coordinated",
			Worktrees: []Worktree{
				{Dir: "api", Path: "/code/tasks/fix-foo/api", Repo: "api", Branch: "fix-foo",
					Base: "origin/main", Delivery: "pr", DefaultBranch: "main", Stacking: "manual"},
				{Dir: "lib", Path: "/code/tasks/fix-foo/lib", Repo: "lib", Branch: "fix-foo",
					Base: "origin/main", Delivery: "merge", DefaultBranch: "main", Stacking: "manual", SlowInit: true},
			},
		}
		if role == RoleBuilder {
			d.Step = 2
		}
		if trackerKind == config.TrackerGitHub {
			// As mh records --from '#12'.
			d.Task.Issues, d.Task.GitHubIssues, d.Task.Source = []string{"acme/app#12"}, []string{"acme/app#12"}, "#12"
		}
	}
	return d
}

// definitionData turns d into the data for a generated subagent definition.
func definitionData(d *Data) *Data {
	d.Definition, d.Step = true, 0
	return d
}

// inProcess turns d into the data for a prompt that mh agent run renders.
func inProcess(d *Data) *Data {
	d.Process = true
	return d
}

// withProcesses makes roles run as processes in the harness that the reviewer has.
func withProcesses(d *Data, roles ...string) *Data {
	for _, a := range []*Agent{&d.Builder, &d.Explorer} {
		if slices.Contains(roles, a.Role) {
			a.Harness, a.Model, a.RunAs = d.Reviewer.Harness, d.Reviewer.Model, config.RunProcess
		}
	}
	return d
}

// withSubagentReviewer makes the reviewer a subagent in harness, the coordinator's,
// on the coordinator's model. withProcesses has to come first, if at all.
func withSubagentReviewer(d *Data, harness string) *Data {
	d.Reviewer.Harness, d.Reviewer.Model, d.Reviewer.RunAs = harness, "", config.RunSubagent
	if d.Role == RoleReviewer {
		d.Harness = harness
	}
	return d
}

func phaseData(phase string, only bool) *Data {
	d := sampleData(RoleCoordinator, true, "none")
	d.Phase, d.PhaseOnly = phase, only
	return d
}

// withGitHubIssues records GitHub issues next to the tracker's.
func withGitHubIssues(d *Data, refs ...string) *Data {
	d.Task.Issues = append(d.Task.Issues, refs...)
	d.Task.GitHubIssues = refs
	return d
}

// deliveredBy sets how the repo api is delivered, and whether the task has the repo lib,
// which is delivered by merge.
func deliveredBy(d *Data, delivery, stacking string, lib bool) *Data {
	d.Repos[0].Delivery, d.Repos[0].Stacking = delivery, stacking
	d.Task.Worktrees[0].Delivery, d.Task.Worktrees[0].Stacking = delivery, stacking
	if !lib {
		d.Repos, d.Task.Worktrees = d.Repos[:1], d.Task.Worktrees[:1]
	}
	return d
}

// mergeOnly turns d into a task without a repo that's delivered by pull request.
func mergeOnly(d *Data) *Data { return deliveredBy(d, "merge", config.StackingManual, true) }

// withBothStackings adds the repo web, delivered by pull request with gh-stack, to
// api, with manual stacking, and lib, delivered by merge.
func withBothStackings(d *Data) *Data {
	d.Repos = append(d.Repos, Repo{Name: "web", Label: "web", Path: "/code/web", Kind: "github", DefaultBranch: "main", Delivery: "pr",
		MergeStyle: "squash", Stacking: config.StackingGhStack, Scoping: true})
	d.Task.Worktrees = append(d.Task.Worktrees, Worktree{Dir: "web", Path: "/code/tasks/fix-foo/web", Repo: "web", Branch: "fix-foo",
		Base: "origin/main", Delivery: "pr", DefaultBranch: "main", Stacking: config.StackingGhStack})
	return d
}

// withSharedWorktree records two more branches in the worktree lib.
func withSharedWorktree(d *Data) *Data {
	d.Task.Worktrees[1].Branches = "`fix-foo-api` from `fix-foo`, `fix-foo-ui` from `fix-foo-api`"
	return d
}

// surveyData is a task of the test-only type, which has no worktrees.
func surveyData(role string) *Data {
	d := sampleData(role, true, "none")
	d.Type = tasktypetest.New()
	d.Task = &Task{Name: "old-bugs", FullName: "old-bugs", Dir: "/code/tasks/old-bugs", Playbook: d.Type.DefaultPlaybook}
	return d
}

func surveyPhase(phase string, only bool) *Data {
	d := surveyData(RoleCoordinator)
	d.Phase, d.PhaseOnly = phase, only
	return d
}

// reviewData turns d into the data for a review of two pull requests.
func reviewData(d *Data) *Data {
	d.Type = tasktype.Review
	dir := "/code/tasks/review-api-12"
	d.Resolution = Resolution{Status: "found", Cwd: dir, Matches: []string{"review-api-12"}}
	d.Task = &Task{
		Name: "review-api-12", FullName: "review-api-12", Dir: dir, Playbook: d.Type.DefaultPlaybook,
		Worktrees: []Worktree{
			{Dir: "api-pr-12", Path: dir + "/api-pr-12", Repo: "api", PR: 12, Head: "4f2c9e1a7b3d5f60718293a4b5c6d7e8f9012345",
				Delivery: "pr", DefaultBranch: "main", Stacking: "manual"},
			{Dir: "lib-pr-3", Path: dir + "/lib-pr-3", Repo: "lib", PR: 3, Head: "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567",
				Delivery: "merge", DefaultBranch: "main", Stacking: "manual"},
		},
	}
	return d
}

func reviewPhase(phase string, only bool) *Data {
	d := reviewData(sampleData(RoleCoordinator, true, "none"))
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
		if role == RoleCleanupBranches {
			continue // neither a task nor a tracker changes its prompt
		}
		trackers := []string{"none"}
		if role == RoleCoordinator || role == RoleTaskSummary || role == RoleFindTaskRepos {
			trackers = []string{"none", "linear", config.TrackerGitHub}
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
	golden["coordinator-task-none-pi"] = piSampleData(RoleCoordinator)
	noModels := phaseData("done", false)
	noModels.Models, noModels.Builder.Model, noModels.Explorer.Model = Models{}, "", ""
	golden["coordinator-no-models"] = noModels
	for _, role := range []string{RoleBuilder, RoleExplorer, RoleReviewer} {
		claude := sampleData(role, true, "none")
		claude.Harness = "claude-code"
		golden[role+"-process-claude-code"] = inProcess(claude)
		golden[role+"-process-pi"] = inProcess(piSampleData(role))
	}
	for suffix, base := range map[string]func(role string) *Data{"-agy": agySampleData, "-fx": fxSampleData} {
		for _, role := range []string{RoleCoordinator, RoleBuilder, RoleExplorer} {
			golden[role+"-task-none"+suffix] = base(role)
		}
		for _, role := range []string{RoleBuilder, RoleExplorer, RoleReviewer} {
			golden[role+"-process"+suffix] = inProcess(base(role))
		}
	}
	for suffix, base := range map[string]func(role string) *Data{
		"":     func(role string) *Data { return sampleData(role, true, "none") },
		"-agy": agySampleData,
		"-fx":  fxSampleData,
	} {
		for _, role := range []string{RoleBuilder, RoleExplorer} {
			golden[role+"-definition"+suffix] = definitionData(base(role))
			// The text about how roles run is in the core, so the shortest phase has all of it.
			d := withProcesses(base(RoleCoordinator), role)
			d.Phase = "done"
			golden["coordinator-process-"+role+suffix] = d
		}
		golden["coordinator-processes"+suffix] = withProcesses(base(RoleCoordinator), RoleBuilder, RoleExplorer)
		harness := base(RoleCoordinator).Harness
		golden["reviewer-definition"+suffix] = definitionData(withSubagentReviewer(base(RoleReviewer), harness))
		golden["coordinator-subagents"+suffix] = withSubagentReviewer(base(RoleCoordinator), harness)
		only := withSubagentReviewer(withProcesses(base(RoleCoordinator), RoleBuilder, RoleExplorer), harness)
		only.Phase = "done"
		golden["coordinator-subagent-reviewer"+suffix] = only
	}
	for _, phase := range tasktype.Development.Phases {
		golden["coordinator-phase-"+phase] = phaseData(phase, false)
		golden["coordinator-only-"+phase] = phaseData(phase, true)
	}
	for _, phase := range []string{"delivering", "rollout", "done"} {
		golden["coordinator-github-issue-"+phase] = withGitHubIssues(phaseData(phase, false), "acme/widgets#12")
	}
	for _, phase := range []string{"delivering", "design"} {
		golden["coordinator-pr-manual-"+phase] = deliveredBy(phaseData(phase, false), "pr", config.StackingManual, false)
		golden["coordinator-pr-gh-stack-"+phase] = deliveredBy(phaseData(phase, false), "pr", config.StackingGhStack, false)
		golden["coordinator-both-deliveries-"+phase] = withBothStackings(phaseData(phase, false))
	}
	golden["coordinator-merge-all"] = mergeOnly(phaseData(PhaseAll, false))
	golden["coordinator-merge-github-issue"] = withGitHubIssues(mergeOnly(phaseData("delivering", true)), "acme/widgets#12")
	for _, stacking := range []string{config.StackingManual, config.StackingGhStack} {
		golden["coordinator-pr-"+stacking+"-github-issue"] = withGitHubIssues(deliveredBy(phaseData("delivering", true), "pr", stacking, false), "acme/widgets#12")
	}
	warned := phaseData(PhaseAll, false)
	warned.PhaseWarning = "`progress.md` has no front matter"
	golden["coordinator-phase-unknown"] = warned
	golden["coordinator-recorded-fx"] = fxSampleData(RoleCoordinator)
	golden["coordinator-recorded-fx"].Recorded = true
	// The other trackers of a config, as setTrackers finds them.
	linear := sampleData(RoleCoordinator, true, "linear").Tracker
	linear.Name = "default"
	other := Tracker{Name: "other", Kind: "linear", DefaultTeam: "XY", IDPattern: "XY-[0-9]+", URLTemplate: "https://linear.app/other/issue/{id}"}
	named := sampleData(RoleCoordinator, true, "none")
	named.Tracker, named.OtherTrackers = other, []Tracker{linear}
	named.Tracker.From = task.TrackerFromRepos
	golden["coordinator-tracker-repos-linear"] = named
	none := sampleData(RoleCoordinator, true, "none")
	none.Tracker.Name, none.Tracker.From, none.OtherTrackers = "github", task.TrackerFromRepos, []Tracker{linear}
	golden["coordinator-tracker-repos-none"] = none
	mixed := sampleData(RoleCoordinator, true, "linear")
	mixed.Tracker.Name, mixed.Tracker.From, mixed.Tracker.Mixed = "default", task.TrackerFromDefault, []string{"default", "github"}
	golden["coordinator-tracker-mixed"] = mixed
	summary := sampleData(RoleTaskSummary, true, "none")
	summary.Tracker, summary.OtherTrackers = other, []Tracker{linear}
	summary.Tracker.From = task.TrackerFromTask
	golden["task-summary-tracker-task"] = summary
	scoping := sampleData(RoleFindTaskRepos, false, "linear")
	scoping.Tracker.Name, scoping.Tracker.From, scoping.OtherTrackers = "default", task.TrackerFromDefault, []Tracker{other}
	golden["find-task-repos-two-trackers"] = scoping
	golden["cleanup-branches"] = sampleData(RoleCleanupBranches, false, "none")
	noRepos := sampleData(RoleCleanupBranches, false, "none")
	noRepos.Repos = nil
	golden["cleanup-branches-no-repos"] = noRepos
	noDefault := sampleData(RoleFindTaskRepos, false, "none")
	noDefault.Tracker.Name, noDefault.Tracker.From, noDefault.OtherTrackers = "default", task.TrackerFromDefault, []Tracker{other}
	golden["find-task-repos-no-default-tracker"] = noDefault
	github := sampleData(RoleCoordinator, true, config.TrackerGitHub).Tracker
	github.Name = "github"
	otherGitHub := sampleData(RoleCoordinator, true, "linear")
	otherGitHub.OtherTrackers = []Tracker{github, {Name: "more", Kind: config.TrackerGitHub}}
	golden["coordinator-tracker-other-github"] = otherGitHub
	noRepo := sampleData(RoleFindTaskRepos, false, config.TrackerGitHub)
	noRepo.Tracker.DefaultRepo, noRepo.OtherTrackers = "", []Tracker{other}
	golden["find-task-repos-github-no-default-repo"] = noRepo
	freeText := sampleData(RoleCoordinator, true, config.TrackerGitHub)
	freeText.Tracker.DefaultRepo = ""
	freeText.Task.Issues, freeText.Task.GitHubIssues, freeText.Task.Source = nil, nil, "Export photos as PNG"
	golden["coordinator-task-github-no-default-repo"] = freeText
	golden["coordinator-shared-worktree"] = withSharedWorktree(phaseData("done", false))
	golden["builder-shared-worktree"] = withSharedWorktree(sampleData(RoleBuilder, true, "none"))
	for _, phase := range append(tasktypetest.New().Phases, PhaseAll) {
		golden["survey-coordinator-phase-"+phase] = surveyPhase(phase, false)
		if phase != PhaseAll {
			golden["survey-coordinator-only-"+phase] = surveyPhase(phase, true)
		}
	}
	golden["survey-task-summary"] = surveyData(RoleTaskSummary)
	for _, phase := range tasktype.Review.Phases {
		golden["review-coordinator-phase-"+phase] = reviewPhase(phase, false)
		golden["review-coordinator-only-"+phase] = reviewPhase(phase, true)
	}
	for suffix, base := range map[string]func(role string) *Data{
		"":     func(role string) *Data { return sampleData(role, true, "none") },
		"-agy": agySampleData,
		"-fx":  fxSampleData,
	} {
		harness := base(RoleCoordinator).Harness
		golden["review-coordinator-subagents"+suffix] = reviewData(withSubagentReviewer(base(RoleCoordinator), harness))
		golden["review-coordinator-processes"+suffix] = reviewData(withProcesses(base(RoleCoordinator), RoleExplorer))
		golden["review-reviewer-definition"+suffix] = reviewData(definitionData(withSubagentReviewer(base(RoleReviewer), harness)))
		reviewer := base(RoleReviewer)
		reviewer.Harness = harness
		golden["review-reviewer-process"+suffix] = reviewData(inProcess(reviewer))
		golden["review-explorer-definition"+suffix] = reviewData(definitionData(base(RoleExplorer)))
		golden["review-explorer-process"+suffix] = reviewData(inProcess(base(RoleExplorer)))
	}
	golden["review-coordinator-processes-pi"] = reviewData(piSampleData(RoleCoordinator))
	golden["review-coordinator-recorded-fx"] = reviewData(withSubagentReviewer(fxSampleData(RoleCoordinator), "fx"))
	golden["review-coordinator-recorded-fx"].Recorded = true
	golden["review-reviewer-subagent"] = reviewData(withSubagentReviewer(sampleData(RoleReviewer, true, "none"), "claude-code"))
	golden["review-task-summary"] = reviewData(sampleData(RoleTaskSummary, true, "none"))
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

// Every role in a type whose worktrees aren't trusted is told so, whatever the user replaces
// (docs/design/task-types.md §11.2), and no role elsewhere.
func TestUntrusted(t *testing.T) {
	const text = "## Untrusted content\n"
	for _, typ := range tasktype.All() {
		want := typ.Worktrees == tasktype.WorktreesPRHead
		for _, role := range append(slices.Clone(typ.Roles), RoleTaskSummary) {
			data := func(ls *Layers) *Data {
				d := sampleData(role, true, "none")
				if want {
					d = reviewData(d)
				}
				d.Type, d.Layers = typ, ls
				return d
			}
			d := data(nil)
			sections, err := Sections(d)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(sections, func(s Section) bool { return s.Name == "untrusted" })
			if (i >= 0) != want || want && (!sections[i].Protected || sections[i].Phases != nil) {
				t.Errorf("%s's %s has the sections %+v", typ.Name, role, sections)
			}
			if got := strings.Count(render(t, d), text); got != map[bool]int{true: 1}[want] {
				t.Errorf("%s's %s has the text %d times", typ.Name, role, got)
			}
			if !want {
				continue
			}
			mine := &File{Label: "roles/mine.md", Text: "Mine."}
			all := map[string]*File{}
			for _, name := range sectionNames(typ, role) {
				all[name] = mine
			}
			for what, ls := range map[string]*Layers{"sections": {Sections: all}, "a full replacement": {Replacement: mine}} {
				if out := render(t, data(ls)); strings.Count(out, text) != 1 || !strings.Contains(out, "Mine.") {
					t.Errorf("%s's %s with %s:\n%s", typ.Name, role, what, out)
				}
			}
		}
	}

	// Only the session may run something, and the agents it starts leave the refresh to it.
	for role, want := range map[string][2]bool{RoleCoordinator: {true, false}, RoleExplorer: {false, true}, RoleReviewer: {false, true}, RoleTaskSummary: {false, false}} {
		out := render(t, reviewData(sampleData(role, true, "none")))
		if got := [2]bool{strings.Contains(out, "unless the user asks for it"), strings.Contains(out, "Leave the worktrees at their commits.")}; got != want {
			t.Errorf("%s: may run something on request, leaves the worktrees: %v, want %v", role, got, want)
		}
	}
}

// A pull request's worktree has no branch to name.
func TestPullRequestFacts(t *testing.T) {
	for _, role := range []string{RoleCoordinator, RoleExplorer, RoleReviewer, RoleTaskSummary} {
		out := render(t, reviewData(sampleData(role, true, "none")))
		facts := out[strings.LastIndex(out, "## Facts"):]
		if !strings.Contains(facts, "`api-pr-12/`: ") || !strings.Contains(facts, "#12") || !strings.Contains(facts, "`4f2c9e1a7b3d5f60718293a4b5c6d7e8f9012345`") ||
			!strings.Contains(facts, "`prs/api-pr-12/`") || strings.Contains(facts, "``") || strings.Contains(facts, " branch `,") {
			t.Errorf("%s:\n%s", role, facts)
		}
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

func TestSharedWorktreeFacts(t *testing.T) {
	const want = "; more branches in this folder: `fix-foo-api` from `fix-foo`, `fix-foo-ui` from `fix-foo-api`"
	for _, role := range []string{RoleCoordinator, RoleBuilder, RoleExplorer, RoleReviewer, RoleTaskSummary} {
		before := render(t, sampleData(role, true, "none"))
		after := render(t, withSharedWorktree(sampleData(role, true, "none")))
		if strings.Count(after, want) != 1 || strings.Replace(after, want, "", 1) != before {
			t.Errorf("%s: the facts have the branches wrong, or something else changed", role)
		}
	}
}

func TestSectionOrder(t *testing.T) {
	d := sampleData(RoleCoordinator, true, "none")
	got := templatePaths(t, d)
	want := []string{
		"types/development/roles/coordinator/10-locate.md", "types/development/roles/coordinator/15-state.md", "types/development/roles/coordinator/20-resume.md",
		"types/development/roles/coordinator/25-gates.md", "types/development/roles/coordinator/27-agents.md", "types/development/roles/coordinator/30-sources.md", "types/development/roles/coordinator/40-task-doc.md",
		"types/development/roles/coordinator/50-design.md", "types/development/roles/coordinator/60-approval.md",
		"types/development/playbooks/coordinated/10-coordinate.md", "types/development/playbooks/coordinated/20-steps.md",
		"types/development/playbooks/coordinated/25-reviews.md", "types/development/playbooks/coordinated/30-parallelism.md",
		"types/development/playbooks/coordinated/40-deliver.md", "types/development/playbooks/coordinated/45-pull-requests.md", "types/development/playbooks/coordinated/50-delivered.md",
		"types/development/harness/claude-code/coordinator.md", "types/development/facts/coordinator.md.tmpl",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sections:\n%s", strings.Join(got, "\n"))
	}

	d = sampleData(RoleReviewer, true, "none")
	if got := templatePaths(t, d); got[len(got)-2] != "types/development/harness/agy/reviewer.md" {
		t.Errorf("reviewer (agy) lacks its harness notes: %v", got)
	}
	d.Harness = "claude-code"
	if got := templatePaths(t, d); got[len(got)-2] != "types/development/roles/reviewer/40-format.md" {
		t.Errorf("reviewer (Claude Code) got harness notes: %v", got)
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

// A type's own files win over the common ones, by role and by kind of file.
func TestTypeFiles(t *testing.T) {
	d := surveyPhase(PhaseAll, false)
	want := []string{
		"types/survey/roles/coordinator/10-state.md", "types/survey/roles/coordinator/20-rules.md", "types/survey/roles/coordinator/30-design.md",
		"types/survey/playbooks/solo/10-order.md", "types/survey/playbooks/solo/20-shelve.md",
		"types/survey/harness/claude-code/coordinator.md", "types/survey/facts/coordinator.md.tmpl",
	}
	if got := templatePaths(t, d); !slices.Equal(got, want) {
		t.Errorf("sections %q, want %q", got, want)
	}
	d.Harness = "agy"
	if got := templatePaths(t, d); !slices.Equal(got, slices.Delete(slices.Clone(want), 5, 6)) {
		t.Errorf("without notes for the harness, sections %q", got)
	}
	d.Task.Playbook = "coordinated"
	if _, err := Sections(d); err == nil || !strings.Contains(err.Error(), `unknown playbook "coordinated"`) {
		t.Errorf("development's playbook: %v", err)
	}

	d = surveyData(RoleExplorer)
	common := []string{"roles/explorer/10-role.md", "roles/explorer/20-report.md", "harness/claude-code/explorer.md", "facts/explorer.md.tmpl"}
	if got := templatePaths(t, d); !slices.Equal(got, common) {
		t.Errorf("a common role: %q, want %q", got, common)
	}
	d.Type.Prompts.Files = fstest.MapFS{
		"types/survey/roles/explorer/10-look.md": {Data: []byte("Look.")},
		"types/survey/facts/explorer.md.tmpl":    {Data: []byte("Own facts.")},
		"harness/claude-code/explorer.md":        {Data: []byte("Laid over.")},
	}
	own := []string{"types/survey/roles/explorer/10-look.md", "harness/claude-code/explorer.md", "types/survey/facts/explorer.md.tmpl"}
	if got := templatePaths(t, d); !slices.Equal(got, own) {
		t.Errorf("a role of its own: %q, want %q", got, own)
	}
	if got, want := render(t, d), "<!-- mh role explorer, mh test -->\n\nLook.\n\nLaid over.\n\nOwn facts.\n"; got != want {
		t.Errorf("rendered %q, want %q", got, want)
	}
	if got := render(t, sampleData(RoleExplorer, true, "none")); strings.Contains(got, "Laid over.") {
		t.Error("a type's files changed the prompts of another type")
	}

	for _, role := range []string{RoleBuilder, RoleReviewer} {
		if _, err := Sections(surveyData(role)); err == nil || !strings.Contains(err.Error(), "no prompt sections for role") {
			t.Errorf("the %s of a type without one: %v", role, err)
		}
	}
}

// Claude Code's built-in agent types get the models of the roles that are subagents.
func TestBuiltInAgentModels(t *testing.T) {
	const smaller = " for exploration, which may otherwise use a smaller model"
	for _, tc := range []struct {
		models  Models
		process string // a role that is one
		want    string
	}{
		{Models{"b", "e"}, "", "always set `model` explicitly: `e`" + smaller + ", and `b` for anything else."},
		{Models{"b", ""}, "", "leave `model` out for exploration, and set it explicitly for anything else: `b`."},
		{Models{"", "e"}, "", "set `model` explicitly" + smaller + ": `e`. Leave it out for anything else."},
		{Models{"", ""}, "", "leave `model` out too."},
		{Models{"b", "e"}, RoleBuilder, "always set `model` explicitly: `e`."},
		{Models{"b", ""}, RoleBuilder, "leave `model` out too."},
		{Models{"b", "e"}, RoleExplorer, "always set `model` explicitly: `b`."},
		{Models{"", "e"}, RoleExplorer, "leave `model` out too."},
	} {
		d := withProcesses(sampleData(RoleCoordinator, true, "none"), tc.process)
		d.Models = tc.models
		_, got, _ := strings.Cut(render(t, d), " For a built-in agent type, ")
		if got, _, _ = strings.Cut(got, "\n"); got != tc.want {
			t.Errorf("%+v, process %q: %q\nwant %q", tc.models, tc.process, got, tc.want)
		}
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
	if strings.Contains(out, "**User:**") || strings.Contains(out, "model `gemini-x`") || !strings.Contains(out, "none registered") {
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

func TestRoleFacts(t *testing.T) {
	agent := func(role, model, runAs string) Agent { return Agent{role, "h", model, runAs, "", "9m"} }
	for _, tc := range []struct {
		agent Agent
		want  string
	}{
		{agent(RoleBuilder, "m", config.RunSubagent), "builder: `h` harness, model `m`; a subagent"},
		{agent(RoleBuilder, "", config.RunSubagent), "builder: `h` harness, your model; a subagent"},
		{agent(RoleBuilder, "m", config.RunProcess), "builder: `h` harness, model `m`; a separate process, limited to `9m` per run"},
		{agent(RoleBuilder, "", config.RunProcess), "builder: `h` harness, the harness's default model; a separate process, limited to `9m` per run"},
	} {
		d := sampleData(RoleCoordinator, true, "none")
		d.Builder = tc.agent
		if out := render(t, d); !strings.Contains(out, "\n- **Roles:**\n  - "+tc.want+"\n  - explorer: ") {
			t.Errorf("%+v: the facts lack %q", tc.agent, tc.want)
		}
	}
}

func TestRolesAs(t *testing.T) {
	d := sampleData(RoleCoordinator, true, "none")
	check := func(subagents, processes string) {
		t.Helper()
		if s, p := d.RolesAs(config.RunSubagent), d.RolesAs(config.RunProcess); s != subagents || p != processes {
			t.Errorf("subagents %q, processes %q; want %q and %q", s, p, subagents, processes)
		}
	}
	check("builders and explorers", "reviewers")
	withProcesses(d, RoleBuilder)
	check("explorers", "builders and reviewers")
	withProcesses(d, RoleExplorer)
	check("", "builders, explorers and reviewers")
	d.Reviewer.RunAs = config.RunSubagent
	check("reviewers", "builders and explorers")
	d.Builder.RunAs, d.Explorer.RunAs = config.RunSubagent, config.RunSubagent
	check("builders, explorers and reviewers", "")
	d.Type = tasktypetest.New()
	check("explorers", "")
	if got := d.SubagentNames(); got != "`mh-explorer`" {
		t.Errorf("the subagents of a type with only an explorer: %s", got)
	}
}

// The coordinator's prompt has the instructions for how each role runs, and only those.
func TestRunModeTexts(t *testing.T) {
	for _, base := range []func() *Data{
		func() *Data { return sampleData(RoleCoordinator, true, "none") },
		func() *Data { return agySampleData(RoleCoordinator) },
		func() *Data { return fxSampleData(RoleCoordinator) },
	} {
		for _, processes := range [][]string{
			nil, {RoleBuilder}, {RoleExplorer}, {RoleBuilder, RoleExplorer},
			{RoleReviewer}, {RoleBuilder, RoleReviewer}, {RoleExplorer, RoleReviewer}, {RoleBuilder, RoleExplorer, RoleReviewer},
		} {
			d := withProcesses(base(), processes...)
			reviewer := slices.Contains(processes, RoleReviewer)
			if !reviewer {
				withSubagentReviewer(d, d.Harness)
			}
			out := render(t, d)
			check := func(text string, want bool) {
				t.Helper()
				if strings.Contains(out, text) != want {
					t.Errorf("%s, processes %q: has %q: %v, want %v", d.Harness, processes, text, !want, want)
				}
			}
			for _, role := range []string{RoleBuilder, RoleExplorer, RoleReviewer} {
				process := slices.Contains(processes, role)
				check("`mh-"+role+"`", !process)
				check("`mh agent run "+role+" --brief ", process)
			}
			for _, bad := range []string{" as ,", "()", "explicitly: ."} {
				check(bad, false)
			}
			check("\n- **Subagents** (", len(processes) < 3)
			check("\n- **Processes** (", len(processes) > 0)
			check("are started with `mh agent run`:\n1. ", !reviewer && len(processes) > 0)
			check("For reviews, see", reviewer && len(processes) > 1)
			check("**Reviews** are separate processes", reviewer && len(processes) == 1)
			check("Continue an explorer with", slices.Contains(processes, RoleBuilder) && !slices.Contains(processes, RoleExplorer))
			check("- **Re-reviews.**", !reviewer)
			check("For what to send a reviewer, see", !reviewer)
			check("`REVIEW FAILED`", reviewer)
			check("says that the review no longer counts, ignore it and wait for the reviewer that replaced it", !reviewer)
			check("written by `mh agent finish`", !reviewer)
			check("--resume", len(processes) > 0)
			if d.Harness == "fx" {
				check("`mh-runner`", len(processes) > 0)
				check("as under \"Processes\" below", len(processes) > 0 && len(processes) < 3)
				check("\n- **Runners.**", len(processes) == 3)
				check("\n- **Quiet messages.** While a subagent runs a long command of its own", len(processes) < 3)
				check("look once with `action` `status`", len(processes) < 3)
				check("another `message` to the same `agent`", len(processes) < 3)
				check("command again with that brief and `--resume`, through a new `mh-runner`", slices.Contains(processes, RoleBuilder))
			}
		}
	}
}

// How a reviewer that's a subagent records its review is in protected sections.
func TestSubagentReviewerReplaced(t *testing.T) {
	d := withSubagentReviewer(sampleData(RoleReviewer, true, "none"), "claude-code")
	d.Layers = &Layers{Replacement: &File{Label: "roles/reviewer.md", Text: "Mine."}}
	out := render(t, d)
	for _, want := range []string{"Mine.", "`mh agent begin reviewer --brief <brief> --out <findings file>`", "as a command of its own and with the two paths",
		"One that only asks you to finish doesn't start a round", "**Hand in the findings**", "Don't run `mh agent begin` again", "**Your reply**"} {
		if !strings.Contains(out, want) {
			t.Errorf("a full replacement lost %q", want)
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

// Only the worktree of a repo delivered by PR has its stacking.
func TestStackingFacts(t *testing.T) {
	d := sampleData(RoleCoordinator, true, "none")
	d.Task.Worktrees[0].Stacking = config.StackingGhStack
	const line = "  - `%s/`: repo `%[1]s`, branch `fix-foo`, cut from `origin/main`; delivery `%s`, default branch `main`%s\n"
	want := fmt.Sprintf(line, "api", "pr", "; stacking `gh-stack`") + fmt.Sprintf(line, "lib", "merge", "; slow-init")
	if out := render(t, d); !strings.Contains(out, want) || strings.Count(out, "; stacking ") != 1 {
		t.Errorf("the facts lack\n%s", want)
	}
}

// Each delivery and stacking has its text only in a task with such a repo.
func TestDeliveryTexts(t *testing.T) {
	texts := map[string]string{ // text: what needs it
		"\n### `merge` repos: land on the default branch\n":   "merge",
		"mh task land --repo":                                 "merge",
		"\n## Pull requests\n":                                "pr",
		"For `pr` repos, see \"Pull requests\".":              "pr",
		"**PR plan.**":                                        "pr",
		"mh task add-branch":                                  "pr",
		"**Layers** are made":                                 "pr",
		"which review comments are settled, and how.":         "pr",
		"where the PRs ended":                                 "pr",
		"gh pr edit <n> --base <default>":                     config.StackingManual,
		"gh stack ":                                           config.StackingGhStack,
		"Never run `gh stack sync --prune`":                   config.StackingGhStack,
		"With `manual`, that's the restack you do next. With": "both",
		"PR links and state. Landings":                        "no pr",
		"PR state for `pr` repos":                             "no pr",
	}
	for name, tc := range map[string]struct {
		data *Data
		has  []string
	}{
		"merge":         {mergeOnly(phaseData(PhaseAll, false)), []string{"merge", "no pr"}},
		"manual":        {deliveredBy(phaseData(PhaseAll, false), "pr", config.StackingManual, false), []string{"pr", config.StackingManual}},
		"gh-stack":      {deliveredBy(phaseData(PhaseAll, false), "pr", config.StackingGhStack, false), []string{"pr", config.StackingGhStack}},
		"merge and pr":  {phaseData(PhaseAll, false), []string{"merge", "pr", config.StackingManual}},
		"every kind":    {withBothStackings(phaseData(PhaseAll, false)), []string{"merge", "pr", config.StackingManual, config.StackingGhStack, "both"}},
		"merge stacked": {deliveredBy(phaseData(PhaseAll, false), "merge", config.StackingGhStack, true), []string{"merge", "no pr"}},
	} {
		out := render(t, tc.data)
		for _, always := range []string{"\n## Deliver\n", "\n## Commit messages\n", "\n## When everything is delivered\n"} {
			if !strings.Contains(out, always) {
				t.Errorf("%s: lacks %q", name, always)
			}
		}
		for text, needs := range texts {
			if want := slices.Contains(tc.has, needs); strings.Contains(out, text) != want {
				t.Errorf("%s: has %q: %v, want %v", name, text, !want, want)
			}
		}
	}
}

func TestDelivers(t *testing.T) {
	merge := Repo{Delivery: "merge", Stacking: config.StackingGhStack}
	pr := Repo{Delivery: "pr", Stacking: config.StackingManual}
	worktree := func(r Repo) Worktree { return Worktree{Delivery: r.Delivery, Stacking: r.Stacking} }
	for name, tc := range map[string]struct {
		data                       Data
		merge, pr, manual, ghStack bool
	}{
		"nothing":                      {Data{}, false, false, false, false},
		"no task":                      {Data{Repos: []Repo{merge, pr}}, true, true, true, false},
		"no worktrees":                 {Data{Repos: []Repo{pr}, Task: &Task{}}, false, true, true, false},
		"the task's repos":             {Data{Repos: []Repo{merge, pr}, Task: &Task{Worktrees: []Worktree{worktree(merge)}}}, true, false, false, false},
		"a repo that isn't configured": {Data{Repos: []Repo{pr}, Task: &Task{Worktrees: []Worktree{{}}}}, false, true, true, false},
		"one of them isn't configured": {Data{Repos: []Repo{pr}, Task: &Task{Worktrees: []Worktree{{}, worktree(merge)}}}, true, false, false, false},
	} {
		d := tc.data
		if d.Delivers("merge") != tc.merge || d.Delivers("pr") != tc.pr || d.Stacks(config.StackingManual) != tc.manual || d.Stacks(config.StackingGhStack) != tc.ghStack {
			t.Errorf("%s: merge %v, pr %v, manual %v, gh-stack %v", name, d.Delivers("merge"), d.Delivers("pr"), d.Stacks(config.StackingManual), d.Stacks(config.StackingGhStack))
		}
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

// GitHub issues are read with gh whatever the tracker is.
func TestGitHubIssueReading(t *testing.T) {
	reading := []string{
		"A GitHub issue, as a URL or `owner/repo#12`, is an issue, whatever the tracker is.",
		"Read it and its comments with `gh`, and what it links.",
		"If `gh` is missing or can't read it, say so and ask the user to paste the issue.",
	}
	for _, role := range []string{RoleCoordinator, RoleFindTaskRepos} {
		for _, kind := range []string{"none", "linear"} {
			out := render(t, sampleData(role, role == RoleCoordinator, kind))
			want := slices.Clone(reading)
			if role == RoleCoordinator {
				want = append(want, "Register it with `mh task add-issue 'owner/repo#12'`")
				if kind == "linear" {
					want = append(want, "no offer to create a tracker issue")
				} else if strings.Contains(out, "no offer to create a tracker issue") {
					t.Errorf("%s, tracker none: mentions an offer it doesn't make", role)
				}
			} else {
				want = append(want, "mh task new <repo>-<number>-<slug> --repos <r1,r2> --from 'owner/repo#12'")
			}
			for _, w := range want {
				if !strings.Contains(out, w) {
					t.Errorf("%s, tracker %s: lacks %q", role, kind, w)
				}
			}
		}
	}
}

// With a github tracker, the text says what a bare #12 means, and mh gets the full form.
func TestGitHubTracker(t *testing.T) {
	const github = config.TrackerGitHub
	for _, role := range []string{RoleCoordinator, RoleFindTaskRepos, RoleTaskSummary} {
		for _, repo := range []string{"acme/app", ""} {
			d := sampleData(role, role != RoleFindTaskRepos, github)
			// Keys that the kind ignores.
			d.Tracker.DefaultRepo, d.Tracker.DefaultTeam, d.Tracker.URLTemplate = repo, "ABC", "https://linear.app/ws/issue/{id}"
			out := render(t, d)
			want := []string{"- **Tracker:** `github`, no default repo."}
			unwanted := []string{"ABC", "[A-Z]", "linear", "Linear", "whatever the tracker is", "No issue tracker"}
			if repo != "" {
				want = []string{"- **Tracker:** `github`, default repo `acme/app`."}
			}
			if role != RoleTaskSummary {
				want = append(want, "Read an issue and its comments with `gh`, and what it links.", "If `gh` is missing or can't read it, say so")
				if repo == "" {
					want = append(want, "Issues live on GitHub. ", "if nothing says which repo it means, ask the user")
					unwanted = append(unwanted, "to pass on as")
				} else {
					want = append(want, "Issues live on GitHub, in `acme/app` unless", "A bare `#12` means `acme/app#12`")
				}
			}
			if role == RoleCoordinator {
				want = append(want, "Register it with `mh task add-issue 'owner/repo#12'`: always in full and quoted")
			}
			for _, w := range want {
				if !strings.Contains(out, w) {
					t.Errorf("%s, default repo %q: lacks %q", role, repo, w)
				}
			}
			for _, u := range unwanted {
				if strings.Contains(out, u) {
					t.Errorf("%s, default repo %q: has %q", role, repo, u)
				}
			}
		}
	}
	for _, withTask := range []bool{true, false} {
		if want := "or a bare `#12`, to pass on as `'acme/app#12'`"; !strings.Contains(render(t, sampleData(RoleCoordinator, withTask, github)), want) {
			t.Errorf("coordinator, task %v: lacks %q", withTask, want)
		}
	}
	for _, role := range []string{RoleCoordinator, RoleFindTaskRepos, RoleTaskSummary} {
		for _, kind := range []string{"none", "linear"} {
			d := sampleData(role, role != RoleFindTaskRepos, kind)
			without := render(t, d)
			d.Tracker.DefaultRepo = "acme/app"
			if render(t, d) != without {
				t.Errorf("%s, tracker %s: a default repo changes the prompt", role, kind)
			}
		}
	}
}

const offerHeading = "### Offer to create an issue\n"

// linearOffer is the whole section with a linear tracker, which the GitHub offer mustn't change.
const linearOffer = offerHeading + "\n" +
	"Only when no source is an issue or links to one. Ask the user whether they want one. If they do, create it after `task.md` is written:\n" +
	"1. Ask which team, suggesting TEAM. Assign it to the user unless they say otherwise.\n" +
	"2. Search for duplicates first.\n" +
	"3. Draft a human-readable title and description that link the sources. Put agent-specific detail in a collapsible \"Agent notes\" section at the end, if the tracker supports one. Get the user's OK on the draft.\n" +
	"4. Record the ID and link in `task.md` and `progress.md`, and register it with the task as above.\n\n" +
	"Never rename the task or its branches for an issue: branch names are fixed when the task is created.\n"

// offerIn returns the section that offers to create an issue, or "" if out has none.
func offerIn(out string) string {
	_, section, found := strings.Cut(out, offerHeading)
	if !found {
		return ""
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return offerHeading + section
}

func TestLinearOffer(t *testing.T) {
	for team, suggested := range map[string]string{"ABC": "`ABC`", "": "the one other tasks use"} {
		d := sampleData(RoleCoordinator, true, "linear")
		d.Tracker.DefaultTeam = team
		want := strings.Replace(linearOffer, "TEAM", suggested, 1)
		if got := offerIn(render(t, d)); got != want {
			t.Errorf("default team %q: the offer is\n%s\nwant\n%s", team, got, want)
		}
		d.OtherTrackers = []Tracker{{Name: "github", Kind: config.TrackerGitHub, DefaultRepo: "acme/app"}}
		if got := offerIn(render(t, d)); got != want {
			t.Errorf("default team %q, another tracker of kind github: the offer is\n%s\nwant\n%s", team, got, want)
		}
	}
}

func TestGitHubOffer(t *testing.T) {
	rules := []string{
		"Only when no source is an issue or links to one, and `progress.md` doesn't say that the user declined.",
		"If they don't, note that under Sources in `progress.md` and don't offer again.",
		"create it after `task.md` is written",
		"`gh repo view <owner>/<repo> --json visibility,viewerPermission,hasIssuesEnabled`",
		"If issues are off there, ask for another repo.",
		"`gh issue list -R <owner>/<repo> --state all --search '<words>'`",
		"If one covers the task, offer to use it instead.",
		"that link the sources, with the text in `notes/issue-draft.md`",
		"Follow the repo's issue template, if `.github/ISSUE_TEMPLATE` has one that fits.",
		"\"Agent notes\" section (`<details>`)",
		"If the repo is public, keep internal names, customers, metrics and links out of all of it, the agent notes too.",
		"Show the user the repo, whether it's public, whether the issue will be assigned to them, the title and the full text, and get their yes.",
		"No labels, milestones or projects unless they ask.",
		"`gh issue create -R <owner>/<repo> --title '<title>' --body-file notes/issue-draft.md`",
		"Add `--assignee @me` only if the permission is `ADMIN`, `MAINTAIN`, `WRITE` or `TRIAGE`, and the user didn't say otherwise.",
		"If it fails, check with `gh issue list -R <owner>/<repo> --state all`, without `--search`, that no issue was created before you run it again.",
		"If `gh` is missing or can't create it, say so and give the user the draft.",
		"Record the ID and link in `task.md` and `progress.md`, and register it with the task as above.",
		"Never rename the task or its branches for an issue",
	}
	for repo, ask := range map[string]string{
		"acme/app": "1. Ask which repo, suggesting `acme/app`. Read",
		"":         "1. Ask which repo it goes in. Read",
	} {
		for _, withTask := range []bool{true, false} {
			d := sampleData(RoleCoordinator, withTask, config.TrackerGitHub)
			d.Tracker.DefaultRepo = repo
			got := offerIn(render(t, d))
			for _, rule := range append([]string{ask}, rules...) {
				if !strings.Contains(got, rule) {
					t.Errorf("default repo %q, task %v: the offer lacks %q", repo, withTask, rule)
				}
			}
			for _, unwanted := range []string{"team", "if the tracker supports one"} {
				if strings.Contains(got, unwanted) {
					t.Errorf("default repo %q, task %v: the offer has Linear's %q", repo, withTask, unwanted)
				}
			}
		}
	}

	none := sampleData(RoleCoordinator, true, "none")
	if got := offerIn(render(t, none)); got != "" {
		t.Errorf("tracker none: offers an issue:\n%s", got)
	}
	none.OtherTrackers = []Tracker{{Name: "github", Kind: config.TrackerGitHub, DefaultRepo: "acme/app"}}
	if got := offerIn(render(t, none)); got != "" {
		t.Errorf("tracker none, another of kind github: offers an issue:\n%s", got)
	}
}

// The rules for closing GitHub issues are only for a task that has one, whatever the tracker is.
func TestGitHubIssueClosing(t *testing.T) {
	texts := []string{"\n### GitHub issues\n", "gh issue close", "Closing keywords follow", "for each GitHub issue, its verdict", "**After each landing,**", "Don't set `phase` to `done` while"}
	for _, kind := range []string{"none", "linear"} {
		without := render(t, sampleData(RoleCoordinator, true, kind))
		with := render(t, withGitHubIssues(sampleData(RoleCoordinator, true, kind), "acme/widgets#12", "acme/tools#3"))
		for _, text := range texts {
			if strings.Contains(without, text) {
				t.Errorf("tracker %s: has %q without a GitHub issue", kind, text)
			}
			if !strings.Contains(with, text) {
				t.Errorf("tracker %s: lacks %q", kind, text)
			}
		}
		if want := "On record for this task: `acme/widgets#12`, `acme/tools#3`. "; !strings.Contains(with, want) {
			t.Errorf("tracker %s: lacks %q", kind, want)
		}
	}
}

// The rules for issues in pull requests need both a GitHub issue and a repo delivered by PR.
func TestGitHubIssuesInPullRequests(t *testing.T) {
	const (
		always = iota
		withGhStack
		withMerge
	)
	texts := map[string]int{}
	for _, text := range []string{
		"or the PR plan, settle for each issue", "with the layers in a `pr` repo", "That's for landings by `merge`", "if a commit or a PR had a keyword",
		"Reword closing keywords in the layers' commit messages", "The plan has a line for each issue", "**One PR per completed issue closes it:**",
		"Part of <owner>/<repo>#12", "**Before you merge a PR with a closing keyword**", "**After each merge,**", "Landed in <owner>/<repo>#34.",
		"or to none for a private issue in a public repo", "names what has to be merged or landed before the PR with the keyword", "**No title has a closing keyword:**",
		"**A public repo's PR doesn't name an issue of a private repo,**", "gh pr view <n> --json body --jq .body",
		"If a commit of that PR has one too, reword it, push the layer as after a rebase",
	} {
		texts[text] = always
	}
	texts[", or one above it in its stack, check"] = withGhStack
	texts["If the issue also needed PRs, it names them too"] = withMerge
	texts["If the issue also needed `merge` repos, it names their landed commits too"] = withMerge
	texts["one of those repos is private or hosted elsewhere"] = withMerge
	for name, tc := range map[string]struct {
		deliver func(*Data) *Data
		has     []int
	}{
		"merge":    {mergeOnly, nil},
		"manual":   {func(d *Data) *Data { return deliveredBy(d, "pr", config.StackingManual, false) }, []int{always}},
		"gh-stack": {func(d *Data) *Data { return deliveredBy(d, "pr", config.StackingGhStack, false) }, []int{always, withGhStack}},
		"both":     {withBothStackings, []int{always, withGhStack, withMerge}},
	} {
		without := render(t, tc.deliver(phaseData(PhaseAll, false)))
		with := render(t, withGitHubIssues(tc.deliver(phaseData(PhaseAll, false)), "acme/widgets#12"))
		for text, needs := range texts {
			if strings.Contains(without, text) {
				t.Errorf("%s: has %q without a GitHub issue", name, text)
			}
			if want := slices.Contains(tc.has, needs); strings.Contains(with, text) != want {
				t.Errorf("%s with a GitHub issue: has %q: %v, want %v", name, text, !want, want)
			}
		}
	}
}

// Design §11.1.
func TestFileSet(t *testing.T) {
	want := []string{
		"facts/cleanup-branches.md.tmpl", "facts/explorer.md.tmpl", "facts/find-task-repos.md.tmpl", "facts/task-summary.md.tmpl",
		"harness/agy/explorer.md",
		"harness/claude-code/explorer.md",
		"harness/fx/explorer.md",
		"roles/cleanup-branches/10-role.md",
		"roles/explorer/10-role.md", "roles/explorer/20-report.md",
		"roles/find-task-repos/10-role.md",
		"roles/task-summary/10-role.md",
		"shared/close-issues.md", "shared/commit-message.md", "shared/file-protocol.md", "shared/findings-format.md", "shared/findings-hand-in.md", "shared/gates.md",
		"shared/github-issues.md", "shared/github-tracker.md", "shared/other-trackers.md", "shared/phase.md",
		"shared/principles.md", "shared/process.md", "shared/read-only.md", "shared/stop-and-report.md", "shared/tracker-facts.md", "shared/untrusted.md",
		"types/development/facts/builder.md.tmpl", "types/development/facts/coordinator.md.tmpl", "types/development/facts/reviewer.md.tmpl",
		"types/development/harness/agy/builder.md", "types/development/harness/agy/coordinator.md", "types/development/harness/agy/reviewer.md",
		"types/development/harness/claude-code/builder.md", "types/development/harness/claude-code/coordinator.md",
		"types/development/harness/fx/builder.md", "types/development/harness/fx/coordinator.md", "types/development/harness/fx/reviewer.md",
		"types/development/harness/pi/coordinator.md",
		"types/development/playbooks/coordinated/10-coordinate.md", "types/development/playbooks/coordinated/20-steps.md", "types/development/playbooks/coordinated/25-reviews.md", "types/development/playbooks/coordinated/30-parallelism.md",
		"types/development/playbooks/coordinated/40-deliver.md", "types/development/playbooks/coordinated/45-pull-requests.md", "types/development/playbooks/coordinated/50-delivered.md",
		"types/development/roles/builder/10-role.md", "types/development/roles/builder/20-brief-rules.md", "types/development/roles/builder/30-handoff.md",
		"types/development/roles/coordinator/10-locate.md", "types/development/roles/coordinator/15-state.md", "types/development/roles/coordinator/20-resume.md", "types/development/roles/coordinator/25-gates.md",
		"types/development/roles/coordinator/27-agents.md", "types/development/roles/coordinator/30-sources.md", "types/development/roles/coordinator/40-task-doc.md", "types/development/roles/coordinator/50-design.md",
		"types/development/roles/coordinator/60-approval.md",
		"types/development/roles/reviewer/10-role.md", "types/development/roles/reviewer/20-scope.md", "types/development/roles/reviewer/30-read-only.md", "types/development/roles/reviewer/40-format.md",
		"types/review/facts/coordinator.md.tmpl", "types/review/facts/reviewer.md.tmpl",
		"types/review/harness/agy/coordinator.md", "types/review/harness/agy/reviewer.md",
		"types/review/harness/claude-code/coordinator.md", "types/review/harness/claude-code/reviewer.md",
		"types/review/harness/fx/coordinator.md", "types/review/harness/fx/reviewer.md",
		"types/review/harness/pi/coordinator.md",
		"types/review/playbooks/guided/10-summary.md", "types/review/playbooks/guided/20-full-review.md", "types/review/playbooks/guided/30-choices.md",
		"types/review/playbooks/guided/40-posted.md", "types/review/playbooks/guided/50-finish.md",
		"types/review/roles/coordinator/10-role.md", "types/review/roles/coordinator/20-state.md", "types/review/roles/coordinator/30-untrusted.md",
		"types/review/roles/coordinator/40-gates.md", "types/review/roles/coordinator/50-agents.md",
		"types/review/roles/reviewer/10-role.md", "types/review/roles/reviewer/20-scope.md", "types/review/roles/reviewer/30-untrusted.md",
		"types/review/roles/reviewer/40-read-only.md", "types/review/roles/reviewer/50-format.md",
	}
	_, got, err := templates(tasktype.Development)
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
	`WaitMsBeforeAsync|NotificationTimeoutSeconds|mh_agent_run|fx|read_tool_result|grep_files|glob_files|install_skill|yield_time_ms|mh-(builder|explorer|reviewer|runner))\b|` +
	`(^|[^\w/])/(clear|compact|new|(mh[:-])?(new-task|task-summary|find-task-repos|cleanup-branches))\b|\$mh-new-task\b`)

var harnessNotes = regexp.MustCompile(`^(types/[^/]+/)?harness/`)

func TestNoToolNamesOutsideHarness(t *testing.T) {
	for _, bad := range []string{"use the Agent tool", "suggest `/clear`", "run /new-task", "call SendMessage.",
		"run `/mh-new-task`", "run `/mh:new-task`", "run `/mh:task-summary`",
		"run /find-task-repos", "run `/mh:find-task-repos`", "run `/mh-find-task-repos`",
		"run /cleanup-branches", "run `/mh:cleanup-branches`", "run `/mh-cleanup-branches`",
		"set `BypassSandbox: true`", "with `invoke_subagent`",
		"run `$mh-new-task`", "through `mh-runner`", "with `read_tool_result`",
		"start it with `mh_agent_run`", "suggest `/new`"} {
		if !toolNames.MatchString(bad) {
			t.Fatalf("toolNames misses %q", bad)
		}
	}
	_, names, err := templates(tasktype.Development)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if harnessNotes.MatchString(n) {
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
	for _, d := range []*Data{sampleData(RoleCoordinator, true, "none"), reviewPhase(PhaseAll, false)} {
		typ := d.TaskType()
		_, rest, found := strings.Cut(render(t, d), "```yaml\n")
		example, _, closed := strings.Cut(rest, "```\n")
		if !found || !closed {
			t.Fatalf("no yaml example in %s's coordinator prompt", typ.Name)
		}
		r := frontmatter.Parse([]byte(example), typ)
		if r.State != frontmatter.OK {
			t.Fatalf("%s's example is %s: %v", typ.Name, r.State, r.Errors)
		}
		if w := r.Warnings([]string{"api", "api-step-2"}); len(w) > 0 {
			t.Errorf("%s's example has warnings: %v", typ.Name, w)
		}
	}
}
