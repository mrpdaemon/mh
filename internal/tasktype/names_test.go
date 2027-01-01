package tasktype_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
)

// developmentUses are the functions where development is the default. Anywhere else, code
// asks the task's type.
var developmentUses = []string{
	"internal/prompt/data.go TaskType", // a prompt without a task
	"internal/task/create.go New",      // task.New without a type
	"internal/task/task.go TypeOf",     // no task.toml, or one that can't be parsed
	"internal/task/task.go recordedType",
	"internal/task/task.go TaskType",
}

// otherMeanings are the places that have a type's word for something else: a file, for its
// constants and variables, or one of its functions, as in developmentUses.
var otherMeanings = map[string][]string{
	"internal/cli/agent.go newAgentFinishCmd":                {"review"},               // a flag
	"internal/cli/review.go newReviewCmd":                    {"review"},               // the command's name
	"internal/frontmatter/frontmatter.go":                    {"implementing", "done"}, // the status of a step
	"internal/frontmatter/parse.go waiting":                  {"summary"},              // a key
	"internal/gates/gates.go":                                {"review"},               // gh's command
	"internal/github/remarks.go":                             {"review"},               // what a remark is
	"internal/harness/claudecode/transcript.go notification": {"summary"},              // an XML tag
	"internal/status/attention.go NewReviews":                {"review"},
	"internal/status/prs.go prChanges":                       {"review"}, // a field
}

// TestNoNames checks that only this package knows the types by name, or what a type calls
// its phases and its own documents (docs/design/task-types.md §4.1).
func TestNoNames(t *testing.T) {
	words := map[string]bool{tasktypetest.New().Name: true}
	for _, typ := range tasktype.All() {
		words[typ.Name] = true
		for _, p := range typ.Phases {
			words[p] = true
		}
		for _, d := range typ.Documents {
			if d.UserEdits {
				words[d.Path] = true
			}
		}
	}

	const root = "../.."
	var uses []string
	files := 0
	check := func(path string) error {
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name = filepath.ToSlash(name)
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		files++
		for _, decl := range f.Decls {
			in := name
			if fn, ok := decl.(*ast.FuncDecl); ok {
				in += " " + fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					if x, ok := n.X.(*ast.Ident); ok && x.Name == "tasktype" && n.Sel.Name == "Development" {
						uses = append(uses, in)
					}
				case *ast.BasicLit:
					if s, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil && words[s] && !slices.Contains(otherMeanings[in], s) {
						t.Errorf("%s:%d: %q belongs in internal/tasktype; ask the task's type instead", name, fset.Position(n.Pos()).Line, s)
					}
				}
				return true
			})
		}
		return nil
	}
	for _, top := range []string{"cmd", "internal", "prompts"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && path == filepath.Join(root, "internal", "tasktype"):
				return fs.SkipDir
			case d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
				return nil
			}
			return check(path)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 {
		t.Errorf("only %d files were checked", files)
	}
	slices.Sort(uses)
	want := slices.Sorted(slices.Values(developmentUses))
	if got := slices.Compact(uses); !slices.Equal(got, want) {
		t.Errorf("tasktype.Development is used in\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
