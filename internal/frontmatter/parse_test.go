package frontmatter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
)

// example is design M1 §7.1's.
const example = `---
phase: implementing
approved: 2026-12-18
steps:
  - {id: 1, title: event log, worktree: mh, status: done}
  - {id: 2, title: emitters, worktree: mh-step-2, status: in-review, needs: [1]}
  - {id: 3, worktree: mh, status: todo, needs: [2]}
waiting: {kind: decision, summary: "retry policy (open decision 2)"}
next: start step 3 when step 2's review is clean
---

# Progress
`

func exampleFrontMatter() *FrontMatter {
	return &FrontMatter{
		Phase:    "implementing",
		Approved: "2026-12-18",
		Steps: []Step{
			{ID: 1, Title: "event log", Worktree: "mh", Status: StatusDone, Needs: []int{}},
			{ID: 2, Title: "emitters", Worktree: "mh-step-2", Status: StatusInReview, Needs: []int{1}},
			{ID: 3, Worktree: "mh", Status: StatusTodo, Needs: []int{2}},
		},
		Waiting: &Waiting{Kind: "decision", Summary: "retry policy (open decision 2)"},
		Next:    "start step 3 when step 2's review is clean",
	}
}

func block(body string) []byte { return []byte("---\n" + body + "\n---\nprose\n") }

func mustParse(t *testing.T, b []byte) *Result {
	t.Helper()
	r := Parse(b, tasktype.Development)
	if r.State != OK {
		t.Fatalf("state %s, errors %v", r.State, r.Errors)
	}
	return r
}

func wantProblems(t *testing.T, got []Problem, want ...Problem) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%s\nwant\n%s", format(got), format(want))
	}
}

func format(ps []Problem) string {
	var lines []string
	for _, p := range ps {
		lines = append(lines, "  "+p.String())
	}
	return strings.Join(lines, "\n")
}

func TestParseExample(t *testing.T) {
	for name, text := range map[string]string{
		"plain":           example,
		"BOM":             "\ufeff" + example,
		"CRLF":            strings.ReplaceAll(example, "\n", "\r\n"),
		"trailing spaces": strings.ReplaceAll(example, "---\n", "--- \t\n"),
		"no prose":        example[:strings.LastIndex(example, "---")+3],
	} {
		t.Run(name, func(t *testing.T) {
			r := mustParse(t, []byte(text))
			if want := exampleFrontMatter(); !reflect.DeepEqual(r.FrontMatter, want) {
				t.Errorf("got %+v\nwant %+v", r.FrontMatter, want)
			}
		})
	}
}

func TestParseValues(t *testing.T) {
	r := mustParse(t, block("phase: \"design\"\napproved: '2026-01-15'\nsteps:\n- id: 7\n  title: 2026\n  status: todo\n  worktree:\n  needs: ~\nwaiting:\nnext: null"))
	want := &FrontMatter{
		Phase:    "design",
		Approved: "2026-01-15",
		Steps:    []Step{{ID: 7, Title: "2026", Status: StatusTodo, Needs: []int{}}},
	}
	if !reflect.DeepEqual(r.FrontMatter, want) {
		t.Errorf("got %+v\nwant %+v", r.FrontMatter, want)
	}
	for _, phase := range tasktype.Development.Phases {
		mustParse(t, block("phase: "+phase+"\napproved: 2026-01-15"))
	}
	for _, phase := range []string{"outline", "design", "awaiting-approval"} {
		mustParse(t, block("phase: "+phase))
	}
}

func TestLengthLimitsCountCharacters(t *testing.T) {
	mustParse(t, block("phase: design\nsteps: [{id: 1, status: todo, title: "+strings.Repeat("é", 60)+
		"}]\nwaiting: {kind: question, summary: "+strings.Repeat("é", 200)+"}\nnext: "+strings.Repeat("é", 300)))
}

func TestStates(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       State
	}{
		{"empty", "", Missing},
		{"BOM only", "\ufeff", Missing},
		{"prose", "# Progress\n---\nphase: design\n---\n", Missing},
		{"blank line first", "\n---\nphase: design\n---\n", Missing},
		{"text after the dashes", "--- phase\n---\n", Missing},
		{"four dashes", "----\n---\n", Missing},
		{"ok", "---\nphase: design\n---\n", OK},
		{"invalid", "---\nphase: x\n---\n", Invalid},
	} {
		if r := Parse([]byte(tc.text), tasktype.Development); r.State != tc.want || (r.FrontMatter != nil) != (tc.want == OK) {
			t.Errorf("%s: %+v, want state %s", tc.name, r, tc.want)
		}
	}
}

func TestUnclosed(t *testing.T) {
	for _, text := range []string{"---", "---\n", "---\nphase: design\n", "---\nphase: design\n --- \n", "---\nphase: design\n---x"} {
		r := Parse([]byte(text), tasktype.Development)
		if r.State != Invalid || format(r.Errors) != "  progress.md front matter has no closing `---` line" {
			t.Errorf("%q: %s\n%s", text, r.State, format(r.Errors))
		}
	}
}

func TestMaxSize(t *testing.T) {
	// sized returns a block of exactly n bytes, without the final newline.
	sized := func(n int) string {
		head, tail := "---\nphase: design\n#", "\n---"
		return head + strings.Repeat("x", n-len(head)-len(tail)) + tail
	}
	for _, tc := range []struct {
		name, text string
		ok         bool
	}{
		{"at the limit", sized(MaxSize), true},
		{"at the limit, long prose", sized(MaxSize) + "\n" + strings.Repeat("prose\n", MaxSize), true},
		{"one over", sized(MaxSize + 1), false},
		{"one over, with prose", sized(MaxSize+1) + "\nprose\n", false},
		{"cut line looks closed", sized(MaxSize+1) + "x\n---\n", false},
		{"never closed", "---\n" + strings.Repeat("a: b\n", MaxSize), false},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(tc.text), 0o644); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(dir, tasktype.Development)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range []*Result{Parse([]byte(tc.text), tasktype.Development), loaded} {
			if tc.ok {
				if r.State != OK {
					t.Errorf("%s: %s\n%s", tc.name, r.State, format(r.Errors))
				}
			} else if format(r.Errors) != "  progress.md front matter is larger than 64 KB" {
				t.Errorf("%s: %s\n%s", tc.name, r.State, format(r.Errors))
			}
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if r, err := Load(dir, tasktype.Development); err != nil || r.State != None {
		t.Errorf("no file: %+v, %v", r, err)
	}
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(example), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err := Load(dir, tasktype.Development); err != nil || !reflect.DeepEqual(r.FrontMatter, exampleFrontMatter()) {
		t.Errorf("example: %+v, %v", r, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := Load(dir, tasktype.Development); err == nil {
		t.Errorf("directory: %+v, want an error", r)
	}
}

func TestSyntaxErrors(t *testing.T) {
	const brackets = " in the brackets that open here"
	for _, tc := range []struct {
		body string // starts on line 2
		line int
		want string
	}{
		{"phase: design\nnext: do: this\napproved: x", 3, "mapping values are not allowed in this context"},
		{"phase: design\nnext: \"open\napproved: x\na: b", 3, "found unexpected end of stream"},
		{"phase: design\nnext\napproved: x\na: b", 3, "could not find expected ':'"},
		{"phase: design\nnext: `make` it\na: b", 3, "found character that cannot start any token"},
		{"phase: design\nnext: *all* of it\na: b", 3, "did not find expected alphabetic or numeric character"},
		{"phase: design\nnext: |x\n  y\na: b", 3, "did not find expected comment or line break"},

		// The library reports the line where the enclosing block starts, less one.
		{"phase: design\nnext: \"a\" b\napproved: x\na: b", 3, "did not find expected key"},
		{"phase: design\nnext: 'it's'\napproved: x\na: b", 3, "did not find expected key"},
		{"phase: design\n\n# note\n\n  next: a\na: b", 6, "did not find expected key"},
		{"phase: design\nsteps:\n  - {id: 1}\n  - {id: 2}\n- {id: 3}\na: b", 6, "did not find expected key"},
		{"phase: design\nsteps:\n  - {id: 1}\n  - {id: 2}\n   - {id: 3}\na: b", 6, "did not find expected '-' indicator"},
		{"phase: design\nsteps:\n  - {id: 1}\n  - {id: 2}}\n  - {id: 3}\na: b", 5, "did not find expected '-' indicator"},
		{"phase: design\nnext: a\n\tb\na: b", 4, "found a tab character that violates indentation"},
		{"phase: design\nnext: |\n\tb\na: b", 4, "found a tab character where an indentation space is expected"},

		// One line short in the library.
		{"phase: design\nsteps:\n  - {id: 1\n  - {id: 2}\na: b", 4, "did not find expected ',' or '}'" + brackets},
		{"phase: design\nsteps:\n  - {id: 1}\n  - {id: 2, needs: [1}\na: b", 5, "did not find expected ',' or ']'" + brackets},
		{"phase: design\nnext: ]\na: b", 3, "did not find expected node content"},
		{"phase: design\nnext: !a!b c\na: b", 3, "found undefined tag handle"},
		{"phase: design\n...\na: b", 4, "did not find expected <document start>"},

		// No line in the library.
		{"phase: design\nnext: a\x01b\na: b", 3, "control characters are not allowed"},
		{"phase: design\nnext: a\xffb\na: b", 3, "invalid leading UTF-8 octet"},
	} {
		for _, b := range [][]byte{block(tc.body), []byte(strings.ReplaceAll(string(block(tc.body)), "\n", "\r\n"))} {
			r := Parse(b, tasktype.Development)
			if r.State != Invalid {
				t.Errorf("%q: state %s", tc.body, r.State)
			}
			wantProblems(t, r.Errors, Problem{tc.line, "invalid YAML: " + tc.want})
		}
	}
}

func TestErrors(t *testing.T) {
	const (
		phaseList   = "outline, design, awaiting-approval, implementing, delivering, rollout, done"
		statusList  = "todo, implementing, in-review, fixing, done"
		topKeys     = "phase, approved, steps, waiting and next"
		stepKeys    = "id, title, worktree, status and needs"
		noAliases   = "aliases aren't allowed; quote text that starts with `*`"
		noAnchors   = "anchors aren't allowed; quote text that starts with `&`"
		datePattern = "`approved` must be a real date written YYYY-MM-DD, not "
	)
	steps := func(lines ...string) string {
		return "phase: design\nsteps:\n  - " + strings.Join(lines, "\n  - ") // the first is on line 4
	}
	for _, tc := range []struct {
		name, body string // body starts on line 2
		want       []Problem
	}{
		{"root is a list", "- phase: design", []Problem{{2, "the front matter must be a mapping, not a list"}}},
		{"root is text", "design", []Problem{{2, "the front matter must be a mapping, not a single value"}}},
		{"unknown key", "phase: design\nissues: [ABC-1]", []Problem{{3, `unknown key "issues"; the allowed keys are ` + topKeys}}},
		{"unknown null key", "phase: design\nowner:", []Problem{{3, `unknown key "owner"; the allowed keys are ` + topKeys}}},
		{"unknown step key", steps("{id: 1, status: todo, branch: x}"), []Problem{{4, `unknown step key "branch"; the allowed keys are ` + stepKeys}}},
		{"unknown waiting key", "phase: design\nwaiting:\n  kind: question\n  summary: x\n  since: y", []Problem{{6, `unknown waiting key "since"; the allowed keys are kind and summary`}}},
		{"merge key", "phase: design\n<<: {next: x}", []Problem{{3, `unknown key "<<"; the allowed keys are ` + topKeys}}},
		{"key isn't text", "phase: design\n? [a]\n: b", []Problem{{3, "a key must be plain text, not a list"}}},
		{"duplicate key", "phase: design\nnext: a\nnext: b", []Problem{{4, `duplicate key "next", already on line 3`}}},
		{"duplicate null key", "phase: design\nwaiting:\nwaiting:", []Problem{{4, `duplicate key "waiting", already on line 3`}}},
		{"duplicate step key", steps("id: 1\n    status: todo\n    id: 2"), []Problem{{6, `duplicate step key "id", already on line 4`}}},
		{"wrong kinds", "phase: [design]\napproved: {a: b}\nsteps: none\nwaiting: no\nnext: [a]", []Problem{
			{2, "the phase must be a single value, not a list"},
			{3, "`approved` must be a single value, not a mapping"},
			{4, "`steps` must be a list, not a single value"},
			{5, "`waiting` must be a mapping, not a single value"},
			{6, "`next` must be a single value, not a list"},
		}},
		{"wrong kinds in a step", steps("1", "{id: [1], status: todo}", "{id: 3, title: [a], worktree: [a], status: [a], needs: 1}"), []Problem{
			{4, "a step must be a mapping, not a single value"},
			{5, "a step's id must be a whole number, not a list"},
			{6, "step 3's title must be a single value, not a list"},
			{6, "step 3's worktree must be a single value, not a list"},
			{6, "the step status must be a single value, not a list"},
			{6, "step 3's needs must be a list, not a single value"},
		}},
		{"anchor", "phase: design\nnext: &a x", []Problem{{3, noAnchors}}},
		{"alias", "phase: &a design\nnext: *a", []Problem{{2, noAnchors}, {3, noAliases}}},
		{"aliases cause no other errors", "next: &a x\nphase: *a\napproved: *a\nsteps: *a\nwaiting: *a", []Problem{
			{2, noAnchors}, {3, noAliases}, {4, noAliases}, {5, noAliases}, {6, noAliases}}},
		{"unknown alias", "phase: design\nnext: *important\nsteps:", []Problem{{3, noAliases}}},
		{"second document", "phase: design\n--- {a: b}\n", []Problem{{3, "a second YAML document starts here; the front matter is a single one"}}},

		{"empty block", "", []Problem{{0, "has no phase; use one of " + phaseList}}},
		{"phase missing", "next: a", []Problem{{0, "has no phase; use one of " + phaseList}}},
		{"phase null", "phase:\nnext: a", []Problem{{0, "has no phase; use one of " + phaseList}}},
		{"phase unknown", "phase: desing", []Problem{{2, `unknown phase "desing"; use one of ` + phaseList}}},
		{"approved isn't a date", "phase: design\napproved: yes", []Problem{{3, datePattern + `"yes"`}}},
		{"approved isn't a real date", "phase: implementing\napproved: 2026-02-30", []Problem{{3, datePattern + `"2026-02-30"`}}},
		{"approved has a time", "phase: design\napproved: 2026-02-03T10:00:00Z", []Problem{{3, datePattern + `"2026-02-03T10:00:00Z"`}}},
		{"implementing unapproved", "next: a\nphase: implementing", []Problem{{3, "phase implementing needs `approved`, the date the user approved the design"}}},
		{"delivering unapproved", "phase: delivering", []Problem{{2, "phase delivering needs `approved`, the date the user approved the design"}}},
		{"rollout unapproved", "phase: rollout", []Problem{{2, "phase rollout needs `approved`, the date the user approved the design"}}},
		{"done unapproved", "phase: done\napproved:", []Problem{{2, "phase done needs `approved`, the date the user approved the design"}}},

		{"id missing", steps("{status: todo}"), []Problem{{4, "this step has no id"}}},
		{"id isn't an integer", steps("{id: one, status: todo}", `{id: "2", status: todo}`, "{id: 3.0, status: todo}", "{id: 0x4, status: todo}"), []Problem{
			{4, `a step's id must be a whole number, not "one"`},
			{5, `a step's id must be a whole number, not "2"`},
			{6, `a step's id must be a whole number, not "3.0"`},
			{7, `a step's id must be a whole number, not "0x4"`},
		}},
		{"id below 1", steps("{id: 0, status: todo}", "{id: -1, status: todo}"), []Problem{
			{4, "a step's id must be 1 or more, not 0"}, {5, "a step's id must be 1 or more, not -1"}}},
		{"id duplicated", steps("{id: 1, status: todo}", "{id: 1, status: todo}"), []Problem{{5, "more than one step has id 1"}}},
		{"status missing", steps("{id: 1}", "{}"), []Problem{
			{4, "step 1 has no status; use one of " + statusList},
			{5, "this step has no id"},
			{5, "this step has no status; use one of " + statusList},
		}},
		{"status unknown", steps("id: 1\n    status: started"), []Problem{{5, `unknown step status "started"; use one of ` + statusList}}},
		{"needs an unknown step", steps("{id: 1, status: todo}", "{id: 3, status: todo, needs: [1, 5]}"), []Problem{{5, "step 3 needs step 5, which doesn't exist"}}},
		{"needs isn't IDs", steps("{id: 1, status: todo, needs: [a, [1], ~]}"), []Problem{
			{4, `a step ID in needs must be a whole number, not "a"`},
			{4, "a step ID in needs must be a whole number, not a list"},
			{4, `a step ID in needs must be a whole number, not "~"`},
		}},
		{"needs itself", steps("id: 1\n    status: todo\n    needs:\n      - 1"), []Problem{{7, "step 1 needs itself"}}},
		{"no needs errors for a step with a bad ID", steps("{id: 1, status: todo}", "{id: 0, status: todo, needs: [0, 9]}", "{id: 1, status: todo, needs: [1, 9]}"), []Problem{
			{5, "a step's id must be 1 or more, not 0"}, {6, "more than one step has id 1"}}},
		{"cycle of two", steps("{id: 1, status: todo, needs: [2]}", "{id: 2, status: todo, needs: [1]}"), []Problem{{4, "steps 1 and 2 need each other"}}},
		{"two cycles", steps(
			"{id: 1, status: todo, needs: [2, 3]}",
			"{id: 5, status: todo, needs: [2]}",
			"{id: 4, status: todo, needs: [5]}",
			"{id: 2, status: todo, needs: [4]}",
			"{id: 3, status: todo, needs: [6]}",
			"{id: 6, status: todo, needs: [3]}",
			"{id: 7, status: todo, needs: [6]}",
		), []Problem{{5, "steps 2, 4 and 5 need each other"}, {8, "steps 3 and 6 need each other"}}},

		{"waiting is empty", "phase: design\nwaiting: {}", []Problem{
			{3, "`waiting` has no kind; use one of approval, decision, question"},
			{3, "`waiting` has no summary; say what you need from the user"},
		}},
		{"waiting kind unknown", "phase: design\nwaiting: {kind: review, summary: x}", []Problem{{3, `unknown waiting kind "review"; use one of approval, decision, question`}}},
		{"waiting summary blank", "phase: design\nwaiting:\n  kind: question\n  summary: ' '", []Problem{{5, "`waiting`'s summary is blank; say what you need from the user"}}},

		{"title too long", steps("{id: 1, status: todo, title: " + strings.Repeat("é", 61) + "}"), []Problem{{4, "step 1's title is 61 characters long; the limit is 60"}}},
		{"summary too long", "phase: design\nwaiting: {kind: question, summary: " + strings.Repeat("é", 201) + "}", []Problem{{3, "`waiting`'s summary is 201 characters long; the limit is 200"}}},
		{"next too long", "phase: design\nnext: " + strings.Repeat("é", 312), []Problem{{3, "`next` is 312 characters long; the limit is 300"}}},

		{"several, in line order", "waiting: {kind: x, summary: y}\nsteps:\n  - {id: 1, status: todo, needs: [4]}\n  - {id: 2, status: gone}\nissues: []\nphase: done", []Problem{
			{2, `unknown waiting kind "x"; use one of approval, decision, question`},
			{4, "step 1 needs step 4, which doesn't exist"},
			{5, `unknown step status "gone"; use one of ` + statusList},
			{6, `unknown key "issues"; the allowed keys are ` + topKeys},
			{7, "phase done needs `approved`, the date the user approved the design"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Parse(block(tc.body), tasktype.Development)
			if r.State != Invalid || r.FrontMatter != nil {
				t.Errorf("state %s, front matter %+v", r.State, r.FrontMatter)
			}
			wantProblems(t, r.Errors, tc.want...)
		})
	}
}

func TestProblemString(t *testing.T) {
	for p, want := range map[Problem]string{
		{9, "step 3 needs step 5, which doesn't exist"}: "progress.md front matter, line 9: step 3 needs step 5, which doesn't exist",
		{0, "is larger than 64 KB"}:                     "progress.md front matter is larger than 64 KB",
	} {
		if got := p.String(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestWarnings(t *testing.T) {
	worktrees := []string{"mh", "mh-step-2"}
	step := func(phase, fields string) string {
		return "phase: " + phase + "\napproved: 2026-01-15\nsteps:\n  - id: 1\n" + fields // fields start on line 6
	}
	for _, tc := range []struct {
		name, body string
		want       []Problem
	}{
		{"no worktree", step("implementing", "    status: done"), []Problem{{5, "step 1 is done but has no worktree"}}},
		{"other worktree", step("implementing", "    status: fixing\n    worktree: api"), []Problem{{7, `step 1's worktree "api" isn't one of the task's worktrees`}}},
		{"done in a worktree that left", step("implementing", "    status: done\n    worktree: api"), nil},
		{"todo without a worktree", step("implementing", "    status: todo"), nil},
		{"todo in another worktree", step("implementing", "    status: todo\n    worktree: api"), nil},
		{"known worktree", step("implementing", "    status: done\n    worktree: mh-step-2"), nil},

		{"implementing in design", step("design", "    worktree: mh\n    status: implementing"), []Problem{{7, "step 1 is implementing while the phase is design"}}},
		{"in-review in rollout", step("rollout", "    worktree: mh\n    status: in-review"), []Problem{{7, "step 1 is in-review while the phase is rollout"}}},
		{"fixing in done", step("done", "    worktree: mh\n    status: fixing"), []Problem{{7, "step 1 is fixing while the phase is done"}}},
		{"active in delivering", step("delivering", "    worktree: mh\n    status: fixing"), nil},
		{"done in design", step("design", "    worktree: mh\n    status: done"), nil},

		{"done and waiting", "phase: done\napproved: 2026-01-15\nwaiting: {kind: question, summary: x}", []Problem{{4, "the phase is done but `waiting` is still set"}}},
		{"rollout and waiting", "phase: rollout\napproved: 2026-01-15\nwaiting: {kind: question, summary: x}", nil},

		{"several, in line order", "waiting: {kind: question, summary: x}\nphase: done\napproved: 2026-01-15\nsteps:\n  - {id: 1, status: fixing}", []Problem{
			{2, "the phase is done but `waiting` is still set"},
			{6, "step 1 is fixing but has no worktree"},
			{6, "step 1 is fixing while the phase is done"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantProblems(t, mustParse(t, block(tc.body)).Warnings(worktrees), tc.want...)
		})
	}
	if ps := Parse(block("phase: x"), tasktype.Development).Warnings(nil); ps != nil {
		t.Errorf("warnings for invalid front matter: %v", ps)
	}
}

func TestJSON(t *testing.T) {
	b, err := json.Marshal(mustParse(t, []byte(example)).FrontMatter)
	if err != nil {
		t.Fatal(err)
	}
	var back FrontMatter
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(&back, exampleFrontMatter()) {
		t.Errorf("round trip %+v, %v", back, err)
	}

	for body, want := range map[string]string{
		"phase: design": `{"phase":"design","approved":"","steps":[],"waiting":null,"next":""}`,
		"phase: design\nsteps: [{id: 1, status: todo}]\nwaiting: {kind: question, summary: x}": `{"phase":"design","approved":"",` +
			`"steps":[{"id":1,"title":"","worktree":"","status":"todo","needs":[]}],"waiting":{"kind":"question","summary":"x"},"next":""}`,
	} {
		b, err := json.Marshal(mustParse(t, block(body)).FrontMatter)
		if err != nil || string(b) != want {
			t.Errorf("got %s, %v\nwant %s", b, err, want)
		}
	}
}

func TestOtherType(t *testing.T) {
	survey := tasktypetest.New()
	for _, tc := range []struct {
		name, body string // body starts on line 2
		want       []Problem
	}{
		{"every key", "phase: sort\napproved: 2026-01-15\nwaiting: {kind: question, summary: x}", nil},
		{"before the approval", "phase: collect", nil},
		{"no phase", "", []Problem{{0, "has no phase; use one of collect, sort, shelved"}}},
		{"development's phase", "phase: design", []Problem{{2, `unknown phase "design"; use one of collect, sort, shelved`}}},
		{"development's keys", "phase: collect\nsteps: []\nnext:", []Problem{
			{3, `unknown key "steps"; the allowed keys are phase, approved and waiting`},
			{4, `unknown key "next"; the allowed keys are phase, approved and waiting`},
		}},
		{"unapproved", "phase: sort", []Problem{{2, "phase sort needs `approved`, the date the user approved the design"}}},
		{"development's kind of waiting", "phase: collect\nwaiting: {kind: decision, summary: x}", []Problem{{3, `unknown waiting kind "decision"; use one of question`}}},
		{"no kind of waiting", "phase: collect\nwaiting: {summary: x}", []Problem{{3, "`waiting` has no kind; use one of question"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Parse(block(tc.body), survey)
			if (r.State == OK) != (tc.want == nil) {
				t.Errorf("state %s", r.State)
			}
			wantProblems(t, r.Errors, tc.want...)
		})
	}
}

func TestOtherTypeWarnings(t *testing.T) {
	plain, stepped := tasktypetest.New(), tasktypetest.New()
	stepped.Keys = append(stepped.Keys, tasktype.KeySteps)
	stepped.StepPhases, stepped.DonePhase = []string{"sort"}, "shelved"
	const steps = "\napproved: 2026-01-15\nsteps: [{id: 1, worktree: mh, status: fixing}]"
	for _, tc := range []struct {
		name, body string
		typ        *tasktype.Type
		want       []Problem
	}{
		{"no done phase", "phase: shelved\napproved: 2026-01-15\nwaiting: {kind: question, summary: x}", plain, nil},
		{"done phase", "phase: shelved\napproved: 2026-01-15\nwaiting: {kind: question, summary: x}", stepped, []Problem{{4, "the phase is shelved but `waiting` is still set"}}},
		{"step phase", "phase: sort" + steps, stepped, nil},
		{"no step phase", "phase: collect" + steps, stepped, []Problem{{4, "step 1 is fixing while the phase is collect"}}},
	} {
		r := Parse(block(tc.body), tc.typ)
		if r.State != OK {
			t.Errorf("%s: %s\n%s", tc.name, r.State, format(r.Errors))
		}
		wantProblems(t, r.Warnings([]string{"mh"}), tc.want...)
	}
}
