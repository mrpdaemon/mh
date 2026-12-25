package hook

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
)

const (
	noOpinion = "{}\n"
	asksLand  = `{"decision":"force_ask","reason":"mh asks the user before every ` + "`mh task land`" + `."}` + "\n"
	asksPush  = `{"decision":"force_ask","reason":"mh asks the user before every ` + "`git push`" + `."}` + "\n"
	asksPushC = `{"decision":"force_ask","reason":"mh asks the user before every ` + "`git -C * push`" + `."}` + "\n"
)

// before returns the answer to a command, given as in JSON.
func (f agyFixture) before(name, command string) string {
	f.t.Helper()
	return f.call(name, "make test", command)
}

func (f agyFixture) wantAnswer(command, want string) {
	f.t.Helper()
	for _, name := range []string{"PreToolUse", "PreToolUse-subagent"} {
		if got := f.before(name, command); got != want {
			f.t.Errorf("%s, %s: printed %q, want %q", name, command, got, want)
		}
	}
}

// repos registers m with merge delivery and p with pr, and records the task's worktrees.
func (f agyFixture) repos(names ...string) {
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
	f := setupAgy(t)
	before := tree(t, f.dir)
	for command, want := range map[string]string{
		"mh task land --repo app": asksLand,
		"cd app && mh task land":  asksLand,
		"git push":                asksPush,
		"git -C app push":         asksPushC,
		"make test":               noOpinion,
		"mh task preview":         noOpinion,
		`echo \"git push\"`:       noOpinion,
	} {
		f.wantAnswer(command, want)
	}
	// Only the command counts.
	if got := f.call("PreToolUse", agyFirst, "mh task land"); got != noOpinion {
		t.Errorf("printed %q for the user's prompt", got)
	}
	if after := tree(t, f.dir); after != before {
		t.Errorf("wrote\n%safter\n%s", after, before)
	}
}

func TestGateAnyRole(t *testing.T) {
	f := setupAgy(t)
	for _, role := range []string{"", "coordinator", "builder", "reviewer", "future"} {
		f.env["MH_ROLE"] = role
		f.wantAnswer("mh task land", asksLand)
		f.wantAnswer("git push", asksPush)
		f.wantAnswer("make test", noOpinion)
	}
}

// The session's record doesn't matter, not even one of a replaced conversation.
func TestGateAnySession(t *testing.T) {
	f := cleared(t)
	if got := f.call("PreToolUse", agyFirst, oldInput, "make test", "mh task land"); got != asksLand {
		t.Errorf("a replaced conversation got %q", got)
	}
	if got := f.call("PreToolUse", `"rootConversationId":"`+agyMain+`",`, "", "make test", "mh task land"); got != asksLand {
		t.Errorf("without a session: %q", got)
	}
	write(t, f.meta("sessions", agyMain+".toml"), "broken")
	f.wantAnswer("mh task land", asksLand)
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
		f := setupAgy(t)
		f.repos(tt.repos...)
		push, pushC := noOpinion, noOpinion
		if tt.asks {
			push, pushC = asksPush, asksPushC
		}
		f.wantAnswer("git push", push)
		f.wantAnswer("git -C m push", pushC)
		f.wantAnswer("git push; mh task land", asksLand)
	}
}

// A config with an error elsewhere still says how the repos deliver.
func TestGateInvalidConfig(t *testing.T) {
	for repo, want := range map[string]string{"m": asksPush, "p": noOpinion} {
		f := setupAgy(t)
		f.log = "runner.kind"
		f.repos(repo)
		b, err := os.ReadFile(f.e.ConfigFile)
		if err != nil {
			t.Fatal(err)
		}
		write(t, f.e.ConfigFile, string(b)+"[runner]\nkind = \"screen\"\n")
		f.wantAnswer("git push", want)
	}
}

func TestGateBrokenConfig(t *testing.T) {
	f := setupAgy(t)
	f.log = "pre-tool " + agyMain + ": "
	write(t, f.e.ConfigFile, "[paths")
	f.wantAnswer("mh task land", asksLand)
	f.wantAnswer("make test", noOpinion)
	if _, err := os.Stat(f.meta(logName)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the config was loaded without a push: %v", err)
	}
	f.wantAnswer("git push", noOpinion)

	// Without $MH_TASK_DIR, the config would have to say whether the task is active.
	delete(f.env, "MH_TASK_DIR")
	f.wantAnswer("mh task land", asksLand)
	f.wantAnswer("git push", "")
}

func TestGateBrokenTask(t *testing.T) {
	f := setupAgy(t)
	f.log = "task.toml"
	write(t, task.FilePath(f.dir), "broken")
	f.wantAnswer("mh task land", asksLand)
	f.wantAnswer("git push", noOpinion)
}

func TestGateBrokenPayload(t *testing.T) {
	f := setupAgy(t)
	f.log = "pre-tool -: the payload has no toolCall.args.CommandLine"
	for _, stdin := range []string{
		"", "garbage", "[]", "null", "{", `{"toolCall":5}`, `{"toolCall":{"args":[]}}`, `{"toolCall":{"args":{"CommandLine":5}}}`,
		strings.Repeat("[", 3<<20),
	} {
		if got := f.runAs("agy", gateEvent, stdin); got != noOpinion {
			t.Errorf("%.50q: printed %q", stdin, got)
		}
	}
	// What came before the damage counts.
	if got := f.runAs("agy", gateEvent, `{"toolCall":{"args":{"CommandLine":"mh task land"}},"x`); got != asksLand {
		t.Errorf("a cut payload got %q", got)
	}
}

func TestGateOutsideTasks(t *testing.T) {
	f := setupAgy(t)
	f.env = map[string]string{}
	f.wantAnswer("mh task land", asksLand)
	f.wantAnswer("make test", noOpinion)

	archived := filepath.Join(filepath.Dir(f.dir), ".archived-tasks", "old")
	f.addTask(archived)
	for _, cwd := range []string{f.e.Root, archived} {
		for _, command := range []string{"mh task land", "git push", "make test"} {
			if got := f.call("PreToolUse", f.dir, cwd, "make test", command); got != "" {
				t.Errorf("%s in %s: printed %q", command, cwd, got)
			}
		}
	}
}

// Only a push needs the config.
func TestGateConfigLoading(t *testing.T) {
	f := setupAgy(t)
	loadPaths = func() (config.Paths, error) { t.Error("the config was loaded"); return config.Paths{}, nil }
	t.Cleanup(func() { loadPaths = config.LoadPaths })
	f.wantAnswer("make test", noOpinion)
	f.wantAnswer("mh task land", asksLand)
}

// Claude Code has its permission rules instead.
func TestGateOnlyInAgy(t *testing.T) {
	f := setup(t)
	f.log = "pre-tool " + recordedID + ": unknown event"
	f.quiet(gateEvent, f.payload("PostToolUse"))
}

func BenchmarkGate(b *testing.B) {
	f := setupAgy(b)
	stdin := f.payload("PreToolUse")
	for name, env := range map[string]map[string]string{"launched by mh": f.env, "found by cwd": nil} {
		b.Run(name, func(b *testing.B) {
			f.env = env
			for b.Loop() {
				if out := f.runAs("agy", gateEvent, stdin); out != noOpinion {
					b.Fatalf("printed %s", out)
				}
			}
		})
	}
}
