package agy

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// The README's agy example has to load, and to allow only what it says.
func TestReadmeExample(t *testing.T) {
	readme, err := os.ReadFile("../../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(readme), "\n### Coordinators in agy\n")
	_, rest, _ := strings.Cut(section, "```toml\n")
	example, _, ok := strings.Cut(rest, "```\n")
	if !ok {
		t.Fatal("the README has no agy example")
	}
	e := testutil.Env(t)
	if err := os.WriteFile(e.ConfigFile, []byte(example), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil || len(l.Warnings) > 0 || l.Config.Profiles["agy"] == nil {
		t.Fatalf("loading the example: %v, %v", err, l.Warnings)
	}

	args := l.Config.Harnesses[config.HarnessAgy].LaunchArgs
	if len(args) != 4 || !slices.Equal(args[:3], []string{"--mode", "auto", "--settings"}) {
		t.Fatalf("launch_args = %q", args)
	}
	var settings struct{ Permissions struct{ Allow []string } }
	if err := json.Unmarshal([]byte(args[3]), &settings); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`command(regex:mh\s+agent\s+run\s+(reviewer|explorer)\s+--brief\s+notes/[A-Za-z0-9._-]+\s+--out\s+notes/[A-Za-z0-9._-]+(\s+--resume)?)`,
		`command(regex:mh\s+agent\s+run\s+builder\s+--brief\s+notes/[A-Za-z0-9._-]+\s+--out\s+notes/[A-Za-z0-9._-]+\s+--worktree\s+[A-Za-z0-9._-]+(\s+--step\s+[0-9]+)?(\s+--resume)?)`,
		`command(regex:mh\s+role\s+(coordinator|builder|explorer)(\s+--task\s+[A-Za-z0-9._-]+)?(\s+--step\s+[0-9]+)?(\s+--phase\s+[a-z-]+)?)`,
	}
	if !slices.Equal(settings.Permissions.Allow, want) {
		t.Fatalf("rules = %q\nwant %q", settings.Permissions.Allow, want)
	}

	// Without plain spaces, agy matches a pattern against the whole command.
	allowed := func(cmd string) bool {
		return slices.ContainsFunc(want, func(rule string) bool {
			pattern := strings.TrimSuffix(strings.TrimPrefix(rule, "command(regex:"), ")")
			return !strings.Contains(pattern, " ") && regexp.MustCompile("^(?:"+pattern+")$").MatchString(cmd)
		})
	}
	const (
		review  = "mh agent run reviewer --brief notes/step-1-review-brief.md --out notes/step-1-review.md"
		explore = "mh agent run explorer --brief notes/auth-brief.md --out notes/auth-report.md"
		build   = "mh agent run builder --brief notes/step-1-brief.md --out notes/step-1-report.md --worktree app"
	)
	for cmd, want := range map[string]bool{
		review:               true,
		review + " --resume": true,
		review + " --set roles.reviewer.timeout=29m":  false,
		review + " && echo x":                         false,
		"cd /tmp && " + review:                        false,
		explore:                                       true,
		explore + " --resume":                         true,
		explore + " --worktree app":                   false,
		explore + " --step 1":                         false,
		explore + " --set roles.explorer.timeout=29m": false,
		explore + " && echo x":                        false,
		"cd /tmp && " + explore:                       false,
		build:                                         true,
		build + " --step 1":                           true,
		build + " --resume":                           true,
		build + " --step 1 --resume":                  true,
		"mh agent run builder --brief notes/step-1-brief.md --out notes/step-1-report.md":          false,
		"mh agent run builder --brief notes/step-1-brief.md --out notes/step-1-report.md --step 1": false,
		build + "/ --step 1":                                           false,
		build + " --resume --step 1":                                   false,
		build + " --set roles.builder.permissions=auto":                false,
		build + " && echo x":                                           false,
		"cd /tmp && " + build:                                          false,
		"mh role coordinator":                                          true,
		"mh role coordinator --phase implementing":                     true,
		"mh role coordinator --task fix-foo --phase awaiting-approval": true,
		"mh role coordinator --phase all --set x=y":                    false,
		"mh role builder --task fix-foo --step 2":                      true,
		"mh role explorer --task fix-foo":                              true,
		"mh role coordinator --set x=y":                                false,
		"mh task delete fix-foo":                                       false,
	} {
		if got := allowed(cmd); got != want {
			t.Errorf("%q allowed: %v, want %v", cmd, got, want)
		}
	}
}
