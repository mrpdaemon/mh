package setup

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/modellist"
)

const (
	maxModels = 30 // how many models are listed without being asked for
	topModels = 10 // how many of a longer list are
)

// offered returns the models to choose from for a role in the harness.
func (r *Roles) offered(name string, subagent bool) []modellist.Model {
	models := r.models(name)
	if !subagent {
		return models
	}
	if own := config.SubagentChoices(name); own != nil {
		models = nil
		for _, id := range own {
			models = append(models, modellist.Model{ID: id})
		}
		return models
	}
	return slices.DeleteFunc(slices.Clone(models), func(m modellist.Model) bool { return config.CheckSubagentModel(name, m.ID) != nil })
}

func (r *Roles) models(name string) []modellist.Model {
	if h := r.harnesses[name]; h != nil {
		return h.models
	}
	return nil
}

// listed returns the harness's model with that ID, or the one that the harness lists
// under it along with an effort.
func (r *Roles) listed(name, id string) (model modellist.Model, ok bool) {
	models := r.models(name)
	i := slices.IndexFunc(models, func(m modellist.Model) bool { return m.ID == id })
	if i < 0 {
		i = slices.IndexFunc(models, func(m modellist.Model) bool { return slices.Contains(m.Listed, id) })
	}
	if i < 0 {
		return modellist.Model{}, false
	}
	return models[i], true
}

// checkModel returns why a model or an alias isn't one to run a role on.
func (r *Roles) checkModel(name string, subagent bool, model string) error {
	id := r.Loaded.Config.ResolveModel(model)
	if id == "" {
		return nil
	}
	if subagent {
		if err := config.CheckSubagentModel(name, id); err != nil {
			return fmt.Errorf("%q %w", id, err)
		}
		if config.SubagentChoices(name) != nil {
			return nil
		}
	}
	if c := r.config(name); c == nil || c.Models == nil {
		return nil
	}
	if _, ok := r.listed(name, id); ok || name == config.HarnessClaudeCode && config.KnownModel(name, id) {
		return nil
	}
	return fmt.Errorf("%s doesn't list a model %q", name, id)
}

// checkNeeded returns an error if a model needs an effort, and effort isn't one of its.
func (r *Roles) checkNeeded(name string, subagent bool, model, effort string) error {
	id := r.Loaded.Config.ResolveModel(model)
	if efforts, _ := r.efforts(name, subagent, id); r.needsEffort(name, id) && len(efforts) > 0 && !slices.Contains(efforts, effort) {
		return fmt.Errorf("in %s it needs an effort, one of %s", name, strings.Join(efforts, ", "))
	}
	return nil
}

// needsEffort reports whether the harness lists a resolved model only with an effort.
// What it runs without one is unknown.
func (r *Roles) needsEffort(name, model string) bool {
	m, ok := r.listed(name, model)
	return ok && m.ID == model && m.Listed != nil && !slices.Contains(m.Listed, model)
}

// efforts returns the efforts that a role can have in the harness with a resolved
// model. known is false if mh can't tell, and any might do.
func (r *Roles) efforts(name string, subagent bool, model string) (efforts []string, known bool) {
	c := r.config(name)
	if c == nil || c.Models == nil || subagent && !config.SubagentEffort(name) {
		return nil, false
	}
	perItem := len(c.Models.Argv) > 0 && c.Models.ItemEfforts != ""
	if model == "" && (perItem || len(c.Models.EffortSuffixes) > 0) {
		return nil, false
	}
	efforts = c.Models.Efforts
	if m, ok := r.listed(name, model); ok {
		if m.ID != model { // the ID has the effort in it
			return nil, false
		}
		efforts = m.Efforts
	}
	return efforts, perItem || len(efforts) > 0
}

// withoutEffort reports whether there's no effort for a role to have: its model has
// none, or has one in its ID, or the harness's subagents have none.
func (r *Roles) withoutEffort(name string, subagent bool, model string) bool {
	if subagent && !config.SubagentEffort(name) {
		return true
	}
	model = r.Loaded.Config.ResolveModel(model)
	if c := r.config(name); model == "" || c == nil || c.Models == nil || r.harnesses[name] == nil { // not read
		return false
	}
	efforts, _ := r.efforts(name, subagent, model)
	return len(efforts) == 0
}

func (r *Roles) askModel(roles config.RoleOverrides, role string) (next config.RoleOverrides, dropped []string, err error) {
	name, subagent := runsIn(roles, role)
	current := roles[role]["model"]
	noModel := name + "'s default"
	if subagent {
		noModel = "the coordinator's model"
	}
	heading := fmt.Sprintf("%s's model in %s", title(role), name)

	var model string
	c := r.config(name)
	anyModel := c == nil || c.Models == nil // the harness doesn't say which ones it has
	if anyModel {
		model, err = r.askAnyModel(heading, current, noModel, name)
	} else {
		model, err = r.chooseModel(heading, current, noModel, name, subagent)
	}
	if err != nil || model == current {
		return roles, nil, err
	}
	next = with(roles, role, "model", model)
	if anyModel && model != "" {
		return next, nil, nil // any effort might do, and there's no question to set it again
	}
	next, line := r.dropEffort(next, role)
	if line != "" {
		dropped = []string{line}
	}
	return next, dropped, nil
}

// isNoModel reports whether an answer is one of the words for no model: the choice's
// own, none, or the table's default, unless that's a model or an alias.
func (r *Roles) isNoModel(answer, noModel, name string) bool {
	if answer == "default" {
		_, listed := r.listed(name, answer)
		_, alias := r.Loaded.Config.Models[answer]
		return !listed && !alias
	}
	return answer == noModel || answer == none
}

// askAnyModel asks for a model in a harness that doesn't say which ones it has.
func (r *Roles) askAnyModel(question, current, noModel, name string) (model string, err error) {
	if current != "" {
		question += ", none for " + noModel
	}
	r.printf("\n")
	err = r.ask(orEnter(question, cmp.Or(current, noModel)), "", func(answer string) error {
		switch {
		case answer == "":
			model = current
		case r.isNoModel(answer, noModel, name):
			model = ""
		default:
			model = answer
		}
		return nil
	})
	return model, err
}

// chooseModel asks for one of the models that a harness lists.
func (r *Roles) chooseModel(heading, current, noModel, name string, subagent bool) (model string, err error) {
	models := r.offered(name, subagent)
	choices := append([]modellist.Model{{}}, models...) // the first one is no model
	var shown []modellist.Model                         // the list that a number refers to
	show := func(heading string, models []modellist.Model) {
		shown = models
		width := 0
		for _, m := range models {
			if m.Name != "" {
				width = max(width, len(m.ID))
			}
		}
		var lines []string
		for _, m := range models {
			lines = append(lines, strings.TrimSpace(fmt.Sprintf("%-*s  %s", width, cmp.Or(m.ID, noModel), m.Name)))
		}
		r.menu(heading, lines)
	}
	if len(models) > maxModels {
		show(heading, choices[:1+topModels])
		r.notef("and %d more. Type part of a name to see the models that match, or all for every one.", len(models)-topModels)
	} else {
		show(heading, choices)
	}
	err = r.ask(orEnter("Number or name", cmp.Or(current, noModel)), "", func(answer string) error {
		switch {
		case answer == "":
			model = current
			return nil
		case r.isNoModel(answer, noModel, name):
			model = ""
			return nil
		}
		unlisted := r.checkModel(name, subagent, answer)
		if unlisted == nil {
			model = answer
			return nil
		}
		if n, err := strconv.Atoi(answer); err == nil {
			if n < 1 || n > len(shown) {
				return fmt.Errorf("there's no number %d in the list", n)
			}
			model = shown[n-1].ID
			return nil
		}
		if answer == "all" {
			show(heading, choices)
			return errAskAgain
		}
		matches := search(models, answer)
		if named := slices.DeleteFunc(slices.Clone(matches), func(m modellist.Model) bool { return !strings.EqualFold(m.Name, answer) }); len(named) == 1 {
			model = named[0].ID
			return nil
		}
		switch {
		case len(matches) == 0:
			return unlisted
		case len(matches) > maxModels:
			return fmt.Errorf("%d models match %q; add another word", len(matches), answer)
		}
		show(fmt.Sprintf("Models that match %q", answer), matches)
		return errAskAgain
	})
	return model, err
}

// search returns the models whose name and IDs, also as listed with an effort, have every
// word of text. A word can be in parentheses, as the effort is in agy's names.
func search(models []modellist.Model, text string) []modellist.Model {
	words := strings.Fields(strings.ToLower(text))
	return slices.DeleteFunc(slices.Clone(models), func(m modellist.Model) bool {
		in := strings.ToLower(m.ID + " " + m.Name + " " + strings.Join(m.Listed, " "))
		return slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(in, strings.Trim(word, "()")) })
	})
}

// askEffort asks for the effort, unless there's none to choose.
func (r *Roles) askEffort(roles config.RoleOverrides, role string) (config.RoleOverrides, error) {
	name, subagent := runsIn(roles, role)
	model, current := roles[role]["model"], roles[role]["effort"]
	id := r.Loaded.Config.ResolveModel(model)
	efforts, _ := r.efforts(name, subagent, id)
	if len(efforts) == 0 {
		return roles, nil
	}
	heading := fmt.Sprintf("%s's effort in %s", title(role), name)
	if model != "" {
		heading = fmt.Sprintf("%s's effort with %s", title(role), model)
	}
	lines, values, enter := efforts, efforts, current
	if !r.needsEffort(name, id) {
		none := name + "'s default"
		if subagent {
			none = "the coordinator's effort"
		}
		lines = append([]string{none}, efforts...)
		values = append([]string{""}, efforts...)
		enter = cmp.Or(current, none)
	}
	i, err := r.choose(heading, lines, lines, enter)
	if err != nil || i < 0 {
		return roles, err
	}
	return with(roles, role, "effort", values[i]), nil
}
