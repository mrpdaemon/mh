package setup

import (
	"bytes"
	"context"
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
