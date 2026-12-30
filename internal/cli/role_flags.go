package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
)

// addRoleFlags adds --role, with the help what, and one flag per role to cmd, along
// with their completion.
func addRoleFlags(cmd *cobra.Command, what string) {
	f := cmd.Flags()
	f.StringArray("role", nil, what)
	_ = cmd.RegisterFlagCompletionFunc("role", completeRole)
	for _, role := range config.RoleNames {
		f.String(role, "", fmt.Sprintf("<harness>[,<model>[,<effort>]] for the %s; short for --role", role))
		_ = cmd.RegisterFlagCompletionFunc(role, completeRoleFlag)
	}
}

// roleFlags returns what the flags of addRoleFlags set: the per-role flags first,
// with --role on top.
func roleFlags(cmd *cobra.Command) (config.RoleOverrides, error) {
	f, roles := cmd.Flags(), config.RoleOverrides{}
	for _, role := range config.RoleNames {
		if !f.Changed(role) {
			continue
		}
		value, err := f.GetString(role)
		if err != nil {
			return nil, err
		}
		short, err := config.ParseRoleShort(role, value)
		if err != nil {
			return nil, Usagef("--%s %q: %v", role, value, err)
		}
		roles[role] = short[role]
	}
	values, err := f.GetStringArray("role")
	if err != nil {
		return nil, err
	}
	single, err := parseRoles(values)
	if err != nil {
		return nil, err
	}
	for role, keys := range single {
		for key, value := range keys {
			roles.Set(role, key, value)
		}
	}
	return roles, nil
}

// roleFlagsChanged reports whether any flag of addRoleFlags was given.
func roleFlagsChanged(cmd *cobra.Command) bool {
	for _, role := range config.RoleNames {
		if cmd.Flags().Changed(role) {
			return true
		}
	}
	return cmd.Flags().Changed("role")
}

// perRoleFlags lists the flags per role for a message.
func perRoleFlags() string {
	return "--" + strings.Join(config.RoleNames, ", --")
}

// parseRoles reads --role values, of which the last one for a key wins.
func parseRoles(flags []string) (config.RoleOverrides, error) {
	roles := config.RoleOverrides{}
	for _, s := range flags {
		role, key, value, err := config.ParseRole(s)
		if err != nil {
			return nil, Usagef("--role %q: %v", s, err)
		}
		roles.Set(role, key, value)
	}
	return roles, nil
}
