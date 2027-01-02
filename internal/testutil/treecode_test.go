package testutil

import (
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// The tests that nothing from a tree runs need scripts that do run without mh's settings.
func TestTreeCode(t *testing.T) {
	Env(t)
	clone := Clone(t, Origin(t))
	c := NewTreeCode(t, clone)
	if ran := c.Ran(t); ran != nil {
		t.Errorf("making it ran %q", ran)
	}
	Git(t, clone, "switch", "--quiet", "-c", "pr")
	if ran := c.Ran(t); !slices.Contains(ran, "user post-checkout") {
		t.Errorf("switch ran %q", ran)
	}
	head := c.Commit(t, clone, "author")
	if ran := c.Ran(t); ran != nil {
		t.Errorf("Commit ran %q", ran)
	}
	Git(t, clone, "switch", "--quiet", "main")
	c.Ran(t)

	wt := filepath.Join(filepath.Dir(clone), "wt")
	Git(t, clone, "worktree", "add", "--quiet", "--detach", wt, head)
	// post-checkout runs too, but the one of the main checkout.
	if ran := c.Ran(t); !slices.Contains(ran, "author post-index-change") {
		t.Errorf("worktree add ran %q", ran)
	}
	Git(t, wt, "status")
	if ran := c.Ran(t); !slices.Contains(ran, "author fsmonitor") || !slices.Contains(ran, "author post-index-change") || c.Named && !slices.Contains(ran, "author named") {
		t.Errorf("status ran %q", ran)
	}
	cmd := exec.Command("sh", "-c", TreeInit)
	cmd.Dir = wt
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if ran := c.Ran(t); !slices.Equal(ran, []string{"author init.sh"}) {
		t.Errorf("init ran %q", ran)
	}
}
