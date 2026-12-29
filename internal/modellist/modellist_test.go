package modellist_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/modellist"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// Output of agy 1.6.5, fx 0.0.21 and pi 1.12.0, shortened. pi's rows for a local
// server have made-up names.
const (
	agyModels = "gemini-4-neon-high\tGemini Neon (High)\n" +
		"gemini-4-neon-low\tGemini Neon (Low)\n" +
		"gemini-pro-orchestrator\tGemini Pro Orchestrator\n" +
		"claude-opus-5-5-medium\tClaude Opus 5.5 (Medium)\n"
	fxModels = `{"kind":"models","count":3,"shown_count":3,"more_count":0,"private_models_hidden":false,` +
		`"ids":["anthropic/claude-sonnet-5.6","example/plain","example/some"],"models":[` +
		`{"id":"anthropic/claude-sonnet-5.6","name":"Claude Sonnet 5.6","efforts":["low","medium","high","xhigh","max"],"fast":false,"ultrafast":false},` +
		`{"id":"example/plain","name":"Plain","efforts":[],"fast":false,"ultrafast":false},` +
		`{"id":"example/some","name":"Some","efforts":["none","low","high","max"],"fast":false,"ultrafast":false}]}` + "\n"
	fxOffline = `{"kind":"models","error":"could not list models: couldn't connect to AI Gateway; check your network connection or firewall","code":"TransportFailure"}` + "\n"
	piModels  = "provider   model                    context  max-out  thinking  images\n" +
		"anthropic  claude-fable-5-2         1M       128K     yes       yes   \n" +
		"anthropic  claude-haiku-4-5         200K     64K      yes       yes   \n" +
		"llama.cpp  default                  128K     16.4K    no        no    \n" +
		"llama.cpp  example/Local-7B-GGUF    128K     16.4K    yes       no    \n"
	piNoLogin = "No models available. Use /login to log into a provider via OAuth or API key. See:\n" +
		"  docs/providers.md\n  docs/models.md\n"
)

type fixture struct {
	*testutil.Environment
	t   *testing.T
	bin string // not on PATH, where testutil.Env has guards for the harnesses
}

func setup(t *testing.T) *fixture {
	return &fixture{testutil.Env(t), t, t.TempDir()}
}

// stub writes the script that LookPath finds for name.
func (f *fixture) stub(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

// prints makes name print the output if it gets args, and exit with code.
func (f *fixture) prints(name, args, stdout, stderr, code string) {
	f.t.Helper()
	for ext, text := range map[string]string{".out": stdout, ".err": stderr} {
		if err := os.WriteFile(filepath.Join(f.bin, name+ext), []byte(text), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	base := "'" + filepath.Join(f.bin, name)
	f.stub(name, `[ "$*" = '`+args+`' ] || { echo "arguments: $*" >&2; exit 9; }`+
		"\ncat "+base+".out'\ncat "+base+".err' >&2\nexit "+code)
}

func (f *fixture) options() modellist.Options {
	return modellist.Options{LookPath: func(name string) (string, error) { return exec.LookPath(filepath.Join(f.bin, name)) }}
}

func (f *fixture) harness(name string, sets ...string) *config.Harness {
	f.t.Helper()
	l, err := config.Load(context.Background(), config.Options{Sets: sets})
	if err != nil {
		f.t.Fatal(err)
	}
	return l.Config.Harnesses[name]
}

func (f *fixture) reads(h *config.Harness, want ...modellist.Model) {
	f.t.Helper()
	got, err := modellist.Read(context.Background(), h, f.options())
	if err != nil {
		f.t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		f.t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func (f *fixture) fails(h *config.Harness, want string) {
	f.t.Helper()
	got, err := modellist.Read(context.Background(), h, f.options())
	if err == nil || err.Error() != want {
		f.t.Errorf("got %v, error %v\nwant error %s", got, err, want)
	}
}

func TestBuiltIn(t *testing.T) {
	f := setup(t)
	f.prints("agy", "models", agyModels, "Fetching available models...\n", "0")
	f.reads(f.harness("agy"),
		modellist.Model{ID: "gemini-4-neon-high", Name: "Gemini Neon (High)"},
		modellist.Model{ID: "gemini-4-neon-low", Name: "Gemini Neon (Low)"},
		modellist.Model{ID: "gemini-pro-orchestrator", Name: "Gemini Pro Orchestrator"},
		modellist.Model{ID: "claude-opus-5-5-medium", Name: "Claude Opus 5.5 (Medium)"})

	f.prints("fx", "models --json", fxModels, "", "0")
	f.reads(f.harness("fx"),
		modellist.Model{ID: "anthropic/claude-sonnet-5.6", Name: "Claude Sonnet 5.6", Efforts: []string{"low", "medium", "high", "xhigh", "max"}},
		modellist.Model{ID: "example/plain", Name: "Plain"},
		modellist.Model{ID: "example/some", Name: "Some", Efforts: []string{"none", "low", "high", "max"}})

	f.prints("pi", "--list-models --no-approve", piModels, "", "0")
	efforts := []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
	f.reads(f.harness("pi"),
		modellist.Model{ID: "anthropic/claude-fable-5-2", Efforts: efforts},
		modellist.Model{ID: "anthropic/claude-haiku-4-5", Efforts: efforts},
		modellist.Model{ID: "llama.cpp/default", Efforts: efforts},
		modellist.Model{ID: "llama.cpp/example/Local-7B-GGUF", Efforts: efforts})

	efforts = []string{"low", "medium", "high", "xhigh", "max"}
	f.reads(f.harness("claude-code"),
		modellist.Model{ID: "opus", Efforts: efforts}, modellist.Model{ID: "sonnet", Efforts: efforts},
		modellist.Model{ID: "haiku", Efforts: efforts}, modellist.Model{ID: "fable", Efforts: efforts})
	f.reads(f.harness("fake"), modellist.Model{ID: "fake-small"}, modellist.Model{ID: "fake-large"})
}

func TestFormats(t *testing.T) {
	f := setup(t)
	for _, c := range []struct {
		name, stdout string
		sets         []string
		want         []modellist.Model
	}{
		{"lines without names", "Your models:\n\n  one  \r\ntwo\n", nil, []modellist.Model{{ID: "one"}, {ID: "two"}}},
		{"strings", `{"data":{"ids":["a","",3,"b"]}}`, []string{"format=json", "items=data.ids", `efforts=["low"]`},
			[]modellist.Model{{ID: "a", Efforts: []string{"low"}}, {ID: "b", Efforts: []string{"low"}}}},
		{"objects", `{"m":[{"key":{"id":"a"},"efforts":["x"]},{"key":{"id":"b"}},{"key":{}}]}`,
			[]string{"format=json", "items=m", "id=key.id", "item_efforts=efforts", `efforts=["low"]`},
			[]modellist.Model{{ID: "a", Efforts: []string{"x"}}, {ID: "b", Efforts: []string{"low"}}}},
		{"unset paths", `{"m":["a",{"id":"b","":"unexpected"},{"id":"c","":["unexpected"]}]}`, []string{"format=json", "items=m", "id=id"},
			[]modellist.Model{{ID: "a"}, {ID: "b"}, {ID: "c"}}},
		{"an unset ID", `{"m":["a",{"":"unexpected"}]}`, []string{"format=json", "items=m"}, []modellist.Model{{ID: "a"}}},
		{"table", "warning: old config\nsize model  vendor\n1M   m1     v1\n\n2M\n2M   m2     v2\n",
			[]string{"format=table", `columns=["vendor", "model"]`}, []modellist.Model{{ID: "v1/m1"}, {ID: "v2/m2"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fixture{f.Environment, t, f.bin}
			f.prints("agy", "models", c.stdout, "", "0")
			f.reads(f.harness("agy", prefixed(c.sets)...), c.want...)
		})
	}
}

func prefixed(sets []string) []string {
	var out []string
	for _, s := range sets {
		out = append(out, "harnesses.agy.models."+s)
	}
	return out
}

func TestFailures(t *testing.T) {
	f := setup(t)
	const pi = "pi --list-models --no-approve"
	long := strings.Repeat("é", 300)
	for _, c := range []struct {
		name, harness, args, stdout, stderr, code string
		sets                                      []string
		want                                      string
	}{
		{"agy offline", "agy", "models", "", "Fetching available models...\nError: timed out waiting for available models\n\n", "1", nil,
			"agy models failed: exit status 1: Error: timed out waiting for available models"},
		{"fx offline", "fx", "models --json", fxOffline, "", "1", nil,
			"fx models --json failed: exit status 1: could not list models: couldn't connect to AI Gateway; check your network connection or firewall"},
		{"fx's error comes before stderr", "fx", "models --json", `{"error":"no key"}`, "a warning\n", "1", nil,
			"fx models --json failed: exit status 1: no key"},
		{"fx's error with exit status 0", "fx", "models --json", `{"error":"no key"}`, "", "0", nil,
			`fx models --json printed JSON without an array at "models": no key`},
		{"fx's wrapper", "fx", "models --json", "", "wrapper: no key for 'fx'\n", "1", nil,
			"fx models --json failed: exit status 1: wrapper: no key for 'fx'"},
		{"no JSON", "fx", "models --json", "Log in first\n", "", "0", nil,
			"fx models --json printed something other than JSON: Log in first"},
		{"no IDs", "fx", "models --json", `{"models":[{"name":"a"}]}`, "", "0", nil,
			`fx models --json printed JSON whose items have no ID at "id": {"models":[{"name":"a"}]}`},
		{"no JSON models", "fx", "models --json", `{"models":[]}`, "", "0", nil,
			`fx models --json listed no models: {"models":[]}`},
		{"pi without a login", "pi", "--list-models --no-approve", piNoLogin, "", "0", nil,
			pi + " printed no table with the columns provider, model: No models available. Use /login to log into a provider via OAuth or API key. See:"},
		{"only a header", "pi", "--list-models --no-approve", "provider model\n", "", "0", nil,
			pi + " listed no models: provider model"},
		{"no output", "agy", "models", "", "", "0", nil, "agy models listed no models"},
		{"no output and exit status", "agy", "models", "", "", "3", nil, "agy models failed: exit status 3"},
		{"a long message", "agy", "models", "", long, "1", nil,
			"agy models failed: exit status 1: " + strings.Repeat("é", 199) + "…"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fixture{f.Environment, t, f.bin}
			f.prints(c.harness, c.args, c.stdout, c.stderr, c.code)
			f.fails(f.harness(c.harness, c.sets...), c.want)
		})
	}
}

func TestNotFound(t *testing.T) {
	f := setup(t)
	_, err := modellist.Read(context.Background(), f.harness("agy"), modellist.Options{
		LookPath: func(name string) (string, error) { return "", &exec.Error{Name: name, Err: exec.ErrNotFound} },
	})
	if !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("error %v", err)
	}
	// Without LookPath it's PATH, which has the guard.
	_, err = modellist.Read(context.Background(), f.harness("agy"), modellist.Options{})
	if err == nil || !strings.Contains(err.Error(), "the real agy is disabled in tests") {
		t.Errorf("error %v", err)
	}
	if _, err := modellist.Read(context.Background(), &config.Harness{}, f.options()); err == nil {
		t.Error("no error without a models table")
	}
}

func TestTimeout(t *testing.T) {
	f := setup(t)
	f.stub("agy", "echo 'Waiting for a login' >&2\nexec sleep 60")
	o := f.options()
	o.Timeout = 300 * time.Millisecond
	_, err := modellist.Read(context.Background(), f.harness("agy"), o)
	if err == nil || !strings.HasPrefix(err.Error(), "agy models didn't finish within 300ms") {
		t.Errorf("error %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := modellist.Read(ctx, f.harness("agy"), f.options()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("with the caller's context ended: %v", err)
	}
}

func TestListInsteadOfCommand(t *testing.T) {
	f := setup(t)
	f.stub("fx", "exit 1")
	err := os.WriteFile(f.ConfigFile, []byte("[harnesses.fx.models]\nargv = []\nlist = [\"a/b\", \"c/d\"]\nefforts = [\"low\"]\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.reads(f.harness("fx"), modellist.Model{ID: "a/b", Efforts: []string{"low"}}, modellist.Model{ID: "c/d", Efforts: []string{"low"}})
}

func TestEmptyListEntries(t *testing.T) {
	f := setup(t)
	f.reads(&config.Harness{Models: &config.ModelList{List: []string{"", "a", " "}}}, modellist.Model{ID: "a"})
	f.fails(&config.Harness{Models: &config.ModelList{List: []string{""}}}, "the harness's models table names no command and no models")
}

func TestSurroundings(t *testing.T) {
	f := setup(t)
	t.Setenv("SSH_TTY", "tty")
	t.Setenv("OTHER", "other")
	t.Chdir(f.Root)
	// The stub reads stdin, and leaves a child that keeps its output open.
	f.stub("agy", `cat; echo "tty=$SSH_TTY"; echo "$OTHER"; echo "files=$(ls -A | wc -l | tr -d ' ')"; sleep 5 &`)
	f.reads(f.harness("agy"), modellist.Model{ID: "tty="}, modellist.Model{ID: "other"}, modellist.Model{ID: "files=0"})
}
