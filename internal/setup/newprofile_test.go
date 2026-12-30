package setup

import (
	"bytes"
	"strings"
	"testing"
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
