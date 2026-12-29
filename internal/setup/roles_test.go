package setup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/doctor"
)

const (
	changeQ      = "Enter to accept, or a role to change: "
	coordinatorQ = "Coordinator's harness:"
	builderQ     = "Builder's harness:"
	explorerQ    = "Explorer's harness:"
	reviewerQ    = "Reviewer's harness:"
)

// dropIn writes a file in config.d and returns its path.
func (f *fixture) dropIn(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(filepath.Dir(f.reposFile), "mine.toml")
	write(t, path, content)
	return path
}

// wrote compares what follows [roles] in config.toml.
func (f *fixture) wrote(t *testing.T, want string) {
	t.Helper()
	b, err := os.ReadFile(f.ConfigFile)
	_, profile, ok := strings.Cut(string(b), "[roles]\nprofile = \"default\"\n")
	if err != nil || !ok || profile != want {
		t.Errorf("config.toml: %v\n%s\nwant after the default profile's name:\n%s", err, b, want)
	}
	load(t)
}

func lacks(t *testing.T, out string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(out, text) {
			t.Errorf("the output has %q:\n%s", text, out)
		}
	}
}

func menuOf(title string, lines ...string) string {
	var b strings.Builder
	b.WriteString(title + ":\n")
	for i, line := range lines {
		fmt.Fprintf(&b, "  %d) %s\n", i+1, line)
	}
	return b.String()
}

// profileOf is a profile whose roles have only a harness, if any.
func profileOf(coordinator, builder, explorer, reviewer string) string {
	var b strings.Builder
	b.WriteString("\n[profiles.default.roles]\n")
	for _, r := range [][2]string{{"coordinator", coordinator}, {"builder", builder}, {"explorer", explorer}, {"reviewer", reviewer}} {
		if r[1] != "" {
			fmt.Fprintf(&b, "%s = { harness = %q }\n", r[0], r[1])
		}
	}
	return b.String()
}

func TestDefaultHarnesses(t *testing.T) {
	const alone = "check, not independent\n"
	for _, tc := range []struct {
		path                  []string
		coordinator, reviewer string
		note                  string
	}{
		{[]string{"claude"}, "claude-code", "claude-code", alone},
		{[]string{"agy"}, "agy", "agy", alone},
		{[]string{"fx"}, "fx", "fx", "so it defaults to fx. fx is experimental as a coordinator"},
		{[]string{"pi"}, "pi", "pi", "so it defaults to pi. pi never asks before it acts"},
		{[]string{"claude", "agy"}, "claude-code", "agy", "  independent check\n"},
		{[]string{"claude", "fx"}, "claude-code", "fx", "mh has no read-only arguments for fx"},
		{[]string{"agy", "fx"}, "agy", "fx", ""},
		{[]string{"fx", "pi"}, "pi", "fx", "so it defaults to pi"},
		// pi offers only full permissions, so it's never the reviewer's default.
		{[]string{"claude", "pi"}, "claude-code", "claude-code", alone},
		{[]string{"claude", "agy", "fx", "pi"}, "claude-code", "agy", ""},
	} {
		for _, yes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, yes %v", strings.Join(tc.path, ","), yes), func(t *testing.T) {
				f := newFixture(t)
				f.path = append(tc.path, "tmux")
				var out string
				if yes {
					out = f.mustRun(t, true)
					lacks(t, out, "1) ")
				} else {
					out = f.mustAnswer(t, nil)
					lacks(t, out, "'s harness:", "'s model in")
					if n := strings.Count(out, changeQ); n != 1 {
						t.Errorf("asked %d times:\n%s", n, out)
					}
				}
				contains(t, out, tc.note)
				if tc.coordinator == "claude-code" || tc.coordinator == "agy" {
					lacks(t, out, "never asks", "experimental as")
				}
				f.wrote(t, profileOf(tc.coordinator, "", "", tc.reviewer))
			})
		}
	}
}

// TestDoctorAccepts runs mh doctor on what --yes writes with a single harness.
func TestDoctorAccepts(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"claude", "agy", "fx", "pi"} {
		t.Run(command, func(t *testing.T) {
			f := newFixture(t)
			f.path = []string{command}
			f.withoutTmux = true
			f.mustRun(t, true)
			if err := os.Symlink(git, filepath.Join(f.bin, "git")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", f.bin)
			groups := map[string]int{}
			for _, finding := range doctor.Run(context.Background(), doctor.Options{Version: "1", Config: config.Options{FilesOnly: true}, ManagedDir: t.TempDir()}) {
				groups[finding.Group]++
				if slices.Contains([]string{"config", "tools", "roles"}, finding.Group) && finding.Status != "ok" {
					t.Errorf("%+v", finding)
				}
			}
			if groups["config"] == 0 || groups["tools"] < 2 || groups["roles"] < 4 {
				t.Errorf("findings: %v", groups)
			}
		})
	}
}

func TestNoHarness(t *testing.T) {
	for _, tc := range []struct {
		name  string
		path  []string
		wants []string
	}{
		{"none", nil, []string{"agy isn't on PATH", "claude isn't on PATH", "fx isn't on PATH", "pi isn't on PATH"}},
		{"its list fails", []string{"agy"}, []string{"agy models failed: exit status 1: Error: timed out", "claude isn't on PATH"}},
		{"not a coordinator's", []string{"myagent"}, []string{"claude isn't on PATH"}},
	} {
		for _, yes := range []bool{true, false} {
			for _, exists := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, yes %v, config %v", tc.name, yes, exists), func(t *testing.T) {
					f := newFixture(t)
					f.path = append(tc.path, "tmux")
					f.broken["agy"] = "echo Fetching… >&2; echo 'Error: timed out' >&2; exit 1"
					f.dropIn(t, "[harnesses.myagent.headless]\nargv = [\"myagent\", \"{prompt}\"]\nprompt_via = \"arg\"\noutput.format = \"text\"\n")
					config := ""
					if exists {
						config = "# mine\n"
						write(t, f.ConfigFile, config)
					}
					out, err := f.run(yes, enter(questions)...)
					if err == nil || !strings.HasSuffix(err.Error(), "; nothing was written") {
						t.Fatalf("err = %v\n%s", err, out)
					}
					contains(t, err.Error(), append(tc.wants, "no harness that can run the coordinator is usable", "correct what's wrong, then run mh init again; nothing")...)
					lacks(t, out, "Code folder")
					check(t, f.ConfigFile, config)
				})
			}
		}
	}
}

// A harness whose models can't be read isn't a choice, and init says why.
func TestUnreadableList(t *testing.T) {
	f := newFixture(t)
	f.path = append(f.path, "pi")
	f.broken["agy"] = "echo 'Error: timed out' >&2; exit 1"
	f.broken["pi"] = "echo 'Warning: old settings' >&2; echo 'No models available. Use /login'"
	out := f.mustAnswer(t, answers{changeQ: {"reviewer", "coordinator"}})
	contains(t, out, "reading agy's models…\n  left out agy: agy models failed: exit status 1: Error: timed out\n",
		// pi's own message is hidden by the warning, so the hint has to help.
		"left out pi: pi --list-models --no-approve printed no table with the columns provider, model: Warning: old settings\n"+
			"  pi may need a login; to see all that it says, run: pi --list-models --no-approve\n",
		"  only claude-code can run the reviewer here\n", "  only claude-code can run the coordinator here\n", "check, not independent")
	lacks(t, out, reviewerQ, coordinatorQ, ") agy", "reading claude-code's", "reading fx's")
	f.wrote(t, profileOf("claude-code", "", "", "claude-code"))
}

func TestChooseHarnesses(t *testing.T) {
	const myagent = "[harnesses.myagent.headless]\nargv = [\"myagent\", \"@access\", \"{prompt}\"]\naccess.full = []\nprompt_via = \"arg\"\noutput.format = \"text\"\n"
	all := []string{"agy", "claude-code", "fx", "myagent", "pi"}
	for _, tc := range []struct {
		name, dropIn string
		answers      answers
		want         string
		menus        []string
		lacks        string
	}{
		{
			name: "others", answers: answers{changeQ: {"BUILD", "3", "r", "coordinator"}, builderQ: {"nope", "agy"}, explorerQ: {"4"}, reviewerQ: {"pi"}},
			want: profileOf("claude-code", "agy", "myagent", "pi"),
			menus: []string{menuOf("Coordinator's harness", "agy", "claude-code", "fx (experimental)", "pi"), menuOf("Builder's harness", all...),
				menuOf("Explorer's harness", all...), menuOf("Reviewer's harness", all...), `"nope" isn't in the list`},
		},
		{
			name: "the coordinator's by name", answers: answers{changeQ: {"c", "b", "e", "r"}, coordinatorQ: {"agy"}, builderQ: {"claude-code"}, explorerQ: {"agy"}, reviewerQ: {"claude-code"}},
			want: profileOf("agy", "claude-code", "", "claude-code"), lacks: "mh install",
		},
		{
			name: "fx coordinator", answers: answers{changeQ: {"1"}, coordinatorQ: {"3"}}, want: profileOf("fx", "", "", "agy"), lacks: "defaults to fx",
		},
		{
			name: "only as a subagent", dropIn: "[roles.builder]\nrun_as = \"subagent\"\n", answers: answers{changeQ: {"coordinator", "builder"}},
			want: profileOf("claude-code", "", "", "agy"), lacks: builderQ,
			menus: []string{menuOf("Coordinator's harness", "agy", "claude-code", "fx (experimental)"),
				"left out pi for the coordinator: profiles.default: the builder can't be a subagent, since \"pi\" has none",
				"only claude-code can run the builder here"},
		},
		{
			name:    "a harness that doesn't say what a builder may do",
			dropIn:  "[harnesses.zagent.headless]\nargv = [\"zagent\", \"{prompt}\"]\nprompt_via = \"arg\"\noutput.format = \"text\"\n",
			answers: answers{changeQ: {"builder", "explorer"}},
			want:    profileOf("claude-code", "", "", "agy"),
			menus:   []string{menuOf("Builder's harness", all...), menuOf("Explorer's harness", append(slices.Clone(all), "zagent")...)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "fx", "pi", "myagent", "zagent")
			f.dropIn(t, myagent+tc.dropIn)
			out := f.mustAnswer(t, tc.answers)
			contains(t, out, tc.menus...)
			if tc.lacks != "" {
				lacks(t, out, tc.lacks)
			}
			want := tc.want
			if strings.HasPrefix(tc.dropIn, "[roles.builder]") {
				want = strings.Replace(want, "\nreviewer", "\nbuilder = { run_as = \"subagent\" }\nreviewer", 1)
			}
			f.wrote(t, want)
		})
	}
}

// The models that a role is offered depend on its harness and on how it runs.
func TestModels(t *testing.T) {
	const follows = "the coordinator's model"
	for _, tc := range []struct {
		name    string
		answers answers
		wants   []string
		profile string
		lacks   []string
	}{
		{
			name: "Claude Code",
			answers: answers{
				changeQ:               {"coordinator", "builder", "explorer", "reviewer"},
				"Coordinator's model": {"9", "opsu", "claude-opus-5-5"}, "Coordinator's effort": {"max"},
				"Builder's model": {"3"}, "Builder's effort": {"3"}, "Explorer's model": {"haiku"}, "Reviewer's model": {"1"},
			},
			wants: []string{
				menuOf("Coordinator's model in claude-code", "claude-code's default", "opus", "sonnet", "haiku", "fable") +
					"Number or name, or Enter for claude-code's default: ",
				menuOf("Coordinator's effort with claude-opus-5-5", "claude-code's default", "low", "medium", "high", "xhigh", "max"),
				menuOf("Builder's model in claude-code", follows, "opus", "sonnet", "haiku", "fable"),
				menuOf("Builder's effort with sonnet", "the coordinator's effort", "low", "medium", "high", "xhigh", "max"),
				menuOf("Reviewer's model in agy", "agy's default", "gemini-4-neon  Gemini Neon"),
				"there's no number 9 in the list", `claude-code doesn't list a model "opsu"`,
			},
			profile: "[profiles.default.roles]\ncoordinator = { harness = \"claude-code\", model = \"claude-opus-5-5\", effort = \"max\" }\n" +
				"builder = { model = \"sonnet\", effort = \"medium\" }\nexplorer = { model = \"haiku\" }\n" +
				"reviewer = { harness = \"agy\" }\n",
			lacks: []string{"Reviewer's effort"},
		},
		{
			name:    "agy, whose IDs have the effort in them",
			answers: answers{changeQ: {"reviewer"}, reviewerQ: {"agy"}, "Reviewer's model": {"gemini-4-neon"}, "Reviewer's effort": {"", "max", "high"}},
			wants: []string{
				menuOf("Reviewer's effort with gemini-4-neon", "low", "high") + "Number or name: ",
				"this has no default", `"max" isn't in the list`,
				"\n  reviewer     agy          gemini-4-neon  high           independent check\n",
			},
			profile: "[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\n" +
				"reviewer = { harness = \"agy\", model = \"gemini-4-neon\", effort = \"high\" }\n",
			lacks: []string{"gemini-4-neon-high", "Coordinator's", "Builder's", "Explorer's"},
		},
		{
			name: "agy, changed again",
			answers: answers{changeQ: {"reviewer", "reviewer", "reviewer"}, "Reviewer's model": {"gemini neon", "", "1"},
				"Reviewer's effort": {"high", "1"}},
			wants: []string{
				"Number or name, or Enter for gemini-4-neon: ", menuOf("Reviewer's effort with gemini-4-neon", "low", "high") + "Number or name, or Enter for high: ",
				`  the reviewer's effort "low" is dropped: it isn't known to work in agy` + "\n",
			},
			profile: "[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nreviewer = { harness = \"agy\" }\n",
		},
		{
			name: "agy coordinator, with an ID as agy prints it",
			answers: answers{changeQ: {"coordinator", "builder"}, coordinatorQ: {"agy"}, "Coordinator's model": {"neon"}, `Models that match "neon"`: {"gemini-4-neon-low"},
				"Builder's model": {"gemini-4-neon-low", "pro"}},
			wants: []string{
				menuOf("Builder's model in agy", follows, "flash_lite", "flash", "pro"),
				menuOf(`Models that match "neon"`, "gemini-4-neon  Gemini Neon"),
				`"gemini-4-neon-low" isn't a model agy subagents take`,
				"\n  coordinator  agy          gemini-4-neon-low  -        leads and talks to you\n  builder      agy          coordinator's      -        writes the code\n",
			},
			profile: "[profiles.default.roles]\ncoordinator = { harness = \"agy\", model = \"gemini-4-neon-low\" }\n" +
				"builder = { model = \"pro\" }\n" +
				"reviewer = { harness = \"claude-code\" }\n",
			lacks: []string{"Coordinator's effort", "Builder's effort"},
		},
		{
			name: "fx, whose efforts are each model's",
			answers: answers{changeQ: {"coordinator", "builder", "explorer"}, coordinatorQ: {"fx"},
				"Coordinator's model": {"Claude sonnet"}, `Models that match "Claude sonnet"`: {"1"}, "Coordinator's effort": {"max", "high"},
				"Builder's model": {"example/some"}, "Builder's effort": {"none"}, "Explorer's model": {"example/plain"}},
			wants: []string{
				menuOf("Coordinator's effort with anthropic/claude-sonnet-5.6", "fx's default", "low", "high"), `"max" isn't in the list`,
				menuOf("Builder's effort with example/some", "the coordinator's effort", "none", "high"),
				"\n  explorer     fx       example/plain                -        reads code for others\n",
			},
			profile: "[profiles.default.roles]\ncoordinator = { harness = \"fx\", model = \"anthropic/claude-sonnet-5.6\", effort = \"high\" }\n" +
				"builder = { model = \"example/some\", effort = \"none\" }\nexplorer = { model = \"example/plain\" }\n" +
				"reviewer = { harness = \"agy\" }\n",
			lacks: []string{"Explorer's effort"},
		},
		{
			name: "fx, from a model with efforts to one without",
			answers: answers{changeQ: {"reviewer", "reviewer"}, reviewerQ: {"fx"}, "Reviewer's model": {"example/some", "example/plain"},
				"Reviewer's effort": {"high"}},
			wants:   []string{`  the reviewer's effort "high" is dropped: it isn't known to work with example/plain` + "\n"},
			profile: "[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nreviewer = { harness = \"fx\", model = \"example/plain\" }\n",
		},
		{
			name: "fx, from a model with efforts to one with others",
			answers: answers{changeQ: {"reviewer", "reviewer"}, reviewerQ: {"fx"}, "Reviewer's model": {"example/some", "anthropic/claude-sonnet-5.6"},
				"Reviewer's effort": {"none", "high"}},
			profile: "[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nreviewer = { harness = \"fx\", model = \"anthropic/claude-sonnet-5.6\", effort = \"high\" }\n",
			lacks:   []string{"is dropped"},
		},
		{
			name: "no model, by the words for it",
			answers: answers{changeQ: {"coordinator", "builder", "reviewer", "coordinator"}, "Coordinator's model": {"default", "none"},
				"Builder's model": {"default"}, "Reviewer's model": {"default"}},
			profile: strings.TrimPrefix(profileOf("claude-code", "", "", "agy"), "\n"),
			lacks:   []string{"doesn't list", "isn't a"},
		},
		{
			name:    "pi, where every role is a process",
			answers: answers{changeQ: {"coordinator", "builder"}, coordinatorQ: {"pi"}, "Builder's model": {"llama.cpp/default"}},
			wants: []string{menuOf("Builder's model in pi", "pi's default", "anthropic/claude-fable-5-2", "llama.cpp/default"),
				menuOf("Builder's effort with llama.cpp/default", "pi's default", "off", "minimal", "low", "medium", "high", "xhigh", "max"),
				"\n  explorer     pi       default  default  reads code for others\n"},
			profile: "[profiles.default.roles]\ncoordinator = { harness = \"pi\" }\nbuilder = { model = \"llama.cpp/default\" }\nreviewer = { harness = \"agy\" }\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "fx", "pi")
			out := f.mustAnswer(t, tc.answers)
			contains(t, out, tc.wants...)
			lacks(t, out, tc.lacks...)
			f.wrote(t, "\n"+tc.profile)
		})
	}
}

// The builder and explorer follow the coordinator to another harness, and a role
// keeps only the model and effort that work where it then runs.
func TestCoordinatorMoves(t *testing.T) {
	for _, tc := range []struct {
		name, dropIn string
		answers      answers
		wants        []string
		profile      string
		lacks        []string
	}{
		{
			name: "to agy",
			answers: answers{
				changeQ: {"builder", "explorer", "reviewer", "coordinator"}, coordinatorQ: {"agy"},
				"Builder's model": {"opus"}, "Builder's effort": {"high"}, "Explorer's model": {"haiku"},
				"Reviewer's model": {"gemini-4-neon"}, "Reviewer's effort": {"high"},
			},
			wants: []string{
				`  the builder's model "opus" is dropped: it doesn't work for a subagent in agy` + "\n",
				`  the builder's effort "high" is dropped: it isn't known to work for a subagent in agy` + "\n",
				`  the reviewer's model "gemini-4-neon" is dropped: it doesn't work for a subagent in agy` + "\n",
				`  the reviewer's effort "high" is dropped`,
				`  the explorer's model "haiku" is dropped`,
				"\n  builder      agy      coordinator's  -        writes the code\n", "check, not independent",
			},
			profile: profileOf("agy", "", "", "agy"),
		},
		{
			name:    "to agy, with an explorer elsewhere",
			answers: answers{changeQ: {"explorer", "coordinator"}, coordinatorQ: {"agy"}, explorerQ: {"pi"}, "Explorer's model": {"llama.cpp/default"}, "Explorer's effort": {"off"}},
			profile: "\n[profiles.default.roles]\ncoordinator = { harness = \"agy\" }\nexplorer = { harness = \"pi\", model = \"llama.cpp/default\", effort = \"off\" }\nreviewer = { harness = \"claude-code\" }\n",
			lacks:   []string{"is dropped"},
		},
		{
			name: "to a harness that can't run the builder", dropIn: "[harnesses.pi.headless]\nargv = [\"pi-wrapper\", \"@access\", \"{session}\"]\n",
			answers: answers{changeQ: {"coordinator"}},
			wants:   []string{"left out pi for the coordinator: the builder can't run there too: pi-wrapper isn't on PATH", menuOf("Coordinator's harness", "agy", "claude-code")},
			profile: profileOf("claude-code", "", "", "agy"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "pi")
			if tc.dropIn != "" {
				f.dropIn(t, tc.dropIn)
			}
			out := f.mustAnswer(t, tc.answers)
			contains(t, out, tc.wants...)
			lacks(t, out, tc.lacks...)
			f.wrote(t, tc.profile)
		})
	}
}

// The reviewer's harness is proposed again next to the coordinator's new one, unless
// the user or the config files chose it.
func TestReviewerProposedAgain(t *testing.T) {
	const independent = "  the reviewer moves to claude-code\n\n  ROLE         HARNESS      MODEL          EFFORT\n" +
		"  coordinator  agy          default        default  leads and talks to you\n" +
		"  builder      agy          coordinator's  -        writes the code\n" +
		"  explorer     agy          coordinator's  -        reads code for others\n" +
		"  reviewer     claude-code  default        default  independent check\n"
	for _, tc := range []struct {
		name, dropIn string
		answers      answers
		wants        []string
		profile      string
		stays        bool
	}{
		{
			name:    "to agy",
			answers: answers{changeQ: {"coordinator"}, coordinatorQ: {"agy"}},
			wants:   []string{independent}, profile: profileOf("agy", "", "", "claude-code"),
		},
		{
			name:    "to agy and back",
			answers: answers{changeQ: {"coordinator", "coordinator"}, coordinatorQ: {"agy", "claude-code"}},
			wants:   []string{independent, "  the reviewer moves to agy\n"}, profile: profileOf("claude-code", "", "", "agy"),
		},
		{
			name:    "after a look at the reviewer",
			answers: answers{changeQ: {"reviewer", "coordinator"}, coordinatorQ: {"agy"}},
			wants:   []string{independent}, profile: profileOf("agy", "", "", "claude-code"),
		},
		{
			name: "with a model from the config files", dropIn: "[roles.reviewer]\nmodel = \"gemini-4-neon-low\"\n",
			answers: answers{changeQ: {"coordinator"}, coordinatorQ: {"agy"}},
			wants:   []string{"  the reviewer moves to claude-code, without its model and effort\n"}, profile: profileOf("agy", "", "", "claude-code"),
		},
		{
			name: "a harness from the config files that can't be used", dropIn: "[roles.reviewer]\nharness = \"pi\"\n",
			answers: answers{changeQ: {"coordinator"}, coordinatorQ: {"agy"}},
			wants:   []string{"can't move into the default profile: pi isn't on PATH", independent}, profile: profileOf("agy", "", "", "claude-code"),
		},
		{
			name:    "changed by the user",
			answers: answers{changeQ: {"reviewer", "coordinator"}, "Reviewer's model": {"gemini-4-neon"}, "Reviewer's effort": {"high"}, coordinatorQ: {"agy"}},
			wants:   []string{"check, not independent"}, profile: profileOf("agy", "", "", "agy"), stays: true,
		},
		{
			name: "set in the config files", dropIn: "[roles.reviewer]\nharness = \"agy\"\n",
			answers: answers{changeQ: {"coordinator"}, coordinatorQ: {"agy"}},
			wants:   []string{"check, not independent"}, profile: profileOf("agy", "", "", "agy"), stays: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.dropIn != "" {
				f.dropIn(t, tc.dropIn)
			}
			out := f.mustAnswer(t, tc.answers)
			contains(t, out, tc.wants...)
			if tc.stays {
				lacks(t, out, "the reviewer moves")
			}
			f.wrote(t, tc.profile)
		})
	}

	t.Run("refused with the coordinator", func(t *testing.T) {
		f := newFixture(t)
		r := f.alone(t, "coordinator\nagy\ngemini-4-neon\nhigh\n\n", new(bytes.Buffer))
		if err := r.Find(t.Context()); err != nil {
			t.Fatal(err)
		}
		r.Check = func(_ context.Context, _ string, roles config.RoleOverrides) error {
			if roles["coordinator"]["model"] != "" {
				return errors.New("not with a model")
			}
			return nil
		}
		roles, err := r.Propose(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Ask(t.Context(), roles)
		if err != nil || !reflect.DeepEqual(got, roles) {
			t.Errorf("%v, %v, want %v", got, err, roles)
		}
	})
}

// A change that the whole config doesn't allow leaves the roles as they were.
func TestRefusedChange(t *testing.T) {
	f := newFixture(t)
	f.dropIn(t, "[roles.builder]\nrun_as = \"process\"\n[profiles.quick.roles]\nbuilder.run_as = \"subagent\"\n")
	out := f.mustAnswer(t, answers{
		changeQ: {"reviewer", "builder", "x", "5"}, "Reviewer's model": {"gemini-4-neon"}, "Reviewer's effort": {"low"}, "Builder's model": {"opus[1m]"},
	})
	contains(t, out, `  the builder stays as it was: profiles.quick: the builder can't be a subagent, since its model "opus[1m]"`,
		`"x" isn't a role; answer with one of coordinator, builder, explorer, reviewer`, `"5" isn't a role`)
	lacks(t, out, "is dropped")
	f.wrote(t, "\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nbuilder = { run_as = \"process\" }\nreviewer = { harness = \"agy\", model = \"gemini-4-neon\", effort = \"low\" }\n")
}

// A harness that another profile rules out for the coordinator, whatever its model, isn't offered.
func TestCoordinatorNextToAProfile(t *testing.T) {
	f := newFixture(t)
	f.dropIn(t, "[profiles.quick.roles]\nbuilder.model = \"haiku\"\n")
	out := f.mustAnswer(t, answers{changeQ: {"coordinator"}})
	contains(t, out, `  left out agy for the coordinator: profiles.quick: the builder can't be a subagent, since its model "haiku"`,
		"  only claude-code can run the coordinator here\n")
	lacks(t, out, coordinatorQ, "stays as it was")
	f.wrote(t, profileOf("claude-code", "", "", "agy"))
}

// alone returns the questions about the roles without the rest of the wizard.
func (f *fixture) alone(t *testing.T, in string, out io.Writer) *Roles {
	t.Helper()
	l, err := config.Load(t.Context(), config.Options{AllowNoProfile: true})
	if err != nil {
		t.Fatal(err)
	}
	return &Roles{
		Prompter: Prompter{In: bufio.NewReader(strings.NewReader(in)), Out: out},
		LookPath: f.lookPath, Loaded: l, Width: 80,
		Check: func(context.Context, string, config.RoleOverrides) error { return nil },
	}
}

// Roles works without the rest of the wizard, and again with what it returned.
func TestRolesAlone(t *testing.T) {
	f := newFixture(t)
	var out bytes.Buffer
	r := f.alone(t, "reviewer\n\n2\nhigh\n\n"+"builder\n\nopus\n\n\n"+"reviewer\nclaude-code\n\n\n\n", &out)
	f.path = nil
	if err := r.Find(t.Context()); err == nil || !strings.HasSuffix(err.Error(), "or correct what's wrong") || strings.Contains(err.Error(), "mh init") {
		t.Errorf("without a harness: %v", err)
	}
	f.path = []string{"claude", "agy"}
	if err := r.Find(t.Context()); err != nil {
		t.Fatal(err)
	}
	roles, err := r.Propose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	neon := map[string]string{"harness": "agy", "model": "gemini-4-neon", "effort": "high"}
	claude := map[string]string{"harness": "claude-code"}
	for i, want := range []config.RoleOverrides{
		{"coordinator": claude, "reviewer": neon},
		{"coordinator": claude, "builder": {"model": "opus"}, "reviewer": neon},
		{"coordinator": claude, "builder": {"model": "opus"}, "reviewer": claude},
	} {
		if roles, err = r.Ask(t.Context(), roles); err != nil || !reflect.DeepEqual(roles, want) {
			t.Fatalf("run %d: %v, %v, want %v\n%s", i, roles, err, want, out.String())
		}
	}
	if _, err := r.Ask(t.Context(), roles); !errors.Is(err, errInputEnded) {
		t.Errorf("without input: %v", err)
	}

	// The words for the roles fit in 80 columns next to the longest usual cells.
	for _, reviewer := range []string{"agy", "claude-code"} {
		out.Reset()
		r.Show(config.RoleOverrides{"coordinator": claude, "reviewer": {"harness": reviewer}})
		contains(t, out.String(), "\n  builder      claude-code  coordinator's  coordinator's  writes the code\n", "leads and talks to you\n", "reads code for others\n")
		lacks(t, out.String(), "…")
		for line := range strings.Lines(out.String()) {
			if n := len(strings.TrimSpace(line)) + 2; n > 80 {
				t.Errorf("%d columns: %s", n, line)
			}
		}
	}
	out.Reset()
	r.Width = 70
	r.Show(roles)
	contains(t, out.String(), "leads and t…\n")
}

// An alias from the config files is taken like the model it stands for. A
// harness without a models table takes any model, and has no efforts to offer.
func TestAliasesAndFreeText(t *testing.T) {
	f := newFixture(t)
	f.path = append(f.path, "pi", "myagent")
	f.dropIn(t, "[models]\nlocal = { id = \"llama.cpp/default\", needs = [\"llama\"] }\ngone = \"llama.cpp/gone\"\n[services.llama]\ncheck = \"true\"\n"+
		"[harnesses.myagent.headless]\nargv = [\"myagent\", \"@access\", \"{prompt}\"]\naccess.full = []\nprompt_via = \"arg\"\noutput.format = \"text\"\n")
	out := f.mustAnswer(t, answers{changeQ: {"b", "e", "e", "e"}, builderQ: {"pi"}, "Builder's model": {"gone", "local"},
		explorerQ: {"myagent"}, "Explorer's model": {"a thing", "none", "any thing"}})
	contains(t, out, `pi doesn't list a model "llama.cpp/gone"`, "Explorer's model in myagent, or Enter for myagent's default: ",
		"Explorer's model in myagent, none for myagent's default, or Enter for a thing: ")
	lacks(t, out, "Explorer's effort", "myagent's models")
	f.wrote(t, "\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nbuilder = { harness = \"pi\", model = \"local\" }\n"+
		"explorer = { harness = \"myagent\", model = \"any thing\" }\nreviewer = { harness = \"agy\" }\n")
}

// In a harness without a models table, any effort might do, and there's no question
// to set it again, so a new model keeps it.
func TestFreeTextKeepsEffort(t *testing.T) {
	const cfg = "[roles.reviewer]\nharness = \"myagent\"\nmodel = \"a\"\neffort = \"high\"\n" +
		"[harnesses.myagent.headless]\nargv = [\"myagent\", \"@access\", \"{prompt}\"]\naccess.auto = []\nprompt_via = \"arg\"\noutput.format = \"text\"\n"
	for model, want := range map[string]string{
		"b":    `model = "b", effort = "high" }`,
		"none": "",
	} {
		f := newFixture(t)
		f.path = append(f.path, "myagent")
		f.dropIn(t, cfg)
		out := f.mustAnswer(t, answers{changeQ: {"reviewer"}, "Reviewer's model": {model}})
		if want == "" {
			contains(t, out, `the reviewer's effort "high" is dropped`)
			f.wrote(t, profileOf("claude-code", "", "", "myagent"))
			continue
		}
		lacks(t, out, "is dropped")
		f.wrote(t, "\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nreviewer = { harness = \"myagent\", "+want+"\n")
	}
}

// none and default stand for no model, but default can also be a model or an alias.
func TestNoModelWords(t *testing.T) {
	const (
		myagent = "[harnesses.myagent.headless]\nargv = [\"myagent\", \"@access\", \"{prompt}\"]\naccess.auto = []\nprompt_via = \"arg\"\noutput.format = \"text\"\n"
		listed  = "[harnesses.myagent.models]\nlist = [\"default\", \"other\"]\n"
		alias   = "[models]\ndefault = \"other\"\n"
	)
	for _, tc := range []struct{ name, dropIn, answer, model string }{
		{"none", myagent, "none", ""},
		{"default", myagent, "default", ""},
		{"default, listed", myagent + listed, "default", "default"},
		{"none, with a list", myagent + listed, "none", ""},
		{"default, an alias", myagent + alias, "default", "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "myagent")
			f.dropIn(t, tc.dropIn)
			f.mustAnswer(t, answers{changeQ: {"reviewer"}, reviewerQ: {"myagent"}, "Reviewer's model": {tc.answer}})
			want := profileOf("claude-code", "", "", "myagent")
			if tc.model != "" {
				want = strings.Replace(want, "\"myagent\"", "\"myagent\", model = \""+tc.model+"\"", 1)
			}
			f.wrote(t, want)
		})
	}
}

// Without mh's own roles, these aliases only count where a role names them.
func TestUnusedAliases(t *testing.T) {
	const (
		strongest = "[models]\nstrongest = \"sonnet\"\n"
		table     = "[models.reviewer]\nid = \"gemini-4-neon-low\"\nneeds = []\n"
		named     = "[roles.builder]\nmodel = \"strongest\"\n"
		note      = " no longer sets any role's model by itself; to run a role on that model, "
	)
	for _, tc := range []struct {
		cfg   string
		notes []string
	}{
		{strongest, []string{`models.strongest = "sonnet"`}},
		{strongest + table, []string{`models.strongest = "sonnet"`, `models.reviewer.id = "gemini-4-neon-low"`}},
		{strongest + named, []string{`models.strongest = "sonnet"`}},
		{"[models]\nreviewer = \"\"\nfast = \"haiku\"\n", nil},
	} {
		for _, yes := range []bool{true, false} {
			f := newFixture(t)
			write(t, f.ConfigFile, tc.cfg)
			how := "change that role below"
			if yes {
				how = "use mh profile set default --role <role>.model=<model>"
			}
			out, err := f.run(yes, enter(questions)...)
			if err != nil {
				t.Fatal(err)
			}
			for _, alias := range tc.notes {
				contains(t, out, "  "+alias+" in "+f.ConfigFile+note+how+"\n")
			}
			if n := strings.Count(out, "no longer sets"); n != len(tc.notes) {
				t.Errorf("%d notes, want %d:\n%s", n, len(tc.notes), out)
			}
			model := ""
			if strings.Contains(tc.cfg, named) {
				model = "strongest"
			}
			if c := load(t); c.Roles.Builder.Model != model || c.Roles.Coordinator.Model != "" || c.Roles.Reviewer.Model != "" {
				t.Errorf("%s: roles %+v", tc.cfg, c.Roles)
			}
		}
	}

	// Only an alias can have needs, also one of no model.
	const (
		llama = "[services.llama]\ncheck = \"true\"\n[models."
		needs = "\"\nneeds = [\"llama\"]\n"
	)
	for _, tc := range []struct{ cfg, note, how, role string }{
		{llama + "reviewer]\nid = \"" + needs, `models.reviewer.id = "" in `,
			" no longer applies to a role by itself, so mh doesn't start the services it needs (llama) for the reviewer; to keep them for a role, ", "reviewer"},
		{llama + "strongest]\nid = \"" + needs + "[roles.builder]\nmodel = \"haiku\"\n", `models.strongest.id = "" in `,
			" no longer applies to a role by itself, so mh doesn't start the services it needs (llama) for the coordinator, explorer; to keep them for a role, ", "strongest"},
		{llama + "strongest]\nid = \"sonnet" + needs, `models.strongest.id = "sonnet" in `,
			" no longer sets any role's model by itself; to run a role on that model, with the services it needs (llama), ", "strongest"},
		{llama + "reviewer]\nid = \"" + needs + "[roles.reviewer]\nmodel = \"reviewer\"\n", "", "", ""}, // it keeps them
	} {
		f := newFixture(t)
		write(t, f.ConfigFile, tc.cfg)
		if tc.note == "" {
			lacks(t, f.mustRun(t, true), "no longer")
			continue
		}
		contains(t, f.mustRun(t, true), "  "+tc.note+f.ConfigFile+tc.how+"use mh profile set default --role <role>.model="+tc.role+"\n")

		write(t, f.ConfigFile, tc.cfg)
		question, role := "Reviewer's model", "reviewer"
		if tc.role == "strongest" {
			question, role = "Coordinator's model", "coordinator"
		}
		contains(t, f.mustAnswer(t, answers{changeQ: {role}, question: {tc.role}}), "  "+tc.note+f.ConfigFile+tc.how+"change that role below and answer "+tc.role+" for its model\n")
		if got := load(t).Role(role).Model; got != tc.role {
			t.Errorf("the %s's model is %q, want %q", role, got, tc.role)
		}
	}

	f := newFixture(t)
	write(t, f.ConfigFile, strongest+"[roles]\nprofile = \"p\"\n[profiles.p.roles.coordinator]\nharness = \"claude-code\"\n")
	lacks(t, f.mustRun(t, true), "no longer sets")
}

func TestLongList(t *testing.T) {
	const top = `
Reviewer's model in agy:
   1) agy's default
   2) example-0  Example 0
   3) example-1  Example 1
   4) example-2  Example 2
   5) example-3  Example 3
   6) example-4  Example 4
   7) example-5  Example 5
   8) example-6  Example 6
   9) example-7  Example 7
  10) example-8  Example 8
  11) example-9  Example 9
  and 30 more. Type part of a name to see the models that match, or all for every one.
Number or name, or Enter for agy's default: `
	models := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "example-%d-low\tExample %d (Low)\nexample-%d-high\tExample %d (High)\n", i, i, i, i)
		}
		return "cat <<'EOF'\n" + b.String() + "EOF"
	}
	for _, tc := range []struct {
		name    string
		answers []string
		wants   []string
		model   string
	}{
		{"from the top", []string{"12", "3"}, []string{"there's no number 12 in the list"}, "example-1"},
		{"searched", []string{"none such", "EXAMPLE", "le 3", "14", "2"}, []string{
			`agy doesn't list a model "none such"`, `40 models match "EXAMPLE"; add another word`,
			"Models that match \"le 3\":\n   1) example-3   Example 3\n   2) example-13  Example 13\n", "there's no number 14 in the list",
		}, "example-13"},
		{"by its name", []string{"example 3"}, nil, "example-3"},
		{"with an effort", []string{"example 13 max", "13 high", "Example 13 (High)", "1"}, []string{
			`agy doesn't list a model "example 13 max"`, "Models that match \"13 high\":\n  1) example-13  Example 13\n",
			"Models that match \"Example 13 (High)\":\n  1) example-13  Example 13\n",
		}, "example-13"},
		{"by its ID", []string{"example-31"}, nil, "example-31"},
		{"all", []string{"all", "41"}, []string{"   2) example-0   Example 0\n", "  41) example-39  Example 39\n"}, "example-39"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.broken["agy"] = models(40)
			out := f.mustAnswer(t, answers{changeQ: {"reviewer"}, "Reviewer's model": tc.answers, "Reviewer's effort": {"low"}})
			contains(t, out, append(tc.wants, top)...)
			f.wrote(t, "\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nreviewer = { harness = \"agy\", model = \""+tc.model+"\", effort = \"low\" }\n")
		})
	}

	t.Run("short enough", func(t *testing.T) {
		f := newFixture(t)
		f.broken["agy"] = models(maxModels)
		contains(t, f.mustAnswer(t, answers{changeQ: {"reviewer"}}), "  31) example-29  Example 29\nNumber")
	})
}

// What config files set for a role moves into the profile, and isn't asked.
func TestMoveExisting(t *testing.T) {
	const (
		old = `# My settings.
[paths]
code_dir = "~/Code"

# Reviews by agy.
[roles.reviewer]
harness = "agy"
model = "gemini-4-neon-low"
timeout = "1h"

[roles.coordinator]
model = "claude-opus-5-5"
`
		dropIn = "[roles.builder]\nharness = \"pi\"\npermissions = \"full\"\neffort = \"max\"\n[roles.explorer]\nrun_as = \"process\"\nharness = \"\"\n"
	)
	for _, yes := range []bool{true, false} {
		t.Run(fmt.Sprintf("yes %v", yes), func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "pi")
			f.repo(t, "app")
			write(t, f.ConfigFile, old)
			mine := f.dropIn(t, dropIn)
			var out, effort string
			if yes {
				out = f.mustRun(t, true)
				check(t, f.reposFile, "")
			} else {
				effort = `, effort = "low"`
				out = f.mustAnswer(t, answers{changeQ: {"coordinator"}, "Coordinator's effort": {"low"}, "Repos in ": {"app"}})
				check(t, f.reposFile, "[repos.app]\nkind = \"git\"\n")
			}
			contains(t, out, f.ConfigFile+" already exists, but the config names no default profile",
				`roles.reviewer.harness = "agy" in `+f.ConfigFile+" moves into the profile",
				`roles.reviewer.model = "gemini-4-neon-low" in `+f.ConfigFile+" moves",
				`roles.builder.permissions = "full" in `+mine+" moves",
				`roles.explorer.harness = "" in `+mine+" decides",
				f.ConfigFile+" (- removed, + added):\n\n    [roles.reviewer]\n  - harness = \"agy\"\n  - model = \"gemini-4-neon-low\"\n"+
					"  - [roles.coordinator]\n  - model = \"claude-opus-5-5\"\n  + [roles]\n  + profile = \"default\"\n  + [profiles.default.roles]\n"+
					"  + coordinator = { harness = \"claude-code\", model = \"claude-opus-5-5\""+effort+" }\n"+
					"  + builder = { harness = \"pi\", effort = \"max\", permissions = \"full\" }\n  + explorer = { run_as = \"process\" }\n"+
					"  + reviewer = { harness = \"agy\", model = \"gemini-4-neon-low\" }\n", mine+" (- removed, + added):\n\n  - [roles.builder]\n")
			lacks(t, out, builderQ, explorerQ, reviewerQ, "Reviewer's model", "Builder's effort", "Code folder", "Next:", "- timeout")
			check(t, f.ConfigFile, `# My settings.
[paths]
code_dir = "~/Code"

# Reviews by agy.
[roles.reviewer]
timeout = "1h"

[roles]
profile = "default"

[profiles.default.roles]
coordinator = { harness = "claude-code", model = "claude-opus-5-5"`+effort+` }
builder = { harness = "pi", effort = "max", permissions = "full" }
explorer = { run_as = "process" }
reviewer = { harness = "agy", model = "gemini-4-neon-low" }
`)
			if b, err := os.ReadFile(mine); err != nil || len(b) > 0 {
				t.Errorf("%s: %v\n%s", mine, err, b)
			}
			if c := load(t); c.Roles.Reviewer.Timeout != "1h" || c.Roles.Builder.Harness != "pi" {
				t.Errorf("roles %+v", c.Roles)
			}
			contains(t, f.mustRun(t, true), "nothing was changed")
		})
	}
}

// An answer from the config files that isn't valid is asked for again, or fails with --yes.
// A profile that mh profile new added to such a config doesn't get in the way.
func TestMoveNextToAProfile(t *testing.T) {
	const quick = "[profiles.quick.roles]\ncoordinator = { harness = \"agy\" }\n"
	for _, yes := range []bool{true, false} {
		f := newFixture(t)
		write(t, f.ConfigFile, "[roles.coordinator]\nharness = \"claude-code\"\n[roles.builder]\nmodel = \"opus\"\n"+quick)
		f.mustRun(t, yes, enter(questions)...)
		c := load(t)
		if got := c.Profiles["default"].Roles; c.Roles.Profile != "default" || got["coordinator"]["harness"] != "claude-code" || got["builder"]["model"] != "opus" {
			t.Errorf("default profile %q: %v", c.Roles.Profile, got)
		}
	}
}

func TestRefusedExisting(t *testing.T) {
	for _, tc := range []struct {
		name, cfg string
		key       string // whose value is refused
		why       string
		answers   answers
		want      string
	}{
		{
			"a harness that isn't on PATH", "[roles.builder]\nharness = \"fx\"\nmodel = \"example/plain\"\n", `roles.builder.harness = "fx"`, "fx isn't on PATH",
			answers{changeQ: {"builder"}, builderQ: {"agy"}, "Builder's model": {"gemini-4-neon-low"}},
			"\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nbuilder = { harness = \"agy\", model = \"gemini-4-neon-low\" }\nreviewer = { harness = \"agy\" }\n",
		},
		{
			"a harness whose list fails", "[roles.coordinator]\nharness = \"pi\"\n", `roles.coordinator.harness = "pi"`, "pi --list-models --no-approve failed: exit status 3",
			nil, profileOf("claude-code", "", "", "agy"),
		},
		{
			"a model that isn't listed", "[roles.reviewer]\nmodel = \"gemini-gone\"\n", `roles.reviewer.model = "gemini-gone"`, `agy doesn't list a model "gemini-gone"`,
			nil, profileOf("claude-code", "", "", "agy"),
		},
		{
			"a model for processes only", "[roles.explorer]\nmodel = \"opus[1m]\"\nrun_as = \"process\"\n[roles.builder]\nmodel = \"opus[1m]\"\nrun_as = \"process\"\n[roles.reviewer]\nharness = \"claude-code\"\nmodel = \"gpt\"\nrun_as = \"process\"\n",
			`roles.reviewer.model = "gpt"`, `claude-code doesn't list a model "gpt"`, nil, "",
		},
		{
			"a model that subagents don't take", "[roles.builder]\nmodel = \"gpt\"\n[profiles.quick.roles]\nexplorer.model = \"haiku\"\n",
			`roles.builder.model = "gpt"`, `"gpt" isn't a Claude model`, answers{changeQ: {"builder"}, "Builder's model": {"sonnet"}}, "",
		},
		{
			"a model that needs an effort", "[roles.reviewer]\nmodel = \"gemini-4-neon\"\n", `roles.reviewer.model = "gemini-4-neon"`, "in agy it needs an effort, one of low, high",
			nil, profileOf("claude-code", "", "", "agy"),
		},
		{
			"an unknown harness", "[roles.coordinator]\nharness = \"\"\n[roles.builder]\nharness = \"gone\"\n", `roles.builder.harness = "gone"`, `there's no harness named "gone"`,
			nil, profileOf("claude-code", "", "", "agy"),
		},
		{
			"an alias that mh had", "[roles.coordinator]\nmodel = \"strongest\"\n", `roles.coordinator.model = "strongest"`, `claude-code doesn't list a model "strongest"`,
			nil, profileOf("claude-code", "", "", "agy"),
		},
		{
			"an effort", "[roles.coordinator]\neffort = \"huge\"\n", `roles.coordinator.effort = "huge"`, "it isn't one of low, medium, high, xhigh, max",
			nil, profileOf("claude-code", "", "", "agy"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "pi")
			f.broken["pi"] = "exit 3"
			write(t, f.ConfigFile, tc.cfg)
			refused := tc.key + " in " + f.ConfigFile + " can't move into the default profile: " + tc.why
			out, err := f.run(true)
			if err == nil || !strings.HasSuffix(err.Error(), "; nothing was written") {
				t.Fatalf("--yes: err = %v\n%s", err, out)
			}
			contains(t, err.Error(), refused)
			check(t, f.ConfigFile, tc.cfg)

			contains(t, f.mustAnswer(t, tc.answers), refused)
			if tc.want != "" {
				f.wrote(t, tc.want)
			}
		})
	}
}

// agy's models move with the effort in the ID or next to it.
func TestMoveAgyModel(t *testing.T) {
	for cfg, want := range map[string]string{
		"model = \"gemini-4-neon-low\"\n":                    `model = "gemini-4-neon-low"`,
		"model = \"gemini-4-neon-low\"\neffort = \"high\"\n": `model = "gemini-4-neon-low", effort = "high"`,
		"model = \"gemini-4-neon\"\neffort = \"high\"\n":     `model = "gemini-4-neon", effort = "high"`,
		"effort = \"high\"\n":                                `effort = "high"`,
		// It's listed without an effort, so mh can't tell.
		"model = \"gemini-orchestrator\"\neffort = \"high\"\n": `model = "gemini-orchestrator", effort = "high"`,
	} {
		for _, yes := range []bool{true, false} {
			f := newFixture(t)
			f.broken["agy"] = "cat <<'EOF'\n" + lists["agy"] + "gemini-orchestrator\tOrchestrator\nEOF"
			write(t, f.ConfigFile, "[roles.reviewer]\n"+cfg)
			f.mustRun(t, yes, enter(questions)...)
			f.wrote(t, "\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nreviewer = { harness = \"agy\", "+want+" }\n")
		}
	}
}

// An effort isn't moved to another harness than the one it was set for.
func TestEffortOfReplacedHarness(t *testing.T) {
	const moves = "moves into the profile"
	for _, tc := range []struct {
		name, cfg string
		answers   answers
		note      string // about the role's effort
		want      string
	}{
		{
			"a role's own", "[roles.builder]\nharness = \"pi\"\neffort = \"minimal\"\n", answers{changeQ: {"builder"}, builderQ: {"fx"}},
			"doesn't move into the profile: it was set for pi, and the builder runs in claude-code now", profileOf("claude-code", "fx", "", "agy"),
		},
		{
			"the coordinator's", "[roles.coordinator]\nharness = \"pi\"\n[roles.builder]\neffort = \"minimal\"\n", answers{changeQ: {"coordinator", "reviewer"}, coordinatorQ: {"agy"}, reviewerQ: {"claude-code"}},
			"doesn't move into the profile: it was set for pi, and the builder runs in claude-code now", profileOf("agy", "", "", "claude-code"),
		},
		{
			"one with efforts to choose", "[roles.builder]\nharness = \"pi\"\neffort = \"high\"\n", answers{changeQ: {"builder"}, "Builder's effort": {"low"}},
			"doesn't move into the profile: it was set for pi, and the builder runs in claude-code now",
			strings.Replace(profileOf("claude-code", "", "", "agy"), "\nreviewer", "\nbuilder = { effort = \"low\" }\nreviewer", 1),
		},
		{
			"not the reviewer's", "[roles.coordinator]\nharness = \"pi\"\n[roles.reviewer]\neffort = \"high\"\n", nil,
			moves, "\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\nreviewer = { harness = \"agy\", effort = \"high\" }\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "fx")
			write(t, f.ConfigFile, tc.cfg)
			out := f.mustAnswer(t, tc.answers)
			contains(t, out, " in "+f.ConfigFile+" "+tc.note)
			if tc.note != moves {
				lacks(t, out, moves)
			}
			f.wrote(t, tc.want)
		})
	}
}

// What init has no question for has to be corrected first.
func TestInvalidUnasked(t *testing.T) {
	for _, cfg := range []string{
		"[roles.builder]\nrun_as = \"bogus\"\n", "[roles.reviewer]\npermissions = \"bogus\"\n", "[roles.explorer]\ntimeout = \"bogus\"\n",
		"[profiles.quick.roles]\nbuilder.run_as = \"bogus\"\n",
	} {
		f := newFixture(t)
		write(t, f.ConfigFile, cfg)
		for _, yes := range []bool{true, false} {
			out, err := f.run(yes, enter(questions)...)
			if err == nil || !strings.Contains(err.Error(), "fix them first (nothing was written)") || !strings.Contains(err.Error(), "bogus") || out != "" {
				t.Errorf("%s, yes %v: err = %v\n%s", cfg, yes, err, out)
			}
		}
		check(t, f.ConfigFile, cfg)
	}
}

// Profiles that the config has already go on top of the new default one. One can
// need a role's answer that isn't given yet.
func TestOtherProfiles(t *testing.T) {
	f := newFixture(t)
	f.dropIn(t, "[profiles.quick.roles]\nreviewer.model = \"gemini-4-neon-low\"\nbuilder.model = \"haiku\"\n")
	out := f.mustAnswer(t, answers{changeQ: {"reviewer"}})
	contains(t, out, "only agy can run the reviewer here",
		`left out claude-code for the reviewer: profiles.quick: the reviewer can't be a subagent, since its model "gemini-4-neon-low"`)
	f.wrote(t, profileOf("claude-code", "", "", "agy"))

	f = newFixture(t)
	f.path = []string{"tmux", "agy"}
	f.dropIn(t, "[profiles.quick.roles]\nbuilder.model = \"haiku\"\n")
	for _, yes := range []bool{true, false} {
		_, err := f.run(yes, enter(questions)...)
		if err == nil || !strings.Contains(err.Error(), "no usable harness can run the builder") || !strings.Contains(err.Error(), "profiles.quick: the builder can't be a subagent") {
			t.Errorf("yes %v: err = %v", yes, err)
		}
		check(t, f.ConfigFile, "")
	}
}

func TestProfileName(t *testing.T) {
	f := newFixture(t)
	mine := f.dropIn(t, "[profiles.default.roles]\nbuilder.effort = \"low\"\n[profiles.default-2.roles]\nbuilder.effort = \"high\"\n")
	_, err := f.run(true)
	if err == nil || !strings.Contains(err.Error(), "in "+mine) || !strings.Contains(err.Error(), "run mh profile default default; nothing was written") {
		t.Errorf("--yes: err = %v", err)
	}
	check(t, f.ConfigFile, "")
	out := f.mustAnswer(t, answers{"Name of the new default profile": {"not valid", "default", "main"}})
	contains(t, out, "[default-3]: ", `invalid profile name "not valid"`, `profile "default" already exists`)
	if c := load(t); c.Roles.Profile != "main" || c.Profiles["main"].Roles["coordinator"]["harness"] != "claude-code" {
		t.Errorf("default profile %q, %+v", c.Roles.Profile, c.Profiles)
	}
}

func TestReviewerWithoutReadOnly(t *testing.T) {
	const note = "mh has no read-only arguments for "
	for reviewer, noted := range map[string]bool{"agy": false, "claude-code": false, "fx": true, "myagent": true} {
		t.Run(reviewer, func(t *testing.T) {
			f := newFixture(t)
			f.path = append(f.path, "fx", "myagent")
			f.dropIn(t, "[harnesses.myagent.headless]\nargv = [\"myagent\", \"{prompt}\"]\nprompt_via = \"arg\"\noutput.format = \"text\"\n"+
				// It doesn't matter for a subagent.
				"[harnesses.claude-code.headless]\nargv = [\"claude\", \"-p\", \"@access\"]\n")
			out := f.mustAnswer(t, answers{changeQ: {"reviewer"}, reviewerQ: {reviewer}})
			if noted {
				contains(t, out, "independent check\n\n  "+note+reviewer+",")
			} else {
				lacks(t, out, note)
			}
			f.wrote(t, profileOf("claude-code", "", "", reviewer))
		})
	}
}

// A config with a default profile only gets repos.
func TestExistingConfig(t *testing.T) {
	const profile = "[roles]\nprofile = \"main\"\n[profiles.main.roles]\ncoordinator.harness = \"claude-code\"\n"
	f := newFixture(t)
	f.path = nil // no harness is needed for that
	f.repo(t, "app")
	f.repo(t, "old")
	write(t, f.ConfigFile, profile)
	const old = "# mine\n[repos.old]\nlabel = \"Old\""
	write(t, f.reposFile, old)

	contains(t, f.mustRun(t, true), "already exists, so nothing was changed")
	out := f.mustRun(t, false, "")
	contains(t, out, "mh config edit", "1) app", "Nothing to write")
	check(t, f.reposFile, old)

	if _, err := f.run(false, "app", "n"); err == nil {
		t.Error("no: exit 0")
	}
	check(t, f.reposFile, old)

	out = f.mustRun(t, false, "app", "")
	contains(t, out, f.reposFile+" (added at the end):\n\n  [repos.app]\n  kind = \"git\"\n\nWrite")
	check(t, f.reposFile, old+"\n\n[repos.app]\nkind = \"git\"\n")
	check(t, f.ConfigFile, profile)

	contains(t, f.mustRun(t, false), "No unregistered repos")
}

// The rest of config.d overrides config.toml, so what it sets isn't asked.
func TestExistingDropIns(t *testing.T) {
	f := newFixture(t)
	f.repo(t, "old")
	f.repo(t, "new")
	write(t, f.reposFile, "[repos.old]\n")
	mine := f.dropIn(t, "[paths]\ntasks_dir = \"~/tasks\"\n[tracker]\nkind = \"linear\"\ndefault_team = \"XY\"\n[roles.builder]\nmodel = \"opus\"\n")

	out := f.mustAnswer(t, answers{"Repos in ": {"all"}})
	contains(t, out, "  paths.tasks_dir is already set in "+mine+": ~/tasks\n", "1) new")
	check(t, f.ConfigFile, header+`
[paths]
code_dir = "~/Code"

[tracker]
id_pattern = "XY-[0-9]+"
`+strings.Replace(defaultProfile, "\nreviewer", "\nbuilder = { model = \"opus\" }\nreviewer", 1))
	check(t, mine, "[paths]\ntasks_dir = \"~/tasks\"\n[tracker]\nkind = \"linear\"\ndefault_team = \"XY\"\n")
	check(t, f.reposFile, "[repos.old]\n\n[repos.new]\nkind = \"git\"\n")
	load(t)
}

// With a default profile in config.d, nothing about the roles is asked, and no
// harness is needed.
func TestDefaultProfileInDropIn(t *testing.T) {
	for _, yes := range []bool{false, true} {
		for coordinator, next := range map[string]string{"agy": "mh repo add", "claude-code": "mh install claude-code"} {
			t.Run(fmt.Sprintf("%s, yes=%v", coordinator, yes), func(t *testing.T) {
				f := newFixture(t)
				f.path = []string{"tmux"}
				mine := f.dropIn(t, "[roles]\nprofile = \"main\"\n[profiles.main.roles]\ncoordinator.harness = \""+coordinator+"\"\n")
				// The folders, the tracker, the branch, and whether to write.
				out := f.mustRun(t, yes, enter(5)...)
				contains(t, out, "\n  Roles     in the default profile \"main\"\n            set in ~/.config/mh/config.d/mine.toml: roles.profile\n\n  ROLE ",
					"\n  reviewer     "+coordinator+" ", next)
				if note := `the default profile "main" decides the roles' harnesses (roles.profile in ` + mine + ")"; strings.Contains(out, note) != yes {
					t.Errorf("want the note: %v\n%s", yes, out)
				}
				lacks(t, out, "'s harness:", "'s models")
				if coordinator != "claude-code" {
					lacks(t, out, "mh install")
				}
				want := enterConfig
				if yes {
					want = defaultConfig
				}
				check(t, f.ConfigFile, strings.TrimSuffix(want, defaultProfile))
				if name := load(t).Roles.Profile; name != "main" {
					t.Errorf("default profile = %q", name)
				}
			})
		}
	}
}

// The files are only valid together, so if one can't be written, none is changed.
func TestWriteFails(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write everywhere")
	}
	f := newFixture(t)
	const cfg = "[roles.builder]\neffort = \"low\"\n"
	write(t, f.ConfigFile, cfg)
	mine := f.dropIn(t, "[roles.builder]\nmodel = \"opus\"\n")
	dir := filepath.Dir(mine)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	out, err := f.run(true)
	if err == nil || !strings.HasSuffix(err.Error(), "; nothing was written") {
		t.Errorf("err = %v\n%s", err, out)
	}
	check(t, f.ConfigFile, cfg)
}

func TestDropInChangesMeanwhile(t *testing.T) {
	f := newFixture(t)
	mine := f.dropIn(t, "[roles.builder]\neffort = \"low\"\n")
	in := writeOnRead{strings.NewReader(strings.Repeat("\n", questions)), func() { write(t, mine, "[roles.builder]\neffort = \"high\"\n") }}
	err := f.runWith(false, in, new(bytes.Buffer))
	if err == nil || !strings.Contains(err.Error(), "changed in the meantime") {
		t.Errorf("err = %v", err)
	}
	check(t, f.ConfigFile, "")
}

func TestChangedLines(t *testing.T) {
	for _, tc := range [][3]string{
		{"a\nb\nc\n", "a\nc\n", "- b\n"},
		{"a\n\nb", "a\n\nb\n\nc\n", "+ c\n"},
		{"x = { a = 1, b = 2 }\n", "x = { b = 2 }\n", "- x = { a = 1, b = 2 }\n+ x = { b = 2 }\n"},
		{"a\r\nb\r\n", "a\r\n", "- b\n"},
		{"a\n", "", "- a\n"},
		{"[t]\na\nb\n", "[t]\nb\n\n[u]\na\n", "  [t]\n- a\n+ [u]\n+ a\n"},
		{"[t]\nx = { a = 1 }\ny = { a = 1, b = 2 }\n", "[t]\ny = { b = 2 }\n\n[u]\nx = { a = 1 }\ny = { a = 1 }\n",
			"  [t]\n- x = { a = 1 }\n- y = { a = 1, b = 2 }\n+ y = { b = 2 }\n+ [u]\n+ x = { a = 1 }\n+ y = { a = 1 }\n"},
	} {
		if got := changedLines(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%q to %q: %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}
