package hook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// The gated commands, as the user reads them.
const (
	land    = "mh task land"
	push    = "git push"
	pushC   = "git -C * push"
	closes  = "gh issue close"
	comment = "gh issue comment"
	create  = "gh issue create"
	edit    = "gh issue edit"
	merge   = "gh pr merge"
)

// gateFixture is a harness with a gate.
type gateFixture struct {
	harnessFixture
	payloads  []string // each for the command "make test"
	answer    string   // has %s for the reason to ask for
	pass      string   // the answer to a command that isn't gated
	unchecked string   // the answer to a push that mh can't judge
	unread    string   // the answer to a payload without a readable command
	session   string   // the session's ID, as in the payloads
	idField   string
	command   string // the payload's command field, as errors name it
}

func gateInAgy(t testing.TB) gateFixture {
	return gateFixture{
		harnessFixture: setupAgy(t).harnessFixture, payloads: []string{"PreToolUse", "PreToolUse-subagent"},
		answer: `{"decision":"force_ask","reason":"%s"}`, pass: "{}\n", unchecked: "{}\n", unread: "{}\n",
		session: agyMain, idField: "rootConversationId", command: "toolCall.args.CommandLine",
	}
}

func gateInPi(t testing.TB) gateFixture {
	return gateFixture{
		harnessFixture: setupPi(t).harnessFixture, payloads: []string{"pre-tool-not-gated"},
		answer: `{"ask":"%s"}`, unchecked: piUnchecked + "\n", unread: piUnread + "\n",
		session: piMain, idField: "session_id", command: "command",
	}
}

// gateInFx leaves out a subagent's calls, which get another answer: see TestFxGate.
func gateInFx(t testing.TB) gateFixture {
	return gateFixture{
		harnessFixture: setupFx(t).harnessFixture, payloads: []string{"PreToolUse"},
		answer:  `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"%s"}}`,
		session: fxMain, idField: "session_id", command: "tool_input.command",
	}
}

// eachGate runs a test in every harness with a gate.
func eachGate(t *testing.T, test func(t *testing.T, f gateFixture)) {
	t.Helper()
	t.Run("agy", func(t *testing.T) { test(t, gateInAgy(t)) })
	t.Run("pi", func(t *testing.T) { test(t, gateInPi(t)) })
	t.Run("fx", func(t *testing.T) { test(t, gateInFx(t)) })
}

// asks is the answer for a gated command, or for "" the one for any other.
func (f gateFixture) asks(gated string) string {
	if gated == "" {
		return f.pass
	}
	return fmt.Sprintf(f.answer, "mh asks the user before every `"+gated+"`.") + "\n"
}

// wantAnswer sends a command, given as in JSON.
func (f gateFixture) wantAnswer(command, want string) {
	f.t.Helper()
	for _, name := range f.payloads {
		if got := f.call(name, "make test", command); got != want {
			f.t.Errorf("%s, %s: printed %q, want %q", name, command, got, want)
		}
	}
}

// repos registers m with merge delivery and p with pr, and records the task's worktrees.
func (f gateFixture) repos(names ...string) {
	f.t.Helper()
	c := "[paths]\ntasks_dir = \"" + filepath.Dir(f.dir) + "\"\n"
	for name, delivery := range map[string]string{"m": "merge", "p": "pr"} {
		c += "[repos." + name + "]\npath = \"" + filepath.Join(f.e.Root, name) + "\"\ndelivery = \"" + delivery + "\"\n"
	}
	write(f.t, f.e.ConfigFile, c)
	err := task.Update(f.dir, func(file *task.File) error {
		file.Worktrees = nil
		for _, name := range names {
			file.Worktrees = append(file.Worktrees, task.Worktree{Repo: name, Dir: name})
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func TestGate(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		before := tree(t, f.dir)
		for command, want := range map[string]string{
			"mh task land --repo app": f.asks(land),
			"cd app && mh task land":  f.asks(land),
			"git push":                f.asks(push),
			"git -C app push":         f.asks(pushC),
			"make test":               f.pass,
			"mh task preview":         f.pass,
			`echo \"git push\"`:       f.pass,
			`gh issue close 12 -R owner/repo --comment \"Landed.\"`: f.asks(closes),
			"cd app && gh issue comment 12 -F notes/c.md":           f.asks(comment),
			"gh issue create -R owner/repo -t Fix -F notes/i.md":    f.asks(create),
			"gh issue edit 12 --title 'Fix it'":                     f.asks(edit),
			"gh issue artifact delete 12 2 --yes":                   f.asks("gh issue artifact delete"),
			"gh issue artifact view 12 2":                           f.pass,
			"gh issue view 12 -R owner/repo --comments":             f.pass,
			"gh pr merge 12 --squash":                               f.asks(merge),
			"cd app && gh pr ready 12":                              f.asks("gh pr ready"),
			"gh pr review 12 --approve":                             f.asks("gh pr review"),
			"gh pr comment 12 -F notes/c.md":                        f.asks("gh pr comment"),
			"gh pr close 12":                                        f.asks("gh pr close"),
			"gh pr reopen 12":                                       f.asks("gh pr reopen"),
			"gh stack merge":                                        f.asks("gh stack merge"),
			"gh pr create --draft -t Fix -F notes/p.md":             f.pass,
			"gh pr edit 12 --base main":                             f.pass,
			"gh stack submit --auto --remote origin":                f.pass,
		} {
			f.wantAnswer(command, want)
		}
		if after := tree(t, f.dir); after != before {
			t.Errorf("wrote\n%safter\n%s", after, before)
		}
	})
}

func TestGateAnyRole(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		for _, role := range []string{"", "coordinator", "builder", "reviewer", "future"} {
			f.env["MH_ROLE"] = role
			f.wantAnswer(land, f.asks(land))
			f.wantAnswer("git push", f.asks(push))
			f.wantAnswer("make test", f.pass)
		}
	})
}

// The session's record doesn't matter.
func TestGateAnySession(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		if got := f.call(f.payloads[0], `"`+f.idField+`":"`+f.session+`",`, "", "make test", land); got != f.asks(land) {
			t.Errorf("without a session: %q", got)
		}
		if err := os.MkdirAll(f.meta("sessions"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, f.meta("sessions", f.session+".toml"), "broken")
		f.wantAnswer(land, f.asks(land))
	})
}

func TestAgyGate(t *testing.T) {
	f := cleared(t)
	const asks = `{"decision":"force_ask","reason":"mh asks the user before every ` + "`mh task land`" + `."}` + "\n"
	if got := f.call("PreToolUse", agyFirst, oldInput, "make test", land); got != asks {
		t.Errorf("a replaced conversation got %q", got)
	}
	// Only the command counts.
	if got := f.call("PreToolUse", agyFirst, land); got != "{}\n" {
		t.Errorf("printed %q for the user's prompt", got)
	}
}

func TestGatePushes(t *testing.T) {
	for _, tt := range []struct {
		repos []string
		asks  bool
	}{
		{[]string{"m"}, true},
		{[]string{"gone"}, true},
		{[]string{"p"}, false},
		{[]string{"m", "p"}, false},
	} {
		eachGate(t, func(t *testing.T, f gateFixture) {
			f.repos(tt.repos...)
			wantPush, wantPushC := f.pass, f.pass
			if tt.asks {
				wantPush, wantPushC = f.asks(push), f.asks(pushC)
			}
			f.wantAnswer("git push", wantPush)
			f.wantAnswer("git -C m push", wantPushC)
			f.wantAnswer("git push; mh task land", f.asks(land))
			f.wantAnswer("gh issue close 12", f.asks(closes))
			f.wantAnswer("gh pr merge 12", f.asks(merge))
		})
	}
}

// In a review, pushes are gated whatever the repos' delivery, and without a config.
func TestGatePushesInReview(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		f.repos("p")
		err := task.Update(f.dir, func(file *task.File) error {
			file.Type = tasktype.Review.Name
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		f.wantAnswer("git push", f.asks(push))
		f.wantAnswer("git -C p push", f.asks(pushC))
		f.wantAnswer("git fetch", f.pass)
		write(t, f.e.ConfigFile, "[paths")
		f.wantAnswer("git push", f.asks(push))
	})
}

// A config with an error elsewhere still says how the repos deliver.
func TestGateInvalidConfig(t *testing.T) {
	for repo, gated := range map[string]string{"m": push, "p": ""} {
		eachGate(t, func(t *testing.T, f gateFixture) {
			f.log = "runner.kind"
			f.repos(repo)
			b, err := os.ReadFile(f.e.ConfigFile)
			if err != nil {
				t.Fatal(err)
			}
			write(t, f.e.ConfigFile, string(b)+"[runner]\nkind = \"screen\"\n")
			f.wantAnswer("git push", f.asks(gated))
		})
	}
}

func TestGateBrokenConfig(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		f.log = "pre-tool " + f.session + ": "
		write(t, f.e.ConfigFile, "[paths")
		f.wantAnswer(land, f.asks(land))
		f.wantAnswer("gh issue comment 12", f.asks(comment))
		f.wantAnswer("make test", f.pass)
		if _, err := os.Stat(f.meta(logName)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the config was loaded without a push: %v", err)
		}
		f.wantAnswer("git push", f.unchecked)

		// Without $MH_TASK_DIR, the config would have to say whether the task is active.
		delete(f.env, "MH_TASK_DIR")
		f.wantAnswer(land, f.asks(land))
		f.wantAnswer("make test", "")
		if f.harness == "agy" {
			f.wantAnswer("git push", "")
		} else {
			f.wantAnswer("git push", f.unchecked)
		}
	})
}

func TestGateBrokenTask(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		f.log = "task.toml"
		write(t, task.FilePath(f.dir), "broken")
		f.wantAnswer(land, f.asks(land))
		f.wantAnswer("git push", f.unchecked)
		f.wantAnswer("make test", f.pass)
	})
}

func TestGateBrokenPayload(t *testing.T) {
	wrong := map[string][]string{
		"agy": {`{"toolCall":5}`, `{"toolCall":{"args":[]}}`, `{"toolCall":{"args":{"CommandLine":5}}}`},
		"fx":  {`{}`, `{"tool_input":5}`, `{"tool_name":"shell","tool_input":5}`, `{"tool_name":"shell","tool_input":{"command":5}}`, `{"tool_name":"shell","tool_input":{"command":"mh task land`},
		"pi":  {`{}`, `{"command":null}`, `{"command":5}`, `{"command":["mh task land"]}`, `{"command":"mh task land`},
	}
	cut := map[string]string{
		"agy": `{"toolCall":{"args":{"CommandLine":"mh task land"}},"x`,
		"fx":  `{"hook_event_name":"PreToolUse","tool_name":"shell","tool_input":{"command":"mh task land"},"x`,
		"pi":  `{"command":"mh task land","x`,
	}
	eachGate(t, func(t *testing.T, f gateFixture) {
		f.log = "pre-tool -: the payload has no " + f.command
		for _, stdin := range append([]string{"", "garbage", "[]", "null", "{", strings.Repeat("[", 3<<20)}, wrong[f.harness]...) {
			if got := f.runAs(f.harness, gateEvent, stdin); got != f.unread {
				t.Errorf("%.50q: printed %q", stdin, got)
			}
		}
		// What came before the damage counts.
		if got := f.runAs(f.harness, gateEvent, cut[f.harness]); got != f.asks(land) {
			t.Errorf("a cut payload got %q", got)
		}
	})
}

// Only pi asks when mh itself fails.
func TestGatePanic(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		delete(f.env, "MH_TASK_DIR") // so that mh needs the paths
		loadPaths = func() (config.Paths, error) { panic("broken") }
		t.Cleanup(func() { loadPaths = config.LoadPaths })
		want := ""
		if f.harness == "pi" {
			want = f.unread
		}
		f.wantAnswer("make test", want)
		f.wantAnswer(land, want)
	})
}

func TestGateOutsideTasks(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		f.env = map[string]string{}
		f.wantAnswer(land, f.asks(land))
		f.wantAnswer("make test", f.pass)

		archived := filepath.Join(filepath.Dir(f.dir), ".archived-tasks", "old")
		f.addTask(archived)
		for _, cwd := range []string{f.e.Root, archived} {
			for _, command := range []string{"mh task land", "git push", "make test"} {
				if got := f.call(f.payloads[0], f.dir, cwd, "make test", command); got != "" {
					t.Errorf("%s in %s: printed %q", command, cwd, got)
				}
			}
		}
	})
}

// Only a push needs the config.
func TestGateConfigLoading(t *testing.T) {
	eachGate(t, func(t *testing.T, f gateFixture) {
		loadPaths = func() (config.Paths, error) { t.Error("the config was loaded"); return config.Paths{}, nil }
		t.Cleanup(func() { loadPaths = config.LoadPaths })
		f.wantAnswer("make test", f.pass)
		f.wantAnswer(land, f.asks(land))
	})
}

// Claude Code has its permission rules instead.
func TestGateNotInClaudeCode(t *testing.T) {
	f := setup(t)
	f.log = "pre-tool " + recordedID + ": unknown event"
	f.quiet(gateEvent, f.payload("PostToolUse"))
}

func BenchmarkGate(b *testing.B) {
	f := gateInAgy(b)
	stdin := f.payload(f.payloads[0])
	for name, env := range map[string]map[string]string{"launched by mh": f.env, "found by cwd": nil} {
		b.Run(name, func(b *testing.B) {
			f.env = env
			for b.Loop() {
				if out := f.runAs(f.harness, gateEvent, stdin); out != f.pass {
					b.Fatalf("printed %s", out)
				}
			}
		})
	}
}
