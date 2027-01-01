package setup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

func TestNewProfileWithoutHarness(t *testing.T) {
	f := newFixture(t)
	f.path = nil
	var out bytes.Buffer
	_, err := NewProfile(t.Context(), NewProfileOptions{Name: "quick", In: strings.NewReader(""), Out: &out, LookPath: f.lookPath})
	if err == nil || !strings.HasSuffix(err.Error(), "or correct what's wrong, then run mh profile new again (nothing was changed)") {
		t.Errorf("%v\n%s", err, out.String())
	}
	check(t, f.ConfigFile, "")
}

func TestNewProfileCancelled(t *testing.T) {
	f := newFixture(t)
	const text = "[repos.r]\npath = \"~\"\n"
	if err := os.WriteFile(f.ConfigFile, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := NewProfile(ctx, NewProfileOptions{Name: "quick", In: strings.NewReader(""), Out: &bytes.Buffer{}, LookPath: f.lookPath})
	if !config.CutShort(err) || !strings.HasPrefix(err.Error(), "the config wasn't fully checked (nothing was changed):\n") || strings.Contains(err.Error(), "fix these") {
		t.Errorf("error %v", err)
	}
	check(t, f.ConfigFile, text)
}

func TestRunCancelled(t *testing.T) {
	f := newFixture(t)
	const text = "[repos.r]\npath = \"~\"\n"
	write(t, f.ConfigFile, text)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := Run(ctx, Options{Yes: true, In: strings.NewReader(""), Out: &bytes.Buffer{}, LookPath: f.lookPath})
	if !config.CutShort(err) || !strings.HasPrefix(err.Error(), "the config files weren't fully checked (nothing was written):\n") {
		t.Errorf("error %v", err)
	}
	check(t, f.ConfigFile, text)
}

// Once the context is over, neither the config files' values nor the harnesses are to blame.
func TestProposeCancelled(t *testing.T) {
	for _, existing := range []bool{false, true} {
		f := newFixture(t)
		l, err := loadFiles(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r := &Roles{
			Prompter: Prompter{Yes: true, In: bufio.NewReader(strings.NewReader("")), Out: &out}, LookPath: f.lookPath, Loaded: l,
			Check: func(ctx context.Context, _ string, _ config.RoleOverrides) error { return ctx.Err() },
			Existing: func(role, key string) (value, file string, ok bool) {
				return "claude-code", f.ConfigFile, existing && role == coordinator && key == "harness"
			},
		}
		if err := r.Find(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = r.Propose(ctx)
		if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "can't move") || strings.Contains(out.String(), "can't move") {
			t.Errorf("existing %v: error %v\n%s", existing, err, out.String())
		}
	}
}
