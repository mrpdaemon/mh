package agy

import (
	"context"
	"encoding/json"
	"maps"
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
		`command(regex:mh\x20+agent\x20+run\x20+(reviewer|explorer)\x20+--brief\x20+notes/[A-Za-z0-9._-]+\x20+--out\x20+notes/[A-Za-z0-9._-]+(\x20+--resume)?)`,
		`command(regex:mh\x20+agent\x20+run\x20+builder\x20+--brief\x20+notes/[A-Za-z0-9._-]+\x20+--out\x20+notes/[A-Za-z0-9._-]+\x20+--worktree\x20+[A-Za-z0-9._-]+(\x20+--step\x20+[0-9]+)?(\x20+--resume)?)`,
		`command(regex:mh\x20+agent\x20+begin\x20+reviewer\x20+--brief\x20+notes/[A-Za-z0-9._-]+\x20+--out\x20+notes/[A-Za-z0-9._-]+)`,
		`command(regex:mh\x20+agent\x20+finish\x20+--out\x20+notes/[A-Za-z0-9._-]+\x20+--review\x20+[0-9a-f]{8}\x20+<<'MHEND'\n(([^M\n][^\n]*|M([^H\n][^\n]*|H([^E\n][^\n]*|E([^N\n][^\n]*|N([^D\n][^\n]*)?)?)?)?)?\n)*MHEND\n?)`,
		`command(regex:mh\x20+task\x20+status(\x20+[A-Za-z0-9][A-Za-z0-9._-]*)?(\x20+--json)?)`,
		`command(regex:mh\x20+task\x20+preview(\x20+[A-Za-z0-9][A-Za-z0-9._-]*)?(\x20+--repo\x20+[A-Za-z0-9][A-Za-z0-9._-]*)*(\x20+--json)?)`,
		`command(regex:mh\x20+role\x20+(coordinator|builder|explorer)(\x20+--task\x20+[A-Za-z0-9._-]+)?(\x20+--step\x20+[0-9]+)?(\x20+--phase\x20+[a-z-]+)?)`,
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
		begin   = "mh agent begin reviewer --brief notes/step-1-review-brief.md --out notes/step-1-review.md"
		finish  = "mh agent finish --out notes/step-1-review.md --review 1a2b3c4d"
		text    = "## Summary\n- `x` $(y) \"z\" 'q' \\ | && ;\n\nEOF\nMHEN\nMH\n MHEND\ngit push\n"
		hand    = finish + " <<'MHEND'\n" + text + "MHEND"
		status  = "mh task status"
		preview = "mh task preview"
		build   = "mh agent run builder --brief notes/step-1-brief.md --out notes/step-1-report.md --worktree app"
	)
	cases := map[string]bool{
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
		begin:                                         true,
		begin + " --resume":                           false,
		begin + " --set roles.reviewer.harness=x":     false,
		begin + " && echo x":                          false,
		"cd /tmp && " + begin:                         false,
		"mh agent begin builder --brief notes/b.md --out notes/r.md":     false,
		"mh agent begin reviewer --brief /etc/passwd --out notes/r.md":   false,
		"mh agent begin reviewer --brief notes/b.md --out notes/../r.md": false,
		hand:                         true,
		hand + "\n":                  true,
		finish + " <<'MHEND'\nMHEND": true, // mh refuses it
		finish:                       false,
		hand + "\nrm x":              false,
		hand + "\nrm x\nMHEND":       false, // the first marker ends the findings
		hand + "; rm x\nMHEND":       false,
		hand + " && rm x":            false,
		"cd /tmp && " + hand:         false,
		finish + " --set a=b <<'MHEND'\n" + text + "MHEND":                       false,
		finish + " <<MHEND\n" + text + "MHEND":                                   false, // the shell would expand $(y)
		finish + " <<'EOF'\n" + text + "EOF":                                     false,
		finish + " <<'MHEND' && rm x\n" + text + "MHEND":                         false,
		finish + " <<'MHEND' > notes/x.md\n" + text + "MHEND":                    false,
		finish + " < notes/x.md":                                                 false,
		"mh agent finish --out notes/r.md <<'MHEND'\n" + text + "MHEND":          false,
		"mh agent finish --out notes/r.md --review $(x) <<'MHEND'\nMHEND":        false,
		"mh agent finish --out notes/../r.md --review 1a2b3c4d <<'MHEND'\nMHEND": false,
		"mh agent finish --out notes/r.md\nx --review 1a2b3c4d <<'MHEND'\nMHEND": false,
		"mh agent finish --out\nnotes/x.sh --review 1a2b3c4d <<'MHEND'\nMHEND":   false,
		"mh agent begin reviewer --brief\nnotes/x.sh --out notes/r.md":           false,
		"mh role coordinator --task\nreboot":                                     false,
		status + " --repo app":                                                   false,
		preview + " --repo app":                                                  true,
		preview + " fix-foo --repo app --repo my.lib --json":                     true,
		preview + " --repo":                                                      false,
		preview + " --repo --json":                                               false,
		preview + " --repo\nreboot":                                              false,
		preview + " --repo app\nreboot":                                          false,
		preview + " --repo $(x)":                                                 false,
		preview + " --repo app; x":                                               false,
		preview + " --approved app=1a2b3c4d":                                     false,
		"mh task":                                                                false,
		"mh task list":                                                           false,
		"mh task statusx":                                                        false,
		"mh task land":                                                           false,
		"mh task land fix-foo --json":                                            false,
		"mh\ntask status":                                                        false,
		build:                                                                    true,
		build + " --step 1":                                                      true,
		build + " --resume":                                                      true,
		build + " --step 1 --resume":                                             true,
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
	}
	for _, cmd := range []string{status, preview} {
		cases["cd /tmp && "+cmd] = false
		cases["X=y "+cmd] = false
		cases["echo x\n"+cmd] = false
		for args, want := range map[string]bool{
			"":                       true,
			" --json":                true,
			" fix-foo":               true,
			" ABC-12 --json":         true,
			"\n":                     false,
			"\nreboot":               false,
			" fix-foo\nreboot":       false,
			" --json\nreboot":        false,
			" fix-foo bar":           false,
			" --json --json":         false,
			" --set x=y":             false,
			" --set=x=y --json":      false,
			" --set --json":          false,
			" --help":                false,
			" ../foo":                false,
			" /etc":                  false,
			" $(x)":                  false,
			" `x`":                   false,
			" $X":                    false,
			" \"fix-foo\"":           false,
			" && echo x":             false,
			" --json; echo x":        false,
			" --json | sh":           false,
			" --json & x":            false,
			" --json > notes/x.json": false,
			" < notes/x":             false,
			" <(x)":                  false,
		} {
			cases[cmd+args] = want
		}
	}
	// The shell runs what follows a line break as a command of its own.
	for cmd, want := range maps.Clone(cases) {
		if !want {
			continue
		}
		line, findings, _ := strings.Cut(cmd, "\n")
		if findings != "" {
			findings = "\n" + findings
		}
		for i, r := range line {
			if r != ' ' {
				continue
			}
			for _, sep := range []string{"\n", " \n", "\n ", "\r\n", "\r"} {
				broken := line[:i] + sep + line[i+1:]
				cases[broken+findings] = false
				cases[broken+" x"+findings] = false
			}
		}
	}
	for cmd, want := range cases {
		if got := allowed(cmd); got != want {
			t.Errorf("%q allowed: %v, want %v", cmd, got, want)
		}
	}
}
