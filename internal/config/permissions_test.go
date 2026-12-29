package config_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

// Every combination of what a harness offers, a role, and its permissions.
func TestPermissions(t *testing.T) {
	const (
		noArg   = `, since the argv of "custom" has no @access; add it to harnesses.custom.headless.argv`
		cant    = "!roles.R: can't be a separate process"
		noAuto  = `, since "custom" has no harnesses.custom.headless.access.auto`
		noFull  = `, since "custom" has no harnesses.custom.headless.access.full`
		args    = ", and its arguments as harnesses.custom.headless.access."
		setAuto = ` with permissions = "auto"`
		setFull = ` with permissions = "full"`
	)
	type want struct{ unset, builderUnset, auto, full string } // the value, or an error after a "!"
	for _, tc := range []struct {
		name, adapter string
		want          want
	}{
		{"both", "argv = ['custom', '@access']\naccess = {auto = ['-a'], full = ['-f']}\n", want{"auto", "full", "auto", "full"}},
		{"only auto", "argv = ['custom', '@access']\naccess.auto = ['-a']\n", want{"auto", "auto", "auto", cant + setFull + noFull}},
		{"only full, without arguments", "argv = ['custom', '@access']\naccess.full = []\n", want{"full", "full", cant + setAuto + noAuto, "full"}},
		{"no lists", "argv = ['custom']\n", want{"", cant + noArg + args + "full", cant + setAuto + noArg + args + "auto", cant + setFull + noArg + args + "full"}},
		{"argv without @access", "argv = ['custom']\naccess = {auto = ['-a'], full = ['-f']}\n",
			want{"", cant + noArg, cant + setAuto + noArg, cant + setFull + noArg}},
	} {
		for _, role := range []string{"builder", "explorer", "reviewer"} {
			setup(t, map[string]string{"config.toml": "[harnesses.custom.headless]\n" + tc.adapter +
				"prompt_via = 'stdin'\noutput.format = 'text'\n"}, role+".harness=custom")
			unset := tc.want.unset
			if role == "builder" {
				unset = tc.want.builderUnset
			}
			for _, c := range []struct{ set, want, source string }{
				{"", unset, config.SourceDefault}, {"auto", tc.want.auto, config.SourceFlag}, {"full", tc.want.full, config.SourceFlag},
			} {
				name := fmt.Sprintf("%s: %s with %q", tc.name, role, c.set)
				var sets []string
				if c.set != "" {
					sets = []string{"roles." + role + ".permissions=" + c.set}
				}
				l, err := config.Load(ctx, config.Options{Sets: sets})
				if msg, ok := strings.CutPrefix(c.want, "!"); ok {
					if c.set == "" { // then it's the profile's
						msg = strings.ReplaceAll(msg, "roles.R: ", "profiles.test: the "+role+" ")
					}
					if msg = strings.ReplaceAll(msg, "roles.R", "roles."+role) + " ("; err == nil || !strings.HasPrefix(err.Error(), msg) {
						t.Errorf("%s: error = %v\nwant    %s", name, err, msg)
					}
					continue
				}
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if value, source := l.Permissions(role); value != c.want || source != c.source {
					t.Errorf("%s: %q from %s, want %q from %s", name, value, source, c.want, c.source)
				}
			}
		}
	}
}

func TestDescribePermissions(t *testing.T) {
	setup(t, nil)
	for _, c := range []struct {
		role string
		sets []string
		want string
	}{
		{"reviewer", nil, withAuto},
		{"reviewer", []string{"roles.reviewer.permissions=full"}, withFull},
		{"reviewer", []string{"roles.reviewer.harness=pi"}, withFull + ", since pi doesn't offer auto"},
		{"reviewer", []string{"roles.reviewer.harness=pi", "roles.reviewer.permissions=full"}, withFull},
		{"reviewer", []string{`harnesses.agy.headless.argv=["agy", "-p", "{prompt}"]`}, ", with the permissions that the argv of agy sets"},
		{"explorer", []string{"roles.explorer.harness=agy"}, withAuto},
		{"explorer", []string{"roles.explorer.harness=pi"}, withFull + ", since pi doesn't offer auto"},
		{"builder", []string{"roles.builder.harness=pi"}, withFull},
		{"reviewer", []string{"roles.reviewer.harness=fx"}, withAuto},
		{"explorer", []string{"roles.explorer.harness=fx"}, withAuto},
		{"builder", []string{"roles.builder.harness=fx"}, withFull},
		{"builder", []string{"roles.builder.permissions=auto"}, subagent}, // it has no effect
	} {
		if got := mustLoad(t, c.sets...).DescribeRole(c.role); !strings.HasSuffix(got, c.want) {
			t.Errorf("%s with %q: %s\nwant …%s", c.role, c.sets, got, c.want)
		}
	}
}

// The error lists the settings that make the role a process with that value,
// and a value from one layer meets the harness of another.
func TestPermissionsErrors(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[profiles.p.roles.reviewer]\nharness = 'pi'\n"}, "reviewer.permissions=auto")
	loadErr(t, `profiles.p: the reviewer can't be a separate process with permissions = "auto", since "pi" has no harnesses.pi.headless.access.auto `+
		`(roles.reviewer.permissions = "auto" from profile test; roles.reviewer.harness = "pi" from profile p; roles.coordinator.harness = "claude-code" from profile test)`)

	setup(t, nil)
	for _, role := range []string{"builder", "explorer", "reviewer"} {
		loadErr(t, "roles."+role+`: can't be a separate process with permissions = "auto", since "pi" has no harnesses.pi.headless.access.auto`,
			"roles."+role+".harness=pi", "roles."+role+".permissions=auto")
	}

	// A subagent's permissions don't matter, and an error of the harness isn't repeated for the role.
	setup(t, map[string]string{"config.toml": "[harnesses.claude-code.headless]\nargv = ['claude']\n"})
	mustLoad(t, "roles.builder.permissions=auto")
	for _, argv := range []string{"[]", `["x", "@access"]`} {
		_, err := config.Load(ctx, config.Options{Sets: []string{"roles.builder.harness=x", "harnesses.x.headless.prompt_via=stdin",
			"harnesses.x.headless.output.format=text", "harnesses.x.headless.argv=" + argv}})
		if err == nil || strings.Contains(err.Error(), "roles.builder") {
			t.Errorf("argv %s: %v", argv, err)
		}
	}
}
