package repo

import (
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

func TestMenuAndSelect(t *testing.T) {
	c := &config.Config{Repos: map[string]*config.Repo{
		"web": {Label: "Web", Path: "/w"},
		"api": {Label: "API", Path: "/a"},
		"7":   {Label: "Seven", Path: "/7"},
	}}
	if got := strings.Join(Menu(c), "\n"); got != "1) Seven (/7)\n2) API (/a)\n3) Web (/w)" {
		t.Errorf("Menu:\n%s", got)
	}
	// A repo named like a number wins over the menu number.
	got, err := Select(c, []string{"3", "api", "7", "web"})
	if err != nil || !slices.Equal(got, []string{"web", "api", "7"}) {
		t.Errorf("Select = %v, %v", got, err)
	}
	for _, bad := range []string{"0", "4", "nope"} {
		if _, err := Select(c, []string{bad}); err == nil {
			t.Errorf("Select(%q) worked", bad)
		}
	}
}
