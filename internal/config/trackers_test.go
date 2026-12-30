package config_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

const builtinPattern = "[A-Z][A-Z0-9]+-[0-9]+"

func TestTrackers(t *testing.T) {
	e := setup(t, map[string]string{
		"config.toml": `
[tracker]
kind = "linear"
default_team = "ABC"
id_pattern = "ABC-[0-9]+"
url_template = "https://linear.app/<ws>/issue/{id}"
[trackers.work]
kind = "linear"
id_pattern = "XYZ-[0-9]+"
[trackers.github]
[repos.app]
tracker = "github"
[repos.lib]
`,
		"config.d/more.toml": "[trackers.work]\ndefault_team = \"XYZ\"\n[repos.lib]\ntracker = \"default\"\n",
	})
	l := mustLoad(t, "trackers.a.kind=linear", "trackers.gh.kind=github", "trackers.gh.default_repo=acme/app", "tracker.default_repo=acme/lib")
	c := l.Config
	if got, want := c.TrackerNames(), []string{"default", "a", "gh", "github", "work"}; !slices.Equal(got, want) {
		t.Errorf("names = %q, want %q", got, want)
	}
	own := config.Tracker{Kind: "linear", DefaultTeam: "ABC", IDPattern: "ABC-[0-9]+", URLTemplate: "https://linear.app/<ws>/issue/{id}", DefaultRepo: "acme/lib"}
	for name, want := range map[string]config.Tracker{
		"":        own,
		"default": own,
		"a":       {Kind: "linear", IDPattern: builtinPattern},
		"gh":      {Kind: config.TrackerGitHub, IDPattern: builtinPattern, DefaultRepo: "acme/app"},
		"github":  {Kind: "none", IDPattern: builtinPattern},
		"work":    {Kind: "linear", DefaultTeam: "XYZ", IDPattern: "XYZ-[0-9]+"},
	} {
		if got, ok := c.TrackerNamed(name); !ok || got != want {
			t.Errorf("tracker %q = %+v, %v, want %+v", name, got, ok, want)
		}
	}
	if got, ok := c.TrackerNamed("nope"); ok || got != (config.Tracker{}) {
		t.Errorf("unknown tracker = %+v, %v", got, ok)
	}
	if app, lib := c.Repos["app"].Tracker, c.Repos["lib"].Tracker; app != "github" || lib != "default" {
		t.Errorf("repos' trackers = %q, %q", app, lib)
	}
	for key, want := range map[string]string{
		"trackers.work.kind":         e.ConfigFile,
		"trackers.work.default_team": strings.TrimSuffix(l.ReposFile, "repos.toml") + "more.toml",
		"trackers.work.url_template": config.SourceDefault,
		"trackers.github.id_pattern": config.SourceDefault,
		"trackers.work.default_repo": config.SourceDefault,
		"trackers.gh.default_repo":   config.SourceFlag,
		"trackers.a.kind":            config.SourceFlag,
	} {
		if got := l.Sources[key]; got != want {
			t.Errorf("source of %s = %q, want %q", key, got, want)
		}
	}
}

// Without named trackers, only the repo's own key is printed.
func TestShowWithoutTrackers(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[repos.app]\npath = \"/nonexistent/app\"\n"})
	l := mustLoad(t)
	if got := l.Config.TrackerNames(); !slices.Equal(got, []string{"default"}) {
		t.Errorf("names = %q", got)
	}
	if source := l.Sources["repos.app.tracker"]; l.Config.Repos["app"].Tracker != "" || source != config.SourceDefault {
		t.Errorf("the repo's tracker = %q, from %q", l.Config.Repos["app"].Tracker, source)
	}
	var text, js bytes.Buffer
	if err := errors.Join(l.WriteTOML(&text), l.WriteJSON(&js)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text.String(), "trackers") || strings.Contains(js.String(), "trackers") {
		t.Errorf("trackers in\n%s\n%s", text.String(), js.String())
	}
}

func TestTrackerErrors(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[tracker]\nkind = \"linear\"\n[repos.app]\npath = \"/nonexistent/app\"\n"})
	for _, tt := range []struct{ set, want string }{
		{"trackers.x.kind=jira", `trackers.x.kind (from --set): "jira" must be one of none, linear, github`},
		{"trackers.x.id_pattern=[A-", `trackers.x.id_pattern (from --set): invalid regular expression "[A-"`},
		{"trackers.x.id_pattern=", `trackers.x.id_pattern (from --set): invalid regular expression ""`},
		{"trackers.x.url_template=https://x/{issue}", "trackers.x.url_template (from --set): unknown variable {issue}; allowed: {id}"},
		{"trackers.x.url_template=https://x/issues", "trackers.x.url_template (from --set): must contain {id}"},
		{"tracker.default_repo=app", `tracker.default_repo (from --set): "app" is not a GitHub repo as owner/repo`},
		{"trackers.x.default_repo=https://github.com/acme/app", `trackers.x.default_repo (from --set): "https://github.com/acme/app" is not a GitHub repo as owner/repo`},
		{`trackers."my.x".kind=jira`, `trackers."my.x".kind (from --set): "jira"`},
		{"trackers.-x.kind=none", "trackers.-x (from --set): invalid tracker name; use letters, digits, '.', '_' and '-'"},
		{`trackers."".kind=none`, `trackers."" (from --set): invalid tracker name`},
		{"trackers.default.kind=none", `trackers.default (from --set): the name is reserved: "default" stands for [tracker]`},
		{"repos.app.tracker=x", `repos.app.tracker (from --set): no tracker named "x"; the config has default`},
	} {
		l, err := config.Load(ctx, config.Options{Sets: []string{tt.set}})
		if err == nil || !strings.HasPrefix(err.Error(), tt.want) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: error = %v, want only %q", tt.set, err, tt.want)
			continue
		}
		// The config still comes back, and "default" stays [tracker].
		if tracker, ok := l.Config.TrackerNamed("default"); !ok || tracker.Kind != "linear" || slices.Contains(l.Config.TrackerNames()[1:], "default") {
			t.Errorf("%s: default tracker = %+v, %v of %q", tt.set, tracker, ok, l.Config.TrackerNames())
		}
	}
	loadErr(t, `no tracker named "z"; the config has default, x, y`, "trackers.y.kind=none", "trackers.x.kind=none", "repos.app.tracker=z")
}

func TestValidIssueRepo(t *testing.T) {
	for in, want := range map[string]bool{
		"acme/app":              true,
		"Acme-1/My_app.Service": true,
		"acme/.github":          true,
		"":                      false,
		"acme":                  false,
		"acme/":                 false,
		"/app":                  false,
		"acme/.":                false,
		"acme/..":               false,
		"-acme/app":             false,
		"ac_me/app":             false,
		"acme/app/lib":          false,
		"acme/app#12":           false,
		"acme/app\n":            false,
		" acme/app":             false,
		"github.com/acme/app":   false,
	} {
		if got := config.ValidIssueRepo(in); got != want {
			t.Errorf("ValidIssueRepo(%q) = %v, want %v", in, got, want)
		}
	}
}
