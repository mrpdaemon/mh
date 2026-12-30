package github

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Hooks must stay fast and work offline, so nothing they use may look up PRs. The
// status package does, and internal/task gets its lookups from its callers.
func TestHooksCannotLookUp(t *testing.T) {
	const module = "github.com/mrpdaemon/mh/"
	seen := map[string]bool{}
	var visit func(pkg string, via []string)
	visit = func(pkg string, via []string) {
		via = append(via, pkg)
		if pkg == "internal/github" || pkg == "internal/status" {
			t.Errorf("import of %s: %s", pkg, strings.Join(via, " -> "))
			return
		}
		if seen[pkg] {
			return
		}
		seen[pkg] = true
		files, err := filepath.Glob(filepath.Join("..", "..", filepath.FromSlash(pkg), "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no files in %s: %v", pkg, err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range f.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if dep, ok := strings.CutPrefix(path, module); ok {
					visit(dep, via)
				}
			}
		}
	}
	visit("internal/hook", nil)
	visit("internal/task", nil)
}
