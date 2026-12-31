package table_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const profile = `[roles]
profile = "main"
[profiles.main.roles]
coordinator = { harness = "claude-code" }
reviewer = { harness = "agy", model = "a-model", effort = "high" }
`

var notes = map[string]string{
	"coordinator": "leads the task and talks to you",
	"builder":     "writes the code",
	"explorer":    "reads code for the others",
	"reviewer":    "independent check, in another harness",
}

func empty(role, key string) string {
	switch {
	case role == "coordinator":
		return "default"
	case role == "explorer" && key == "effort":
		return ""
	}
	return "coordinator's"
}

func load(t *testing.T, sets ...string) *config.Loaded {
	t.Helper()
	e := testutil.Env(t)
	testutil.NoProfile(t, e)
	if err := os.MkdirAll(filepath.Dir(e.ConfigFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ConfigFile, []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := config.Load(t.Context(), config.Options{Sets: sets})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func ofProfile(source string) bool { return source == "profile main" }

func TestRoles(t *testing.T) {
	l := load(t)
	for _, tc := range []struct {
		name  string
		roles table.Roles
		width int
		want  string
	}{
		{"by default", table.Roles{}, 0, `ROLE         HARNESS      MODEL    EFFORT  RUNS AS
coordinator  claude-code  -        -       -
builder      claude-code  -        -       subagent
explorer     claude-code  -        -       subagent
reviewer     agy          a-model  high    process, auto
`},
		{"some roles", table.Roles{Names: []string{"coordinator", "reviewer"}}, 0, `ROLE         HARNESS      MODEL    EFFORT  RUNS AS
coordinator  claude-code  -        -       -
reviewer     agy          a-model  high    process, auto
`},
		{"empty cells", table.Roles{Empty: empty}, 0, `ROLE         HARNESS      MODEL          EFFORT         RUNS AS
coordinator  claude-code  default        default        -
builder      claude-code  coordinator's  coordinator's  subagent
explorer     claude-code  coordinator's  -              subagent
reviewer     agy          a-model        high           process, auto
`},
		{"notes", table.Roles{Notes: notes}, 0, `ROLE         HARNESS      MODEL    EFFORT
coordinator  claude-code  -        -       leads the task and talks to you
builder      claude-code  -        -       writes the code
explorer     claude-code  -        -       reads code for the others
reviewer     agy          a-model  high    independent check, in another harness
`},
		{"a role without a note", table.Roles{Notes: map[string]string{"builder": "writes\nthe code"}}, 0, `ROLE         HARNESS      MODEL    EFFORT
coordinator  claude-code  -        -
builder      claude-code  -        -       writes the code
explorer     claude-code  -        -
reviewer     agy          a-model  high
`},
		{"both, in 80 columns", table.Roles{Notes: notes, Empty: empty}, 80, `ROLE         HARNESS      MODEL          EFFORT
coordinator  claude-code  default        default        leads the task and talk…
builder      claude-code  coordinator's  coordinator's  writes the code
explorer     claude-code  coordinator's  -              reads code for the othe…
reviewer     agy          a-model        high           independent check, in a…
`},
	} {
		tc.roles.Loaded, tc.roles.Own = l, ofProfile
		for range 2 { // a table can be printed again
			var b strings.Builder
			tc.roles.Write(&b, tc.width)
			if b.String() != tc.want {
				t.Errorf("%s: got\n%s\nwant\n%s", tc.name, b.String(), tc.want)
			}
		}
	}
}

// The legend names no source of a column that the notes replace.
func TestRolesMarks(t *testing.T) {
	const runAs, effort = "roles.builder.run_as=subagent", "roles.reviewer.effort=low"
	none := func(string) bool { return false }
	for _, tc := range []struct {
		name   string
		sets   []string
		notes  map[string]string
		own    func(source string) bool
		marked []string
		legend string
	}{
		{"run_as", []string{runAs}, nil, ofProfile, []string{"subagent*"}, "\n* from --set\n"},
		{"run_as, with notes", []string{runAs}, notes, ofProfile, nil, ""},
		{"effort, with notes", []string{effort}, notes, ofProfile, []string{"low*"}, "\n* from --set\n"},
		{"effort, without Own", []string{effort}, nil, nil, nil, ""},
		{"two sources, with notes", []string{runAs, effort}, notes, none,
			[]string{"claude-code*", "claude-code*", "claude-code*", "agy*", "a-model*", "low*"},
			"\n* from the default profile main or --set; --verbose shows which\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roles := table.Roles{Loaded: load(t, tc.sets...), Own: tc.own, DefaultProfile: "the default profile", Notes: tc.notes}
			for range 2 {
				var b strings.Builder
				roles.Write(&b, 0)
				lines, legend, found := strings.Cut(b.String(), "\n\n")
				if found {
					legend = "\n" + legend
				}
				var marked []string
				for _, cell := range strings.Fields(lines) {
					if strings.HasSuffix(cell, "*") {
						marked = append(marked, cell)
					}
				}
				if !slices.Equal(marked, tc.marked) || legend != tc.legend {
					t.Errorf("marked %q, want %q, in\n%s", marked, tc.marked, b.String())
				}
			}
		})
	}
}
