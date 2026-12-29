package modellist

import (
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

// Split groups the models that Read returned for m by their ID without the
// effort, in the order listed. Without effort suffixes in m, it returns models
// as they are. A model whose own ID is listed too has it in Listed.
func Split(m *config.ModelList, models []Model) []Model {
	if len(m.EffortSuffixes) == 0 {
		return models
	}
	var split []Model
	at := map[string]int{}           // where each ID is in split
	efforts := map[string][]string{} // that each ID was listed with
	for _, model := range models {
		id, effort := cutEffort(m.EffortSuffixes, model.ID)
		listed := model.ID
		if effort != "" {
			model = Model{ID: id, Name: cutEffortName(model.Name, effort)}
			efforts[id] = append(efforts[id], effort)
		}
		i, ok := at[id]
		if !ok {
			i = len(split)
			at[id] = i
			split = append(split, model)
		}
		split[i].Listed = append(split[i].Listed, listed)
	}
	for id, found := range efforts {
		slices.SortFunc(found, func(a, b string) int {
			return slices.Index(m.EffortSuffixes, a) - slices.Index(m.EffortSuffixes, b)
		})
		split[at[id]].Efforts = slices.Compact(found)
	}
	return split
}

// cutEffortName cuts a final " (<effort>)" from a model's name, in any case.
func cutEffortName(name, effort string) string {
	if i := strings.LastIndex(name, " ("); i >= 0 && strings.EqualFold(name[i:], " ("+effort+")") {
		return strings.TrimSpace(name[:i])
	}
	return name
}
