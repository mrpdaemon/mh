package prompts

import (
	"bytes"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"
	"text/template"
)

// These mirror the template data contract in design §11.3. Step 6 replaces
// them with the real types and golden tests.
type (
	identity   struct{ DisplayName, GithubOwner, ReviewMarker string }
	paths      struct{ CodeDir, TasksDir string }
	models     struct{ Builder, Explorer string }
	reviewer   struct{ Harness, Model, Command string }
	tracker    struct{ Kind, DefaultTeam, IDPattern, URLTemplate string }
	resolution struct {
		Status, Cwd string
		Matches     []string
	}
	repo struct {
		Name, Label, Path, Kind, DefaultBranch, Delivery string
		SlowInit, Scoping                                bool
	}
	worktree struct {
		Dir, Path, Repo, Branch, Base, Delivery, DefaultBranch string
		SlowInit                                               bool
	}
	task struct {
		Name, FullName, Dir string
		Issues              []string
		Source, Playbook    string
		Worktrees           []worktree
	}
	data struct {
		Role, Version string
		Identity      identity
		Paths         paths
		Models        models
		Reviewer      reviewer
		Tracker       tracker
		Repos         []repo
		Resolution    resolution
		Task          *task
		Step          int
		Harness       string
	}
)

func sampleData(role string, withTask bool, trackerKind string) data {
	d := data{
		Role:     role,
		Version:  "test",
		Identity: identity{"Pat", "pat", "[agent driven review on behalf of Pat - human review to follow]"},
		Paths:    paths{"/code", "/code/tasks"},
		Models:   models{"opus", "opus"},
		Reviewer: reviewer{"agy", "gemini-x", "mh agent run reviewer"},
		Tracker:  tracker{Kind: trackerKind, IDPattern: "[A-Z][A-Z0-9]+-[0-9]+"},
		Repos: []repo{
			{Name: "api", Label: "API", Path: "/code/api", Kind: "github", DefaultBranch: "main", Delivery: "pr", Scoping: true},
			{Name: "lib", Label: "Lib", Path: "/code/lib", Kind: "git", DefaultBranch: "main", Delivery: "merge", SlowInit: true, Scoping: true},
		},
		Resolution: resolution{Status: "none", Cwd: "/home/pat"},
		Harness:    "claude-code",
	}
	if trackerKind == "linear" {
		d.Tracker.DefaultTeam = "ABC"
	}
	if withTask {
		d.Resolution = resolution{Status: "found", Cwd: "/code/tasks/fix-foo", Matches: []string{"fix-foo"}}
		d.Task = &task{
			Name: "fix-foo", FullName: "fix-foo", Dir: "/code/tasks/fix-foo",
			Issues: []string{"ABC-12"}, Source: "ABC-12", Playbook: "coordinated",
			Worktrees: []worktree{{Dir: "lib", Path: "/code/tasks/fix-foo/lib", Repo: "lib", Branch: "fix-foo",
				Base: "origin/main", Delivery: "merge", DefaultBranch: "main", SlowInit: true}},
		}
		d.Step = 2
	}
	return d
}

func parseAll(t *testing.T) (*template.Template, []string) {
	t.Helper()
	root := template.New("").Option("missingkey=error")
	var names []string
	err := fs.WalkDir(FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(FS, p)
		if err != nil {
			return err
		}
		if _, err := root.New(p).Parse(string(b)); err != nil {
			t.Errorf("parse %s: %v", p, err)
		}
		names = append(names, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	return root, names
}

// sections lists the files assembled for a role, in the §11.2 order (without
// the header and facts, which step 6 adds).
func sections(names []string, role string) []string {
	var out []string
	for _, prefix := range []string{"roles/" + role + "/", "playbooks/coordinated/"} {
		if prefix == "playbooks/coordinated/" && role != "coordinator" {
			continue
		}
		for _, n := range names {
			if strings.HasPrefix(n, prefix) {
				out = append(out, n)
			}
		}
	}
	h := "harness/claude-code/" + role + ".md"
	for _, n := range names {
		if n == h {
			out = append(out, n)
		}
	}
	return out
}

func render(t *testing.T, tmpl *template.Template, names []string, d data) string {
	t.Helper()
	var parts []string
	for _, n := range sections(names, d.Role) {
		var b bytes.Buffer
		if err := tmpl.ExecuteTemplate(&b, n, d); err != nil {
			t.Fatalf("render %s for %s: %v", n, d.Role, err)
		}
		parts = append(parts, strings.TrimSpace(b.String()))
	}
	return strings.Join(parts, "\n\n") + "\n"
}

var roles = []string{"coordinator", "reviewer", "builder", "explorer"}

func TestRolesRender(t *testing.T) {
	tmpl, names := parseAll(t)
	for _, role := range roles {
		if len(sections(names, role)) == 0 {
			t.Errorf("no sections for role %s", role)
		}
		for _, withTask := range []bool{false, true} {
			for _, tk := range []string{"none", "linear"} {
				out := render(t, tmpl, names, sampleData(role, withTask, tk))
				if strings.Contains(out, "<no value>") {
					t.Errorf("%s (task=%v, tracker=%s): rendered <no value>", role, withTask, tk)
				}
				if strings.Contains(out, "\n\n\n") {
					t.Errorf("%s (task=%v, tracker=%s): rendered blank-line runs", role, withTask, tk)
				}
			}
		}
	}
}

func TestVariants(t *testing.T) {
	tmpl, names := parseAll(t)

	d := sampleData("coordinator", false, "none")
	d.Resolution = resolution{Status: "ambiguous", Cwd: "/code/tasks", Matches: []string{"a", "b"}}
	if out := render(t, tmpl, names, d); !strings.Contains(out, "Candidates: `a`, `b`.") {
		t.Error("ambiguous resolution doesn't list candidates")
	}

	d = sampleData("builder", true, "none")
	d.Step = 0
	out := render(t, tmpl, names, d)
	if strings.Contains(out, "step-N") || strings.Contains(out, "step-0") {
		t.Error("builder without a step renders a step notes path")
	}
	if !strings.Contains(out, "the notes file your brief names") {
		t.Error("builder without a step lacks the brief-named notes file")
	}

	d.Step = 3
	if out := render(t, tmpl, names, d); !strings.Contains(out, "`/code/tasks/fix-foo/notes/step-3-impl.md`") {
		t.Error("builder notes path isn't absolute under the task folder")
	}
}

// Design §11.1, minus facts/ (step 6).
func TestFileSet(t *testing.T) {
	want := []string{
		"harness/claude-code/builder.md", "harness/claude-code/coordinator.md", "harness/claude-code/explorer.md",
		"playbooks/coordinated/10-coordinate.md", "playbooks/coordinated/20-review-loop.md",
		"playbooks/coordinated/30-parallelism.md", "playbooks/coordinated/40-deliver.md",
		"roles/builder/10-role.md", "roles/builder/20-brief-rules.md", "roles/builder/30-handoff.md",
		"roles/coordinator/10-locate.md", "roles/coordinator/20-resume.md", "roles/coordinator/30-sources.md",
		"roles/coordinator/40-task-doc.md", "roles/coordinator/50-design.md", "roles/coordinator/60-approval.md",
		"roles/explorer/10-role.md", "roles/explorer/20-report.md",
		"roles/reviewer/10-role.md", "roles/reviewer/20-scope.md", "roles/reviewer/30-read-only.md", "roles/reviewer/40-format.md",
		"shared/file-protocol.md", "shared/gates.md", "shared/principles.md",
	}
	_, got := parseAll(t)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("prompt files:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestTrackerTextDependsOnKind(t *testing.T) {
	tmpl, names := parseAll(t)
	none := render(t, tmpl, names, sampleData("coordinator", true, "none"))
	linear := render(t, tmpl, names, sampleData("coordinator", true, "linear"))
	if strings.Contains(none, "Linear") {
		t.Error("tracker none mentions Linear")
	}
	if !strings.Contains(linear, "Linear") || !strings.Contains(linear, "Offer to create an issue") {
		t.Error("tracker linear lacks Linear instructions")
	}
}

// Design §11.4: only harness sections may name harness tools.
var toolNames = regexp.MustCompile(`\b(Agent tool|SendMessage|Bash|AskUserQuestion|TodoWrite|WebFetch|Grep|Glob|Claude Code|run_in_background)\b|(^|[^\w/])/(clear|compact|new-task)\b`)

func TestNoToolNamesOutsideHarness(t *testing.T) {
	for _, bad := range []string{"use the Agent tool", "suggest `/clear`", "run /new-task", "call SendMessage."} {
		if !toolNames.MatchString(bad) {
			t.Fatalf("toolNames misses %q", bad)
		}
	}
	for _, n := range func() []string { _, n := parseAll(t); return n }() {
		if strings.HasPrefix(n, "harness/") {
			continue
		}
		b, _ := fs.ReadFile(FS, n)
		if m := toolNames.FindString(string(b)); m != "" {
			t.Errorf("%s names harness tool %q; move it to harness/", n, m)
		}
	}
}

// Design §11.4 caps the rendered coordinator prompt at about 600 lines. Facts
// (step 6) still need room, so the sections get 500.
func TestCoordinatorLength(t *testing.T) {
	tmpl, names := parseAll(t)
	out := render(t, tmpl, names, sampleData("coordinator", true, "linear"))
	if n := strings.Count(out, "\n"); n > 500 {
		t.Errorf("coordinator sections render to %d lines, want <= 500", n)
	}
}
