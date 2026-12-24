package frontmatter

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const (
	maxTitle   = 60
	maxSummary = 200
	maxNext    = 300
)

var (
	phases = []string{PhaseOutline, PhaseDesign, PhaseAwaitingApproval, PhaseImplementing,
		PhaseDelivering, PhaseRollout, PhaseDone}
	approvedPhases = []string{PhaseImplementing, PhaseDelivering, PhaseRollout, PhaseDone}
	statuses       = []string{StatusTodo, StatusImplementing, StatusInReview, StatusFixing, StatusDone}
	waitingKinds   = []string{WaitingApproval, WaitingDecision, WaitingQuestion}
)

// Phases returns the valid phases, in the order a task goes through them.
func Phases() []string { return slices.Clone(phases) }

func parseBlock(block []byte) *Result {
	docs, err := decode(block)
	if err != nil {
		return &Result{State: Invalid, Errors: []Problem{syntaxProblem(block, err)}}
	}
	var p parser
	for _, doc := range docs {
		p.rejectAliases(doc)
	}
	if len(docs) > 1 {
		p.add(docs[1].Line, "a second YAML document starts here; the front matter is a single one")
	}
	p.root(docs[0].Content[0])
	p.checkNeeds()
	if len(p.problems) > 0 {
		return &Result{State: Invalid, Errors: p.sorted()}
	}
	return &Result{State: OK, FrontMatter: &p.fm, lines: p.lines}
}

type parser struct {
	problems
	fm    FrontMatter
	lines lines
	steps []stepNeeds
}

// stepNeeds is a step's part in the needs graph.
type stepNeeds struct {
	id    int // 0 when the step's own ID is bad
	needs []need
	line  int
}

type need struct{ id, line int }

func (p *parser) rejectAliases(n *yaml.Node) {
	if n.Kind == yaml.AliasNode {
		p.add(n.Line, aliasMessage)
	}
	if n.Anchor != "" {
		p.add(n.Line, "anchors aren't allowed; quote text that starts with `&`")
	}
	for _, c := range n.Content {
		p.rejectAliases(c)
	}
}

func (p *parser) root(n *yaml.Node) {
	p.fm.Steps = []Step{}
	var f map[string]*yaml.Node
	if !isNull(n) {
		if !p.isKind(n, yaml.MappingNode, "the front matter") {
			return
		}
		f = p.fields(n, "key", "phase", "approved", "steps", "waiting", "next")
	}

	if f["phase"] == nil {
		p.add(0, "has no phase; use one of %s", strings.Join(phases, ", "))
	}
	p.fm.Phase = p.choice(f["phase"], "phase", phases)

	approved := f["approved"]
	if s, ok := p.text(approved, "`approved`"); ok {
		if _, err := time.Parse(time.DateOnly, s); err != nil {
			p.add(approved.Line, "`approved` must be a real date written YYYY-MM-DD, not %q", s)
		}
		p.fm.Approved = s
	}
	if approved == nil && slices.Contains(approvedPhases, p.fm.Phase) {
		p.add(f["phase"].Line, "phase %s needs `approved`, the date the user approved the design", p.fm.Phase)
	}

	if steps := f["steps"]; steps != nil && p.isKind(steps, yaml.SequenceNode, "`steps`") {
		for _, item := range steps.Content {
			p.step(item)
		}
	}
	p.waiting(f["waiting"])
	p.fm.Next = p.limited(f["next"], "`next`", maxNext)
}

func (p *parser) step(n *yaml.Node) {
	if !p.isKind(n, yaml.MappingNode, "a step") {
		return
	}
	f := p.fields(n, "step key", "id", "title", "worktree", "status", "needs")
	s := Step{Needs: []int{}}
	graph := stepNeeds{line: n.Line}
	name := "this step"

	if id := f["id"]; id == nil {
		p.add(n.Line, "this step has no id")
	} else if v, ok := p.integer(id, "a step's id"); ok {
		if v < 1 {
			p.add(id.Line, "a step's id must be 1 or more, not %d", v)
		} else {
			s.ID = v
			name = "step " + strconv.Itoa(v)
			if slices.ContainsFunc(p.steps, func(o stepNeeds) bool { return o.id == v }) {
				p.add(id.Line, "more than one step has id %d", v)
			} else {
				graph.id = v
			}
		}
	}

	s.Title = p.limited(f["title"], name+"'s title", maxTitle)
	s.Worktree, _ = p.text(f["worktree"], name+"'s worktree")
	if f["status"] == nil {
		p.add(n.Line, "%s has no status; use one of %s", name, strings.Join(statuses, ", "))
	}
	s.Status = p.choice(f["status"], "step status", statuses)

	if needs := f["needs"]; needs != nil && p.isKind(needs, yaml.SequenceNode, name+"'s needs") {
		graph.line = needs.Line
		for _, item := range needs.Content {
			if v, ok := p.integer(item, "a step ID in needs"); ok {
				s.Needs = append(s.Needs, v)
				graph.needs = append(graph.needs, need{v, item.Line})
			}
		}
	}

	at := stepLines{worktree: n.Line, status: n.Line}
	if f["worktree"] != nil {
		at.worktree = f["worktree"].Line
	}
	if f["status"] != nil {
		at.status = f["status"].Line
	}
	p.fm.Steps = append(p.fm.Steps, s)
	p.lines.steps = append(p.lines.steps, at)
	p.steps = append(p.steps, graph)
}

func (p *parser) waiting(n *yaml.Node) {
	if n == nil || !p.isKind(n, yaml.MappingNode, "`waiting`") {
		return
	}
	f := p.fields(n, "waiting key", "kind", "summary")
	if f["kind"] == nil {
		p.add(n.Line, "`waiting` has no kind; use one of %s", strings.Join(waitingKinds, ", "))
	}
	w := &Waiting{Kind: p.choice(f["kind"], "waiting kind", waitingKinds)}

	summary := f["summary"]
	w.Summary = p.limited(summary, "`waiting`'s summary", maxSummary)
	if summary == nil {
		p.add(n.Line, "`waiting` has no summary; say what you need from the user")
	} else if summary.Kind == yaml.ScalarNode && strings.TrimSpace(summary.Value) == "" {
		p.add(summary.Line, "`waiting`'s summary is blank; say what you need from the user")
	}
	p.fm.Waiting = w
	p.lines.waiting = n.Line
}

func (p *parser) checkNeeds() {
	// Steps with a bad ID are left out, to avoid follow-on errors.
	steps := map[int]stepNeeds{}
	for _, s := range p.steps {
		if s.id != 0 {
			steps[s.id] = s
		}
	}
	for _, s := range p.steps {
		if s.id == 0 {
			continue
		}
		for _, n := range s.needs {
			if n.id == s.id {
				p.add(n.line, "step %d needs itself", s.id)
			} else if _, ok := steps[n.id]; !ok {
				p.add(n.line, "step %d needs step %d, which doesn't exist", s.id, n.id)
			}
		}
	}
	for _, cycle := range cycles(p.steps, steps) {
		line := steps[cycle[0]].line
		var names []string
		for _, id := range cycle {
			line = min(line, steps[id].line)
			names = append(names, strconv.Itoa(id))
		}
		p.add(line, "steps %s need each other", list(names))
	}
}

// cycles returns the groups of two or more steps that need each other, each
// sorted: the strongly connected components, by Tarjan's algorithm.
func cycles(order []stepNeeds, steps map[int]stepNeeds) [][]int {
	var (
		groups  [][]int
		stack   []int
		index   = map[int]int{}
		low     = map[int]int{}
		onStack = map[int]bool{}
		visit   func(id int)
	)
	visit = func(id int) {
		index[id] = len(index) + 1
		low[id] = index[id]
		stack = append(stack, id)
		onStack[id] = true
		for _, n := range steps[id].needs {
			if _, ok := steps[n.id]; !ok {
				continue
			}
			if index[n.id] == 0 {
				visit(n.id)
				low[id] = min(low[id], low[n.id])
			} else if onStack[n.id] {
				low[id] = min(low[id], index[n.id])
			}
		}
		if low[id] != index[id] {
			return
		}
		at := slices.Index(stack, id)
		group := slices.Clone(stack[at:])
		stack = stack[:at]
		for _, member := range group {
			onStack[member] = false
		}
		if len(group) > 1 {
			slices.Sort(group)
			groups = append(groups, group)
		}
	}
	for _, s := range order {
		if s.id != 0 && index[s.id] == 0 {
			visit(s.id)
		}
	}
	return groups
}

// fields returns a mapping's values by key. A null value counts as absent, and
// of a repeated key only the first value is kept.
func (p *parser) fields(n *yaml.Node, what string, allowed ...string) map[string]*yaml.Node {
	f := map[string]*yaml.Node{}
	seen := map[string]int{}
	for i := 0; i < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if key.Kind == yaml.AliasNode {
			continue
		}
		if key.Kind != yaml.ScalarNode {
			p.add(key.Line, "a key must be plain text, not %s", kindName(key.Kind))
			continue
		}
		if !slices.Contains(allowed, key.Value) {
			p.add(key.Line, "unknown %s %q; the allowed keys are %s", what, key.Value, list(allowed))
			continue
		}
		if first, ok := seen[key.Value]; ok {
			p.add(key.Line, "duplicate %s %q, already on line %d", what, key.Value, first)
			continue
		}
		seen[key.Value] = key.Line
		if !isNull(value) {
			f[key.Value] = value
		}
	}
	return f
}

// The value readers below take nil for an absent key, which they don't report.

func (p *parser) text(n *yaml.Node, name string) (string, bool) {
	if n == nil || !p.isKind(n, yaml.ScalarNode, name) {
		return "", false
	}
	return n.Value, true
}

func (p *parser) limited(n *yaml.Node, name string, limit int) string {
	s, _ := p.text(n, name)
	if length := utf8.RuneCountInString(s); length > limit {
		p.add(n.Line, "%s is %d characters long; the limit is %d", name, length, limit)
	}
	return s
}

func (p *parser) choice(n *yaml.Node, name string, allowed []string) string {
	s, ok := p.text(n, "the "+name)
	if ok && !slices.Contains(allowed, s) {
		p.add(n.Line, "unknown %s %q; use one of %s", name, s, strings.Join(allowed, ", "))
	}
	return s
}

func (p *parser) integer(n *yaml.Node, name string) (int, bool) {
	if n.Kind == yaml.AliasNode {
		return 0, false
	}
	if n.Kind != yaml.ScalarNode {
		p.add(n.Line, "%s must be a whole number, not %s", name, kindName(n.Kind))
		return 0, false
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil || n.Tag != "!!int" {
		p.add(n.Line, "%s must be a whole number, not %q", name, n.Value)
		return 0, false
	}
	return v, true
}

func (p *parser) isKind(n *yaml.Node, want yaml.Kind, name string) bool {
	if n.Kind != want && n.Kind != yaml.AliasNode { // rejectAliases reports aliases
		p.add(n.Line, "%s must be %s, not %s", name, kindName(want), kindName(n.Kind))
	}
	return n.Kind == want
}

func isNull(n *yaml.Node) bool { return n.Kind == yaml.ScalarNode && n.Tag == "!!null" }

func kindName(k yaml.Kind) string {
	switch k {
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a list"
	default:
		return "a single value"
	}
}
