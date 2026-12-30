package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// askDefault sets every key that a profile can in some role.
const askDefault = `
[profiles.main.roles]
coordinator = { harness = "claude-code", model = "strongest", effort = "high" }
builder = { harness = "agy", model = "neon", effort = "high", permissions = "full" }
explorer = { model = "sonnet", effort = "low" }
reviewer = { harness = "agy", model = "plain", run_as = "process" }
`

// askSetup is profileSetup at a terminal, where claude-code, agy and fx can run roles.
func askSetup(t *testing.T, text string) (configFile, dropIn, stubLog string) {
	t.Helper()
	dropIn = profileSetup(t, text, nil)
	testutil.StubAgent(t, "fx")
	stubLog = testutil.StubAgent(t, "agy")
	models := t.TempDir()
	writeTestFile(t, filepath.Join(models, "agy"), "neon-high\tNeon (High)\nneon-low\tNeon (Low)\nplain\tPlain\n")
	t.Setenv("STUB_MODELS", models)
	setTerminal(t, true)
	return filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml"), dropIn, stubLog
}

// typist gives one answer per question, and calls before with its number first.
type typist struct {
	answers []string
	next    int
	before  func(i int)
}

func (ty *typist) Read(p []byte) (int, error) {
	if ty.next >= len(ty.answers) {
		return 0, io.EOF
	}
	if ty.before != nil {
		ty.before(ty.next)
	}
	ty.next++
	return copy(p, ty.answers[ty.next-1]+"\n"), nil
}

// askProfile runs mh profile new x, which has to need all the answers.
func askProfile(t *testing.T, ty *typist) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = execute("test", []string{"profile", "new", "x"}, ty, &out, &errb)
	if ty.next < len(ty.answers) {
		t.Errorf("answer %d wasn't needed:\n%s%s", ty.next, out.String(), errb.String())
	}
	return code, out.String(), errb.String()
}

// shownRoles returns what mh profile show has for each role: harness, model, effort and run mode.
func shownRoles(t *testing.T, profile string) map[string][4]string {
	t.Helper()
	code, out, errOut := run(t, "profile", "show", profile, "--json")
	var got struct{ Roles map[string]roleJSON }
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != ExitOK {
		t.Fatalf("exit %d, %v\n%s%s", code, err, out, errOut)
	}
	roles := map[string][4]string{}
	for role, r := range got.Roles {
		roles[role] = [4]string{r.Harness, r.Model, r.Effort, r.RunAs}
	}
	return roles
}

// checkShown compares the last table in out with what a task with the profile gets.
func checkShown(t *testing.T, out, profile string) {
	t.Helper()
	tables := strings.Split(out, "  ROLE ")
	rows := strings.Split(tables[len(tables)-1], "\n")
	shown := shownRoles(t, profile)
	for i, role := range config.RoleNames {
		cells := strings.Fields(rows[i+1])
		got := shown[role]
		if cells[0] != role || cells[1] != got[0] {
			t.Errorf("the table has %q, and the profile %q", rows[i+1], got)
		}
		for j, value := range got[1:3] {
			switch cell := cells[j+2]; {
			case cell == "coordinator's" && value == "" && got[3] == config.RunSubagent:
			case cell == "default" && value == "" && got[3] != config.RunSubagent:
			case cell == "-" && value == "":
			case cell == value || cell == "strongest" && value == "opus":
			default:
				t.Errorf("the table has %q, and the profile %q", rows[i+1], got)
			}
		}
	}
}

func TestProfileNewAsks(t *testing.T) {
	const (
		coordinator = "coordinator = { harness = \"claude-code\", model = \"strongest\", effort = \"high\" }\n"
		builder     = "builder = { harness = \"agy\", model = \"neon\", effort = \"high\", permissions = \"full\" }\n"
		explorer    = "explorer = { harness = \"claude-code\", model = \"sonnet\", effort = \"low\" }\n"
		reviewer    = "reviewer = { harness = \"agy\", model = \"plain\", run_as = \"process\" }\n"
	)
	for _, tc := range []struct {
		name    string
		answers []string
		want    string
	}{
		{"nothing changed", []string{""}, coordinator + builder + explorer + reviewer},
		{"one role", []string{"reviewer", "", "neon", "low", ""},
			coordinator + builder + explorer + "reviewer = { harness = \"agy\", model = \"neon\", effort = \"low\", run_as = \"process\" }\n"},
		{"back to what the harness and the coordinator have",
			[]string{"c", "", "none", "1", "b", "claude-code", "", "", "e", "", "none", "", "r", "", "none", ""},
			"coordinator = { harness = \"claude-code\", model = \"\", effort = \"\" }\n" +
				"builder = { harness = \"claude-code\", model = \"\", effort = \"\", permissions = \"full\" }\n" +
				"explorer = { harness = \"claude-code\", model = \"\", effort = \"low\" }\n" +
				"reviewer = { harness = \"agy\", model = \"\", run_as = \"process\" }\n"},
		{"another coordinator, which the explorer follows", []string{"c", "fx", "stub/model", "high", ""},
			"coordinator = { harness = \"fx\", model = \"stub/model\", effort = \"high\" }\n" + builder +
				"explorer = { harness = \"fx\", model = \"\", effort = \"\" }\n" + reviewer},
		{"a reviewer in the coordinator's harness", []string{"r", "claude-code", "opus", "max", ""},
			coordinator + builder + explorer + "reviewer = { harness = \"claude-code\", model = \"opus\", effort = \"max\", run_as = \"process\" }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configFile, dropIn, _ := askSetup(t, mainIsDefault+askDefault)
			before := readTestFile(t, configFile)
			ty := &typist{answers: tc.answers, before: func(int) { wantFile(t, configFile, before) }}
			code, out, errOut := askProfile(t, ty)
			if code != ExitOK || errOut != "" ||
				!strings.HasSuffix(out, "\nEnter to create profile x, or a role to change: created profile x in "+configFile+"\nTo use it: mh task new <name> --profile x\n") {
				t.Errorf("exit %d, stdout\n%s\nstderr\n%s", code, out, errOut)
			}
			wantFile(t, configFile, before+"\n[profiles.x.roles]\n"+tc.want)
			wantFile(t, dropIn, mainIsDefault+askDefault)
			checkShown(t, out, "x")
		})
	}
}

// The profile doesn't follow the default one, which it's a copy of here, in the keys that
// either of them had.
func TestProfileNewAsksKeepsRoles(t *testing.T) {
	askSetup(t, mainIsDefault+askDefault)
	if code, out, errOut := askProfile(t, &typist{answers: []string{""}}); code != ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	before := shownRoles(t, "x")
	if main := shownRoles(t, "main"); len(before) != 4 || !equalRoles(before, main) {
		t.Errorf("x runs on %v, and main on %v", before, main)
	}
	if code, _, errOut := run(t, "profile", "set", "main", "--reviewer", "claude-code,opus", "--role", "builder.harness=claude-code",
		"--role", "builder.model=haiku", "--explorer", "agy,plain", "--unset", "explorer"); code != ExitOK {
		t.Fatal(errOut)
	}
	if after := shownRoles(t, "x"); !equalRoles(before, after) {
		t.Errorf("after a change of main, x runs on %v, and before on %v", after, before)
	}
}

func equalRoles(a, b map[string][4]string) bool {
	for _, role := range config.RoleNames {
		if a[role] != b[role] {
			return false
		}
	}
	return true
}

// Without a default profile, the table starts with what mh init proposes.
func TestProfileNewAsksWithoutDefault(t *testing.T) {
	configFile, _, _ := askSetup(t, askDefault)
	before := readTestFile(t, configFile)
	code, out, errOut := askProfile(t, &typist{answers: []string{"e", "", "haiku", "", ""}})
	if code != ExitOK || errOut != "" || !strings.HasSuffix(out, "\nThe config has no default profile yet. To make it this one: mh profile default x\n") {
		t.Errorf("exit %d, stdout\n%s\nstderr\n%s", code, out, errOut)
	}
	wantFile(t, configFile, before+"\n[profiles.x.roles]\ncoordinator = { harness = \"claude-code\" }\nbuilder = { harness = \"claude-code\" }\n"+
		"explorer = { harness = \"claude-code\", model = \"haiku\" }\nreviewer = { harness = \"agy\" }\n")
	if code, _, errOut := run(t, "profile", "default", "x"); code != ExitOK {
		t.Fatal(errOut)
	}
	checkShown(t, out, "x")
}

func TestProfileNewAsksRefused(t *testing.T) {
	t.Run("a harness that the config rules out", func(t *testing.T) {
		configFile, _, _ := askSetup(t, mainIsDefault+strings.Replace(askDefault, `model = "sonnet"`, `model = "sonnet", run_as = "subagent"`, 1))
		before := readTestFile(t, configFile)
		code, out, _ := askProfile(t, &typist{answers: []string{"e"}})
		if code != ExitFailure || !strings.Contains(out, "only claude-code can run the explorer here\n") {
			t.Errorf("exit %d, stdout\n%s", code, out)
		}
		wantFile(t, configFile, before)
	})
	t.Run("a change", func(t *testing.T) {
		configFile, dropIn, _ := askSetup(t, mainIsDefault+askDefault)
		before := readTestFile(t, configFile)
		// The last answer about the role meets a config that has become invalid.
		ty := &typist{answers: []string{"r", "", "neon", "low", ""}}
		ty.before = func(i int) {
			wantFile(t, configFile, before)
			text := mainIsDefault + askDefault
			if i == 3 {
				text += "[profiles.other.roles]\nbuilder = { harness = \"gone\" }\n"
			}
			writeTestFile(t, dropIn, text)
		}
		code, out, errOut := askProfile(t, ty)
		if code != ExitOK || !strings.Contains(out, "  the reviewer stays as it was: ") || !strings.Contains(out, `no harness named "gone"`) {
			t.Errorf("exit %d, stdout\n%s\nstderr\n%s", code, out, errOut)
		}
		checkShown(t, out, "x")
		if got := shownRoles(t, "x")["reviewer"]; got[1] != "plain" {
			t.Errorf("the reviewer runs on %v", got)
		}
	})
}

// Each of these stops without a change, and the ones about the config or the name before
// mh runs any harness.
func TestProfileNewAsksErrors(t *testing.T) {
	for _, tc := range []struct {
		name, config, profile string
		answers               []string
		want                  string
		asks                  bool
	}{
		{name: "no answer", profile: "x", want: "mh: the input ended before the last answer (nothing was changed)\n", asks: true},
		{name: "an end in the middle", profile: "x", answers: []string{"b", "fx"}, want: "mh: the input ended before the last answer (nothing was changed)\n", asks: true},
		{name: "a taken name", profile: "main", want: "mh: profile \"main\" already exists, in "},
		{name: "an invalid name", profile: "a.b", want: "mh: invalid profile name \"a.b\"; use letters, digits, '-' and '_' (nothing was changed)\n"},
		{name: "an invalid config", config: "[profiles.other.roles]\nbuilder = { harness = \"gone\" }\n", profile: "x",
			want: "mh: invalid config (nothing was changed):\nprofiles.other.roles.builder.harness (from "},
		{name: "a file that isn't TOML", config: "= x\n", profile: "x", want: "mh: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configFile, dropIn, stubLog := askSetup(t, mainIsDefault+askDefault+tc.config)
			before := readTestFile(t, configFile)
			var out, errb bytes.Buffer
			code := execute("test", []string{"profile", "new", tc.profile}, &typist{answers: tc.answers}, &out, &errb)
			if code != ExitFailure || !strings.HasPrefix(errb.String(), tc.want) || !strings.Contains(errb.String(), "(nothing was changed)") {
				t.Errorf("exit %d, stdout\n%s\nstderr\n%s", code, out.String(), errb.String())
			}
			if tc.name == "an invalid config" && !strings.HasSuffix(errb.String(), "\nfix these, or create the profile with flags: --coordinator, --builder, --explorer, --reviewer, --role or --from\n") {
				t.Errorf("stderr\n%s", errb.String())
			}
			if _, err := os.Stat(stubLog); (err == nil) != tc.asks || (out.Len() > 0) != tc.asks {
				t.Errorf("asks: want %v, stdout\n%s\nthe harnesses' log: %v", tc.asks, out.String(), err)
			}
			wantFile(t, configFile, before)
			wantFile(t, dropIn, mainIsDefault+askDefault+tc.config)
		})
	}
}
