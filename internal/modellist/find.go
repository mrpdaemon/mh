package modellist

import (
	"cmp"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

const maxClosest = 3

// Match is what a harness's list says about a role's model and effort. At most
// one of its fields is set.
type Match struct {
	Listed  bool     // the list has the model, on its own or joined with the effort
	Efforts []string // the list has the model only joined with these, not with the role's effort, which may be empty
	Closest []string // the list doesn't have the model, but these; nearest first, at most three
}

// Find looks up a role's resolved model in the models that Read returned for m.
// Without effort suffixes in m, the effort doesn't count.
func Find(m *config.ModelList, models []Model, model, effort string) Match {
	listed := func(id string) bool {
		return slices.ContainsFunc(models, func(m Model) bool { return m.ID == id })
	}
	if listed(model) || len(m.EffortSuffixes) > 0 && effort != "" && listed(model+"-"+effort) {
		return Match{Listed: true}
	}
	var efforts []string
	for _, s := range m.EffortSuffixes {
		if listed(model + "-" + s) {
			efforts = append(efforts, s)
		}
	}
	if len(efforts) > 0 {
		return Match{Efforts: efforts}
	}
	return Match{Closest: closest(m.EffortSuffixes, models, model)}
}

// closest returns the IDs that model may be a misspelling of, without their
// effort unless model has one too.
func closest(suffixes []string, models []Model, model string) []string {
	type candidate struct {
		id       string
		distance int
	}
	var found []candidate
	lower := strings.ToLower(model) // as distance ignores case, too
	hasEffort := slices.ContainsFunc(suffixes, func(s string) bool {
		rest, ok := strings.CutSuffix(lower, "-"+strings.ToLower(s))
		return ok && rest != ""
	})
	limit := max(2, len([]rune(model))/3)
	for _, m := range models {
		id := m.ID
		if !hasEffort {
			id, _ = cutEffort(suffixes, id)
		}
		if slices.ContainsFunc(found, func(c candidate) bool { return c.id == id }) {
			continue
		}
		d := distance(model, id)
		if _, name, ok := strings.Cut(id, "/"); ok && !strings.Contains(model, "/") {
			d = min(d, distance(model, name)) // model may only lack its provider
		}
		if d <= limit {
			found = append(found, candidate{id, d})
		}
	}
	slices.SortStableFunc(found, func(a, b candidate) int { return cmp.Compare(a.distance, b.distance) })
	var ids []string
	for _, c := range found[:min(len(found), maxClosest)] {
		ids = append(ids, c.id)
	}
	return ids
}

// cutEffort cuts the longest of the suffixes that id ends in, with its "-". The
// effort is empty if id ends in none.
func cutEffort(suffixes []string, id string) (short, effort string) {
	short = id
	for _, s := range suffixes {
		if rest, ok := strings.CutSuffix(id, "-"+s); ok && rest != "" && len(rest) < len(short) {
			short, effort = rest, s
		}
	}
	return short, effort
}

// distance is the Levenshtein distance between a and b, ignoring case.
func distance(a, b string) int {
	s, t := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	row := make([]int, len(t)+1) // from the part of s so far to each prefix of t
	for j := range row {
		row[j] = j
	}
	for i := range s {
		diagonal := row[0]
		row[0] = i + 1
		for j := range t {
			substituted := diagonal
			if s[i] != t[j] {
				substituted++
			}
			diagonal = row[j+1]
			row[j+1] = min(substituted, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(t)]
}
