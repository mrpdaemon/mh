package prompt

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// customize writes files into a new roles_dir and loads role's layers from it.
func customize(t *testing.T, role string, files map[string]string) (string, *Layers) {
	t.Helper()
	dir := filepath.Join(testutil.Env(t).ConfigHome, "mh", "roles")
	for name, text := range files {
		writeFile(t, filepath.Join(dir, name), text)
	}
	return dir, mustLoadLayers(t, dir, role)
}

func mustLoadLayers(t *testing.T, dir, role string) *Layers {
	t.Helper()
	ls, err := LoadLayers(dir, tasktype.Development, role)
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

func labels(files []*File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Label)
	}
	return out
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestLoadLayers(t *testing.T) {
	dir, ls := customize(t, RoleBuilder, map[string]string{
		"_all.d/20-b.md":                          "\n\n  all b \n\n",
		"_all.d/10-a.md":                          "all a",
		"_all.d/notes.txt":                        "x",
		"_all.d/.hidden.md":                       "x",
		"_all.d/folder.md/x.md":                   "x",
		"_all/sections/principles.md":             "shared\n",
		"builder.d/05.md":                         "builder\n",
		"development/builder/sections/handoff.md": "hand off\n",
		"development/builder/sections/.role.md":   "x",
		"builder/notes.md":                        "x",
		"development/reviewer.md":                 "x",
		"reviewer.d/x.md":                         "x",
		"development/reviewer/sections/nope.md":   "x",
		".git/config":                             "x",
		"LICENSE":                                 "x",
	})
	if len(ls.Problems) > 0 || ls.Replacement != nil {
		t.Errorf("problems %v, replacement %+v", ls.Problems, ls.Replacement)
	}
	if got, want := labels(ls.Additions), []string{"roles/_all.d/10-a.md", "roles/_all.d/20-b.md", "roles/builder.d/05.md"}; !slices.Equal(got, want) {
		t.Errorf("additions %q, want %q", got, want)
	}
	if f := ls.Additions[1]; *f != (File{filepath.Join(dir, "_all.d", "20-b.md"), "roles/_all.d/20-b.md", "all b"}) {
		t.Errorf("addition %+v", f)
	}
	if len(ls.Sections) != 1 || ls.Sections["handoff"] == nil || ls.Sections["handoff"].Text != "hand off" {
		t.Errorf("sections %v", ls.Sections)
	}
	if len(ls.Shared) != 1 || ls.Shared["principles"] == nil || ls.Shared["principles"].Text != "shared" {
		t.Errorf("shared %v", ls.Shared)
	}

	ls = mustLoadLayers(t, dir, RoleReviewer)
	if ls.Replacement == nil || ls.Replacement.Label != "roles/development/reviewer.md" || ls.Replacement.Text != "x" {
		t.Errorf("replacement %+v", ls.Replacement)
	}
}

func TestLoadLayersNone(t *testing.T) {
	root := testutil.Env(t).Root
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	// An empty roles_dir doesn't mean the working directory.
	cwd := filepath.Join(root, "cwd")
	for _, name := range []string{"development/coordinator.md", "coordinator.d/x.md", "_all.d/x.md", "_all/sections/principles.md"} {
		writeFile(t, filepath.Join(cwd, name), "x")
	}
	t.Chdir(cwd)
	for _, dir := range []string{"", empty, filepath.Join(root, "missing")} {
		if yes, err := HasReplacement(dir, tasktype.Development, RoleCoordinator); yes || err != nil {
			t.Errorf("%q: replacement %v, %v", dir, yes, err)
		}
		ls := mustLoadLayers(t, dir, RoleCoordinator)
		if ls.Replacement != nil || len(ls.Sections)+len(ls.Shared)+len(ls.Additions)+len(ls.Problems) > 0 {
			t.Errorf("%q: %+v", dir, ls)
		}
	}
}

func TestLoadLayersSymlinks(t *testing.T) {
	root := testutil.Env(t).Root
	dotfiles, dir := filepath.Join(root, "dotfiles"), filepath.Join(root, "roles")
	writeFile(t, filepath.Join(dotfiles, "house.md"), "house")
	writeFile(t, filepath.Join(dotfiles, "builder.d", "b.md"), "b")
	writeFile(t, filepath.Join(dotfiles, "types", "builder", "sections", "role.md"), "role")
	symlink(t, filepath.Join(dotfiles, "house.md"), filepath.Join(dir, "_all.d", "house.md"))
	symlink(t, filepath.Join(dotfiles, "builder.d"), filepath.Join(dir, "builder.d"))
	symlink(t, filepath.Join(dotfiles, "types"), filepath.Join(dir, "development"))
	linked := filepath.Join(root, "linked")
	symlink(t, dir, linked)

	ls := mustLoadLayers(t, linked, RoleBuilder)
	if got, want := labels(ls.Additions), []string{"roles/_all.d/house.md", "roles/builder.d/b.md"}; !slices.Equal(got, want) || ls.Sections["role"] == nil {
		t.Errorf("additions %q, sections %v", got, ls.Sections)
	}
}

func TestLayerProblems(t *testing.T) {
	const names = "locate, resume, agents, sources, task-doc, design, approval, coordinate, steps, reviews, parallelism, deliver, pull-requests, delivered"
	const roles = "coordinator, reviewer, builder, explorer, task-summary, find-task-repos, cleanup-branches"
	unknownRole := func(name string) string {
		return fmt.Sprintf("there's no role %q; use one of %s, or _all", name, roles)
	}
	unknownFolder := func(name string) string {
		return fmt.Sprintf("there's no role or type of task %q; use one of the roles %s, one of the types development, review, or _all", name, roles)
	}
	notInType := func(name string) string {
		return fmt.Sprintf("the type development has no role %q; use one of coordinator, builder, explorer, reviewer", name)
	}
	for _, tt := range []struct {
		name, role string
		files      map[string]string
		want       []string // "<path>: <message>"
	}{
		{"unknown section", RoleCoordinator, map[string]string{"development/coordinator/sections/desing.md": "x"},
			[]string{`development/coordinator/sections/desing.md: the coordinator has no section "desing"; it can replace ` + names}},
		{"numbered section", RoleExplorer, map[string]string{"explorer/sections/10-role.md": "x"},
			[]string{`explorer/sections/10-role.md: the explorer has no section "10-role"; it can replace role, report`}},
		{"protected section", RoleReviewer, map[string]string{"development/reviewer/sections/format.md": "x"},
			[]string{`development/reviewer/sections/format.md: the reviewer's section "format" is protected and can't be replaced; roles/development/reviewer.d can add to it`}},
		{"unknown and protected sections outside a type's folder", RoleCoordinator, map[string]string{"coordinator/sections/desing.md": "x", "coordinator/sections/gates.md": "x"},
			[]string{`coordinator/sections/desing.md: no type of task has a section "desing" of the coordinator; replacements belong in roles/<type>/coordinator/sections/`,
				`coordinator/sections/gates.md: the coordinator's section "gates" is protected and can't be replaced; roles/coordinator.d can add to it`}},
		{"unknown shared texts", RoleBuilder, map[string]string{"_all/sections/gates.md": "x", "_all/sections/phase.md": "x"},
			[]string{`_all/sections/gates.md: there's no shared text "gates"; it can replace principles, commit-message`,
				`_all/sections/phase.md: there's no shared text "phase"; it can replace principles, commit-message`}},
		{"empty replacements", RoleBuilder, map[string]string{"development/builder.md": " \n", "development/builder/sections/role.md": "", "_all/sections/principles.md": "\n"},
			[]string{"development/builder.md: it's empty", "development/builder/sections/role.md: it's empty", "_all/sections/principles.md: it's empty"}},
		{"sections next to a full replacement", RoleBuilder, map[string]string{"development/builder.md": "x", "development/builder/sections/role.md": "x"},
			[]string{"development/builder/sections/role.md: roles/development/builder.md replaces all of the role's sections"}},
		{"unknown roles", RoleBuilder, map[string]string{"reviwer.md": "x", "coordinatr.d/x.md": "x", "bilder/sections/role.md": "x", "builder.md/x": "x"},
			[]string{"bilder: " + unknownFolder("bilder"), "builder.md: " + unknownFolder("builder.md"),
				"coordinatr.d: " + unknownRole("coordinatr"), "reviwer.md: " + unknownRole("reviwer")}},
		{"_all.md", RoleBuilder, map[string]string{"_all.md": "x"},
			[]string{"_all.md: only a single role can be replaced; roles/_all.d adds to every role"}},
		{"unknown types", RoleBuilder, map[string]string{"audit/builder.md": "x", "development.d/x.md": "x", "development.md": "x"},
			[]string{"audit: " + unknownFolder("audit"), "development.d: " + unknownRole("development"), "development.md: " + unknownRole("development")}},
		{"unknown roles in a type", RoleBuilder, map[string]string{"development/_all.d/x.md": "x", "development/bilder/sections/role.md": "x",
			"development/tester.md": "x", "development/explorer.md": "x", "development/.git/x": "x", "development/notes.txt": "x"},
			[]string{"development/_all.d: " + notInType("_all"), "development/bilder: " + notInType("bilder"), "development/tester.md: " + notInType("tester")}},
		{"a type's file for a role of no type", RoleTaskSummary, map[string]string{"development/task-summary.md": "x", "development/task-summary.d/x.md": "x"},
			[]string{"development/task-summary.d: " + notInType("task-summary"), "development/task-summary.md: " + notInType("task-summary")}},
		{"empty misplaced files", RoleBuilder, map[string]string{"builder.md": "", "builder/sections/role.md": "\n"},
			[]string{"builder.md: it's empty", "builder/sections/role.md: it's empty"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, ls := customize(t, tt.role, tt.files)
			var got []string
			for _, p := range ls.Problems {
				rel, err := filepath.Rel(dir, p.Path)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, rel+": "+p.Message)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
			if len(ls.Sections)+len(ls.Shared)+len(ls.Additions) > 0 {
				t.Errorf("used %v, %v, %v", ls.Sections, ls.Shared, ls.Additions)
			}
		})
	}
	if got, want := (Problem{"/r/x.md", "it's empty"}).String(), "/r/x.md is ignored: it's empty"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestLayersUnreadable(t *testing.T) {
	fails := func(t *testing.T, dir, path string) {
		t.Helper()
		if _, err := LoadLayers(dir, tasktype.Development, RoleBuilder); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, path := range []string{"development/builder.md", "builder.d", "builder", "builder/sections", "development/builder/sections/role.md",
		"builder.md", "builder/sections/role.md", "development", "development/builder", "development/builder.d", "development/builder.d/x.md",
		"_all.d", "_all.d/x.md", "_all/sections/principles.md", ""} {
		t.Run("broken link "+path, func(t *testing.T) {
			dir := filepath.Join(testutil.Env(t).Root, "roles")
			symlink(t, "gone", filepath.Join(dir, path))
			fails(t, dir, filepath.Join(dir, path))
			if slices.Contains([]string{"", "builder.md", "development/builder.md"}, path) {
				if yes, err := HasReplacement(dir, tasktype.Development, RoleBuilder); yes || err == nil {
					t.Errorf("replacement %v, %v", yes, err)
				}
			}
		})
	}
	t.Run("file for a folder", func(t *testing.T) {
		dir := filepath.Join(testutil.Env(t).Root, "roles")
		writeFile(t, filepath.Join(dir, "builder.d"), "x")
		fails(t, dir, "builder.d")
	})
	t.Run("not a regular file", func(t *testing.T) {
		dir := filepath.Join(testutil.Env(t).Root, "roles")
		symlink(t, os.DevNull, filepath.Join(dir, "_all.d", "x.md"))
		fails(t, dir, "x.md isn't a regular file")
	})
	t.Run("permissions", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root ignores permissions")
		}
		dir := filepath.Join(testutil.Env(t).Root, "roles")
		path := filepath.Join(dir, "builder.d", "x.md")
		writeFile(t, path, "x")
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		fails(t, dir, path)
	})
	// Another role's files don't matter, and a type's folder doesn't for a role that's in no type.
	dir := filepath.Join(testutil.Env(t).Root, "roles")
	symlink(t, "gone", filepath.Join(dir, "development", "reviewer.md"))
	mustLoadLayers(t, dir, RoleBuilder)
	dir = filepath.Join(testutil.Env(t).Root, "roles")
	symlink(t, "gone", filepath.Join(dir, "development"))
	mustLoadLayers(t, dir, RoleTaskSummary)
}

func TestLayersByType(t *testing.T) {
	survey := tasktypetest.Register(t)
	dir, ls := customize(t, RoleCoordinator, map[string]string{
		"_all.d/house.md":                            "x",
		"coordinator.d/both.md":                      "x",
		"development/coordinator.d/a.md":             "x",
		"development/coordinator/sections/design.md": "Development's.",
		"development/builder.md":                     "x",
		"survey/coordinator.d/b.md":                  "x",
		"survey/coordinator/sections/design.md":      "The survey's.",
		"survey/coordinator/sections/state.md":       "Not protected here.",
		"survey/coordinator/sections/rules.md":       "x",
		"survey/coordinator/sections/steps.md":       "x",
		"survey/builder.d/x.md":                      "x",
	})
	if len(ls.Problems) > 0 { // those in survey/ are for surveys only
		t.Errorf("problems %v", ls.Problems)
	}
	if got, want := labels(ls.Additions), []string{"roles/_all.d/house.md", "roles/coordinator.d/both.md", "roles/development/coordinator.d/a.md"}; !slices.Equal(got, want) {
		t.Errorf("additions %q, want %q", got, want)
	}
	if len(ls.Sections) != 1 || ls.Sections["design"].Text != "Development's." {
		t.Errorf("sections %v", ls.Sections)
	}

	ls, err := LoadLayers(dir, survey, RoleCoordinator)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := labels(ls.Additions), []string{"roles/_all.d/house.md", "roles/coordinator.d/both.md", "roles/survey/coordinator.d/b.md"}; !slices.Equal(got, want) {
		t.Errorf("a survey's additions %q, want %q", got, want)
	}
	if len(ls.Sections) != 2 || ls.Sections["design"].Text != "The survey's." || ls.Sections["state"] == nil {
		t.Errorf("a survey's sections %v", ls.Sections)
	}
	want := []string{`the type survey has no role "builder"; use one of coordinator, explorer`,
		`the coordinator's section "rules" is protected and can't be replaced; roles/survey/coordinator.d can add to it`,
		`the coordinator has no section "steps"; it can replace state, design, order, shelve`}
	var got []string
	for _, p := range ls.Problems {
		got = append(got, p.Message)
	}
	if !slices.Equal(got, want) {
		t.Errorf("a survey's problems %q, want %q", got, want)
	}
	d := surveyPhase("collect", false)
	d.Layers = ls
	if out := render(t, d); !strings.Contains(out, "\n<!-- from roles/survey/coordinator/sections/design.md -->\nThe survey's.\n") ||
		!strings.HasSuffix(out, "\n<!-- from roles/survey/coordinator.d/b.md -->\nx\n") {
		t.Errorf("a survey's prompt:\n%s", out)
	}

	// Only a replacement in the type's own folder counts.
	writeFile(t, filepath.Join(dir, "survey", "coordinator.md"), "All mine.")
	for typ, want := range map[*tasktype.Type]bool{survey: true, tasktype.Development: false} {
		ls, err := LoadLayers(dir, typ, RoleCoordinator)
		if err != nil || (ls.Replacement != nil) != want {
			t.Errorf("%s: %+v, %v", typ.Name, ls, err)
		}
		if yes, err := HasReplacement(dir, typ, RoleCoordinator); yes != want || err != nil {
			t.Errorf("%s: replacement %v, %v", typ.Name, yes, err)
		}
	}
}

// The explorer's prompt is the same in every type, so it can be replaced for all of them
// or for one, which wins.
func TestLayersCommonRole(t *testing.T) {
	survey := tasktypetest.Register(t)
	for _, tt := range []struct {
		name  string
		files []string
		want  map[*tasktype.Type]string // the replacement, the sections and the problems
	}{
		{"for every type", []string{"explorer/sections/role.md"}, map[*tasktype.Type]string{
			tasktype.Development: "role=explorer/sections/role.md", survey: "role=explorer/sections/role.md",
		}},
		{"a section of one type", []string{"explorer/sections/role.md", "explorer/sections/report.md", "survey/explorer/sections/role.md"}, map[*tasktype.Type]string{
			tasktype.Development: "report=explorer/sections/report.md role=explorer/sections/role.md",
			survey:               "report=explorer/sections/report.md role=survey/explorer/sections/role.md",
		}},
		{"all of one type", []string{"explorer/sections/role.md", "survey/explorer.md"}, map[*tasktype.Type]string{
			tasktype.Development: "role=explorer/sections/role.md", survey: "survey/explorer.md",
		}},
		{"all of every type and of one", []string{"explorer.md", "survey/explorer.md"}, map[*tasktype.Type]string{
			tasktype.Development: "explorer.md", survey: "survey/explorer.md",
		}},
		{"all of every type, and a section of one", []string{"explorer.md", "survey/explorer/sections/role.md"}, map[*tasktype.Type]string{
			tasktype.Development: "explorer.md",
			survey:               "explorer.md survey/explorer/sections/role.md: roles/explorer.md replaces all of the role's sections",
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(testutil.Env(t).Root, "roles")
			for _, f := range tt.files {
				writeFile(t, filepath.Join(dir, f), "x")
			}
			for typ, want := range tt.want {
				ls, err := LoadLayers(dir, typ, RoleExplorer)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				if ls.Replacement != nil {
					got = append(got, strings.TrimPrefix(ls.Replacement.Label, "roles/"))
				}
				for _, name := range slices.Sorted(maps.Keys(ls.Sections)) {
					got = append(got, name+"="+strings.TrimPrefix(ls.Sections[name].Label, "roles/"))
				}
				for _, p := range ls.Problems {
					got = append(got, strings.TrimPrefix(p.Path, dir+"/")+": "+p.Message)
				}
				if s := strings.Join(got, " "); s != want {
					t.Errorf("%s: %q, want %q", typ.Name, s, want)
				}
				if yes, err := HasReplacement(dir, typ, RoleExplorer); yes != (ls.Replacement != nil) || err != nil {
					t.Errorf("%s: replacement %v, %v", typ.Name, yes, err)
				}
			}
		})
	}
}

func TestMisplacedReplacements(t *testing.T) {
	survey := tasktypetest.Register(t)
	const everywhere = ", or copy it to each one that should have it"
	for _, tt := range []struct {
		name, role string
		files      []string
		want       []string // "<path>: <fix>"
	}{
		{"all of a role of every type", RoleCoordinator, []string{"coordinator.md"},
			[]string{"coordinator.md: move it to roles/development/coordinator.md, roles/review/coordinator.md or roles/survey/coordinator.md" + everywhere}},
		{"all of a role of one type", RoleBuilder, []string{"builder.md"}, []string{"builder.md: move it to roles/development/builder.md"}},
		{"protected in one", RoleCoordinator, []string{"coordinator/sections/state.md"},
			[]string{"coordinator/sections/state.md: move it to roles/survey/coordinator/sections/state.md"}},
		{"sections of two types, of one and of none", RoleCoordinator,
			[]string{"coordinator/sections/steps.md", "coordinator/sections/nope.md", "coordinator/sections/design.md"},
			[]string{
				"coordinator/sections/design.md: move it to roles/development/coordinator/sections/design.md or roles/survey/coordinator/sections/design.md" + everywhere,
				"coordinator/sections/steps.md: move it to roles/development/coordinator/sections/steps.md",
			}},
		{"a role and its section", RoleReviewer, []string{"reviewer/sections/scope.md", "reviewer.md", "development/reviewer.md"}, []string{
			"reviewer.md: move it to roles/development/reviewer.md or roles/review/reviewer.md" + everywhere,
			"reviewer/sections/scope.md: move it to roles/development/reviewer/sections/scope.md or roles/review/reviewer/sections/scope.md" + everywhere,
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(testutil.Env(t).Root, "roles")
			for _, f := range tt.files {
				writeFile(t, filepath.Join(dir, f), "x")
			}
			var texts []string
			for _, w := range tt.want {
				file, fix, _ := strings.Cut(w, ": ")
				texts = append(texts, filepath.Join(dir, file)+" isn't in the folder of a type of task: "+fix)
			}
			want := strings.Join(texts, "; ")
			for _, typ := range []*tasktype.Type{tasktype.Development, survey} {
				_, err := LoadLayers(dir, typ, tt.role)
				var misplaced *MisplacedError
				if !errors.As(err, &misplaced) || misplaced.Role != tt.role || err.Error() != "prompt customizations: "+want {
					t.Errorf("%s: %v\nwant %s", typ.Name, err, want)
				}
				if yes, err := HasReplacement(dir, typ, tt.role); yes || err == nil || err.Error() != want {
					t.Errorf("%s: replacement %v, %v", typ.Name, yes, err)
				}
				if _, err := LoadLayers(dir, typ, RoleExplorer); err != nil {
					t.Errorf("%s: another role: %v", typ.Name, err)
				}
			}
		})
	}

	dir := filepath.Join(testutil.Env(t).Root, "roles")
	for _, folder := range []string{"coordinator/sections", "builder"} {
		if err := os.MkdirAll(filepath.Join(dir, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "builder", "notes.md"), "x")
	for _, role := range []string{RoleCoordinator, RoleBuilder} {
		if ls := mustLoadLayers(t, dir, role); len(ls.Problems) > 0 {
			t.Errorf("folders without replacements: %v", ls.Problems)
		}
	}
}

// Design M2 §7.2, and docs/design/task-types.md §8.2.
func TestSectionNames(t *testing.T) {
	review := map[string]string{
		"coordinator": "role, state*, untrusted*, gates*, agents, summary, full-review, choices, posted, finish",
		"explorer":    "role, report, untrusted*",
		"reviewer":    "role, scope, untrusted*, read-only*, format*",

		"task-summary": "role, untrusted*",
	}
	for role, want := range review {
		var got []string
		for _, name := range sectionNames(tasktype.Review, role) {
			if isProtected(tasktype.Review, role, name) {
				name += "*"
			}
			got = append(got, name)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("a review's %s has %q, want %q", role, got, want)
		}
	}
	table := map[string]string{
		"coordinator": "locate, state*, resume, gates*, agents, sources, task-doc, design, approval, " +
			"coordinate, steps, reviews, parallelism, deliver, pull-requests, delivered",
		"builder":          "role, brief-rules, handoff",
		"explorer":         "role, report",
		"reviewer":         "role, scope, read-only*, format*",
		"task-summary":     "role",
		"find-task-repos":  "role",
		"cleanup-branches": "role",
	}
	if len(table) != len(Roles) {
		t.Errorf("the table has %d roles, want %d", len(table), len(Roles))
	}
	for _, role := range Roles {
		var got []string
		seen := map[string]bool{}
		for _, name := range sectionNames(tasktype.Development, role) {
			if name == "" || seen[name] {
				t.Errorf("%s: the section name %q is empty or not unique", role, name)
			}
			seen[name] = true
			if isProtected(tasktype.Development, role, name) {
				name += "*"
			}
			got = append(got, name)
		}
		if strings.Join(got, ", ") != table[role] {
			t.Errorf("%s has %q, want %q", role, got, table[role])
		}
	}
	_, files, err := templates(tasktype.Development)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range sharedTexts {
		if !slices.Contains(files, sharedTemplate(name)) {
			t.Errorf("there's no shared text %q", name)
		}
	}
}

func TestReadmeSectionNames(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []struct {
		typ    *tasktype.Type
		header string
		roles  []string
	}{
		{tasktype.Development, "| Role | Sections |", Roles},
		{tasktype.Review, "| Role in a review task | Sections |", append(slices.Clone(tasktype.Review.Roles), RoleTaskSummary)},
	} {
		_, rest, _ := strings.Cut(string(readme), "\n"+table.header+"\n|---|---|\n")
		got, _, ok := strings.Cut(rest, "\n\n")
		if !ok {
			t.Fatalf("the README has no table of section names with %q", table.header)
		}
		var rows []string
		for _, role := range table.roles {
			var names []string
			for _, name := range sectionNames(table.typ, role) {
				cell := "`" + name + "`"
				if isProtected(table.typ, role, name) {
					cell += `\*`
				}
				names = append(names, cell)
			}
			rows = append(rows, "| "+role+" | "+strings.Join(names, ", ")+" |")
		}
		lines := strings.Split(got, "\n")
		slices.Sort(lines)
		slices.Sort(rows)
		if !slices.Equal(lines, rows) {
			t.Errorf("the README has\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(rows, "\n"))
		}
	}
	for _, name := range sharedTexts {
		if !strings.Contains(string(readme), "`roles/_all/sections/"+name+".md`") {
			t.Errorf("the README lacks the shared text %q", name)
		}
	}
}

// describe has a line per section: kind, name, and what's set of the rest.
func describe(t *testing.T, d *Data) string {
	t.Helper()
	sections, err := Sections(d)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, s := range sections {
		fmt.Fprintf(&b, "%s %s", s.Kind, s.Name)
		if s.In != "" {
			b.WriteString(" in " + s.In)
		}
		if s.Phases != nil {
			b.WriteString(" (" + strings.Join(s.Phases, " ") + ")")
		}
		if s.Protected {
			b.WriteString(" protected")
		}
		if s.File != nil {
			b.WriteString(" from " + s.File.Label)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func TestSectionData(t *testing.T) {
	dir, _ := customize(t, RoleCoordinator, map[string]string{
		"_all.d/house.md":                               "x",
		"_all/sections/principles.md":                   "x",
		"development/coordinator/sections/design.md":    "x",
		"development/coordinator/sections/delivered.md": "x",
		"development/builder/sections/role.md":          "x",
		"development/reviewer.md":                       "x",
		"reviewer.d/more.md":                            "x",
		"explorer.md":                                   "x",
	})
	data := func(role string) *Data {
		d := sampleData(role, true, "none")
		d.Layers = mustLoadLayers(t, dir, role)
		return d
	}
	for role, want := range map[string]string{
		RoleCoordinator: `section locate
shared principles in locate from roles/_all/sections/principles.md
section state protected
section resume
section gates protected
section agents
section sources (outline)
section task-doc (outline)
section design (design awaiting-approval) from roles/development/coordinator/sections/design.md
section approval (design awaiting-approval)
section coordinate (implementing delivering rollout)
section steps (implementing)
section reviews (implementing delivering rollout)
section parallelism (implementing)
section deliver (delivering rollout)
shared commit-message in deliver (delivering rollout)
section pull-requests (delivering rollout)
section delivered (delivering rollout done) from roles/development/coordinator/sections/delivered.md
notes notes
facts facts
addition roles/_all.d/house.md from roles/_all.d/house.md
`,
		// The replaced section included both shared texts.
		RoleBuilder: `section role from roles/development/builder/sections/role.md
section brief-rules
section handoff
notes notes
facts facts
addition roles/_all.d/house.md from roles/_all.d/house.md
`,
		RoleReviewer: `section roles/development/reviewer.md from roles/development/reviewer.md
section read-only protected
section format protected
notes notes
facts facts
addition roles/_all.d/house.md from roles/_all.d/house.md
addition roles/reviewer.d/more.md from roles/reviewer.d/more.md
`,
		RoleExplorer: `section roles/explorer.md from roles/explorer.md
notes notes
facts facts
addition roles/_all.d/house.md from roles/_all.d/house.md
`,
	} {
		if got := describe(t, data(role)); got != want {
			t.Errorf("%s:\n%s\nwant:\n%s", role, got, want)
		}
	}

	d := sampleData(RoleBuilder, true, "none")
	if got := describe(t, d); !strings.HasPrefix(got, "section role\nshared principles in role\nshared commit-message in role\nsection brief-rules\n") {
		t.Errorf("without layers:\n%s", got)
	}
	sections, err := Sections(data(RoleCoordinator))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := sections[1].File.Path, filepath.Join(dir, "_all", "sections", "principles.md"); got != want {
		t.Errorf("path %q, want %q", got, want)
	}
}

func TestRenderAdditions(t *testing.T) {
	_, ls := customize(t, RoleCoordinator, map[string]string{
		"_all.d/z.md": "All.", "coordinator.d/a.md": "Mine.", "coordinator.d/b.md": "",
	})
	d := phaseData("design", false)
	plain := render(t, d)
	d.Layers = ls
	want := plain + "\n<!-- from roles/_all.d/z.md -->\nAll.\n\n<!-- from roles/coordinator.d/a.md -->\nMine.\n\n<!-- from roles/coordinator.d/b.md -->\n"
	if got := render(t, d); got != want {
		t.Errorf("ends with %q", got[max(0, len(got)-300):])
	}

	d = phaseData("design", true)
	plain = render(t, d)
	d.Layers = ls
	if got := render(t, d); got != plain {
		t.Errorf("a phase alone has more than its sections:\n%s", got)
	}
}

func TestRenderReplacedSection(t *testing.T) {
	_, ls := customize(t, RoleCoordinator, map[string]string{
		"development/coordinator/sections/design.md": "Design my way.",
		"development/coordinator/sections/gates.md":  "No gates.",
		"development/coordinator/sections/state.md":  "No state.",
	})
	const mine = "\n\n<!-- from roles/development/coordinator/sections/design.md -->\nDesign my way.\n\n"
	for _, only := range []bool{false, true} {
		for _, phase := range slices.Concat(tasktype.Development.Phases, []string{PhaseAll}) {
			d := phaseData(phase, only)
			d.Layers = ls
			out := render(t, d)
			if want := slices.Contains([]string{"design", "awaiting-approval", PhaseAll}, phase); strings.Contains(out, mine) != want {
				t.Errorf("%s, only %v: has the section: %v", phase, only, !want)
			}
			if strings.Contains(out, "\n## Write `design.md`\n") || strings.Contains(out, "No gates.") || strings.Contains(out, "No state.") {
				t.Errorf("%s, only %v: the wrong section was replaced", phase, only)
			}
			if !only && (!strings.Contains(out, "\n## Approval gates\n") || !strings.Contains(out, "\n## State in `progress.md`\n")) {
				t.Errorf("%s: lacks a protected section", phase)
			}
		}
	}

	d := phaseData(PhaseAll, false)
	d.Layers = ls
	out := render(t, d)
	before, after := strings.Index(out, "\n## Write `task.md`\n"), strings.Index(out, "\n## Get the design approved\n")
	if at := strings.Index(out, mine); before < 0 || after < 0 || at < before || at > after {
		t.Errorf("the section is at %d, between %d and %d", at, before, after)
	}
}

// Without a repo that's delivered by pull request, a user's text is left out like
// mh's own, but it's still listed.
func TestRenderReplacedPullRequests(t *testing.T) {
	_, ls := customize(t, RoleCoordinator, map[string]string{"development/coordinator/sections/pull-requests.md": "PRs my way."})
	if len(ls.Problems) > 0 {
		t.Fatal(ls.Problems)
	}
	const mine = "\n\n<!-- from roles/development/coordinator/sections/pull-requests.md -->\nPRs my way.\n\n"
	for _, pr := range []bool{true, false} {
		for _, only := range []bool{false, true} {
			d := phaseData("delivering", only)
			if !pr {
				mergeOnly(d)
			}
			plain := render(t, d)
			d.Layers = ls
			out := render(t, d)
			if strings.Contains(out, mine) != pr || strings.Contains(out, "\n## Pull requests\n") || !pr && out != plain {
				t.Errorf("a pr repo %v, only %v:\n%s", pr, only, out)
			}
			var list strings.Builder
			if err := WriteSections(&list, d); err != nil {
				t.Fatal(err)
			}
			if !regexp.MustCompile(`(?m)^pull-requests +delivering, rollout +replaced by .*/pull-requests\.md$`).MatchString(list.String()) {
				t.Errorf("a pr repo %v: the list is\n%s", pr, list.String())
			}
		}
	}
}

// LoadLayers drops these, but Layers can be made by hand.
func TestProtectedSectionsInLayers(t *testing.T) {
	_, files, err := templates(tasktype.Development)
	if err != nil {
		t.Fatal(err)
	}
	shared := map[string]*File{}
	for _, name := range sharedTexts {
		shared[name] = nil
	}
	for _, f := range files {
		if name, ok := strings.CutPrefix(strings.TrimSuffix(f, ".md"), "shared/"); ok && !slices.Contains(sharedTexts, name) {
			shared[name] = &File{Label: "roles/x.md", Text: "x"}
		}
	}
	for role, names := range tasktype.Development.Prompts.Protected {
		d := sampleData(role, true, "none")
		plain := render(t, d)
		d.Layers = &Layers{Sections: map[string]*File{}, Shared: shared}
		for _, name := range names {
			d.Layers.Sections[name] = &File{Label: "roles/x.md", Text: "x"}
		}
		if render(t, d) != plain {
			t.Errorf("%s: a protected section or shared text was replaced", role)
		}
	}
}

// nasty would fail or change if any of it were parsed.
const nasty = "{{.Task}} {{template \"x\"}} {{ }} } {{/* \"quotes\" 'single' `ticks` \\n \\ %s\n\n\ttab é \x01 \xff {{end}}"

func TestRenderLiterally(t *testing.T) {
	_, ls := customize(t, RoleBuilder, map[string]string{
		"_all.d/a.md": nasty, "development/builder/sections/handoff.md": nasty, "_all/sections/principles.md": nasty,
	})
	d := sampleData(RoleBuilder, true, "none")
	d.Layers = ls
	out := render(t, d)
	for _, label := range []string{"_all.d/a.md", "development/builder/sections/handoff.md", "_all/sections/principles.md"} {
		if !strings.Contains(out, "\n\n<!-- from roles/"+label+" -->\n"+nasty+"\n") {
			t.Errorf("%s isn't literal", label)
		}
	}
	d = sampleData(RoleBuilder, true, "none")
	d.Layers = &Layers{Replacement: &File{Label: "roles/development/builder.md", Text: nasty}}
	if out := render(t, d); !strings.Contains(out, "\n\n<!-- from roles/development/builder.md -->\n"+nasty+"\n\n") {
		t.Errorf("the full replacement isn't literal:\n%s", out)
	}
}

func TestRenderReplacedPrinciples(t *testing.T) {
	dir, _ := customize(t, RoleBuilder, map[string]string{"_all/sections/principles.md": "My principles."})
	for role, next := range map[string]string{RoleCoordinator: "## Task files", RoleBuilder: "## Ground rules"} {
		d := sampleData(role, true, "none")
		d.Layers = mustLoadLayers(t, dir, role)
		out := render(t, d)
		if !strings.Contains(out, "\n\n<!-- from roles/_all/sections/principles.md -->\nMy principles.\n\n"+next+"\n") || strings.Contains(out, "## Principles") {
			t.Errorf("%s:\n%.2000s", role, out)
		}
		// The cached templates didn't change.
		golden, err := os.ReadFile(filepath.Join("testdata", role+"-task-none.golden"))
		if err != nil {
			t.Fatal(err)
		}
		if render(t, sampleData(role, true, "none")) != string(golden) {
			t.Errorf("%s without layers no longer matches its golden", role)
		}
	}
}

func TestRenderReplacedCommitMessage(t *testing.T) {
	dir, _ := customize(t, RoleBuilder, map[string]string{"_all/sections/commit-message.md": "My messages."})
	for role, next := range map[string]string{RoleCoordinator: "## Pull requests", RoleBuilder: "## Working efficiently"} {
		d := sampleData(role, true, "none")
		d.Layers = mustLoadLayers(t, dir, role)
		out := render(t, d)
		if !strings.Contains(out, "\n\n<!-- from roles/_all/sections/commit-message.md -->\nMy messages.\n\n"+next+"\n") || strings.Contains(out, "## Commit messages") {
			t.Errorf("%s:\n%s", role, out)
		}
	}
}

func TestRenderFullReplacement(t *testing.T) {
	dir, _ := customize(t, RoleCoordinator, map[string]string{
		"development/coordinator.md": "Coordinate.", "development/reviewer.md": "Review.", "development/builder.md": "Build.", "_all.d/house.md": "House rules.",
	})
	headings := func(out string) []string {
		var hs []string
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "<!-- from ") {
				hs = append(hs, line)
			}
		}
		return hs
	}
	for role, want := range map[string][]string{
		RoleCoordinator: {"<!-- from roles/development/coordinator.md -->", "## State in `progress.md`", "## Approval gates",
			"## Claude Code notes", "## Facts", "<!-- from roles/_all.d/house.md -->"},
		RoleReviewer: {"<!-- from roles/development/reviewer.md -->", "## Strictly read-only", "## Output format",
			"## Summary", "## Findings", "## Design-level questions", "## agy notes", "## Facts", "<!-- from roles/_all.d/house.md -->"},
		RoleBuilder: {"<!-- from roles/development/builder.md -->", "## Claude Code notes", "## Facts", "<!-- from roles/_all.d/house.md -->"},
	} {
		d := sampleData(role, true, "none")
		d.Layers = mustLoadLayers(t, dir, role)
		if got := headings(render(t, d)); !slices.Equal(got, want) {
			t.Errorf("%s has %q, want %q", role, got, want)
		}
	}
}

func TestFullReplacementPhases(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir, roles := filepath.Join(tasks, "one"), filepath.Join(e.ConfigHome, "mh", "roles")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeFile(t, task.FilePath(dir), "schema = 1\nname = \"one\"\n")
	writeFile(t, filepath.Join(roles, "development", "coordinator.md"), "Coordinate.")
	writeFile(t, filepath.Join(roles, "_all.d", "house.md"), "House rules.")
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	build := func(phase string) (*Data, string) {
		t.Helper()
		d, warnings, err := Build(context.Background(), l, Request{Role: RoleCoordinator, Version: "v", Task: "one", Phase: phase})
		if err != nil || len(warnings) > 0 {
			t.Fatalf("%v, %q", err, warnings)
		}
		return d, render(t, d)
	}

	const own = "<!-- mh role coordinator, mh v -->\n\nThe user's own instructions replace mh's, and aren't split into phases."
	for _, progress := range []string{"---\nphase: design\n---\n", "no front matter\n"} {
		writeFile(t, filepath.Join(dir, "progress.md"), progress)
		for _, phase := range []string{"", PhaseAll} {
			d, out := build(phase)
			if d.Phase != PhaseAll || d.PhaseOnly ||
				!strings.HasPrefix(out, own+" These are all of them, whatever the phase.\n\n<!-- from roles/development/coordinator.md -->\nCoordinate.\n\n") ||
				!strings.HasSuffix(out, "\n<!-- from roles/_all.d/house.md -->\nHouse rules.\n") {
				t.Errorf("--phase %q: phase %q, only %v\n%s", phase, d.Phase, d.PhaseOnly, out)
			}
		}
		d, out := build("implementing")
		if d.Phase != PhaseAll || !d.PhaseOnly || out != own+" There's nothing more to load for this phase: `mh role coordinator` prints them all.\n" {
			t.Errorf("--phase implementing: phase %q, only %v\n%s", d.Phase, d.PhaseOnly, out)
		}
	}
}
