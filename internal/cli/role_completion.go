package cli

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/modellist"
)

// completionTimeout is how long a harness may take to list its models at a TAB.
var completionTimeout = 5 * time.Second

// completeRoleFlag completes the last part of a role's <harness>[,<model>[,<effort>]].
func completeRoleFlag(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	// Shells break words at these, and bash then garbles a value that also has a comma.
	if strings.ContainsAny(toComplete, ":=") {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	l, _ := loadConfig(cmd)
	if l == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	parts := strings.Split(toComplete, ",")
	name := strings.TrimSpace(parts[0])
	dir := cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
	var values []string
	switch len(parts) {
	case 1:
		for _, name := range slices.Sorted(maps.Keys(l.Config.Harnesses)) {
			if runsAgentCLI(name, l.Config.Harnesses[name]) {
				values = append(values, name+",", name)
			}
		}
	case 2:
		values = modelCompletions(cmd.Context(), l.Config, name)
	case 3:
		values = effortCompletions(cmd.Context(), l.Config, name, strings.TrimSpace(parts[1]))
		dir = cobra.ShellCompDirectiveNoFileComp
	}
	prefix := toComplete[:strings.LastIndex(toComplete, ",")+1]
	for i := range values {
		values[i] = prefix + values[i]
	}
	return values, dir
}

// runsAgentCLI reports whether a harness runs an agent CLI, by the rule of setup.Roles.Find:
// a command that starts with a placeholder, as the fake harness's, isn't one.
func runsAgentCLI(name string, h *config.Harness) bool {
	return config.IsInteractive(name) || h.IsHeadless() && len(h.Headless.Argv) > 0 && !strings.HasPrefix(h.Headless.Argv[0], "{")
}

// modelCompletions returns the models that a harness lists and the aliases for one
// that it takes.
func modelCompletions(ctx context.Context, c *config.Config, harness string) []string {
	models := completionModels(ctx, c.Harnesses[harness])
	if len(models) == 0 {
		return nil
	}
	var names []string
	for _, m := range models {
		names = append(names, m.ID)
	}
	for _, alias := range slices.Sorted(maps.Keys(c.Models)) {
		id := c.Models[alias].ID
		fits := slices.ContainsFunc(models, func(m modellist.Model) bool { return m.ID == id || slices.Contains(m.Listed, id) }) ||
			harness == config.HarnessClaudeCode && id != "" && config.KnownModel(harness, id)
		if fits && !slices.Contains(names, alias) {
			names = append(names, alias)
		}
	}
	return slices.DeleteFunc(names, func(name string) bool { return strings.Contains(name, ",") }) // these need --role
}

// effortCompletions returns the efforts of a model, which may be an alias or empty.
// It asks the harness for its models only if their efforts differ.
func effortCompletions(ctx context.Context, c *config.Config, harness, model string) []string {
	h := c.Harnesses[harness]
	if h == nil || h.Models == nil {
		return nil
	}
	all := slices.Concat(h.Models.Efforts, h.Models.EffortSuffixes)
	id := c.ResolveModel(model)
	if id == "" || h.Models.ItemEfforts == "" && len(h.Models.EffortSuffixes) == 0 {
		return all
	}
	models := completionModels(ctx, h)
	for _, m := range models {
		switch {
		case m.ID == id:
			return slices.Clone(m.Efforts)
		case slices.Contains(m.Listed, id):
			return nil // the ID has the effort in it
		}
	}
	if len(models) == 0 {
		return nil
	}
	return all
}

// completionModels returns the models that h lists, with the efforts cut off their IDs,
// or nil if it can't list them in time.
func completionModels(ctx context.Context, h *config.Harness) []modellist.Model {
	models, err := modellist.Read(ctx, h, modellist.Options{Timeout: completionTimeout})
	if err != nil {
		return nil
	}
	return modellist.Split(h.Models, models)
}

// completeRole completes the role and the key of a --role value.
func completeRole(_ *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	var values []string
	role, key, dotted := strings.Cut(toComplete, ".")
	switch {
	case !dotted:
		for _, role := range config.RoleNames {
			values = append(values, role+".")
		}
	case !strings.Contains(key, "="):
		for _, key := range config.RoleKeys(role) {
			values = append(values, role+"."+key+"=")
		}
	}
	return values, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
}
