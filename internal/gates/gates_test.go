package gates

import (
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
)

func TestGatesPushes(t *testing.T) {
	cfg := &config.Config{Repos: map[string]*config.Repo{"m": {Delivery: "merge"}, "p": {Delivery: "pr"}}}
	for _, tt := range []struct {
		repos []string
		want  bool
	}{
		{nil, true},
		{[]string{"m", "m"}, true},
		{[]string{"p"}, false},
		{[]string{"m", "p"}, false},
		{[]string{"gone"}, true},
		{[]string{"gone", "p"}, false},
	} {
		var worktrees []task.Worktree
		for _, r := range tt.repos {
			worktrees = append(worktrees, task.Worktree{Repo: r})
		}
		if got := GatesPushes(cfg, worktrees); got != tt.want {
			t.Errorf("%q: %v, want %v", tt.repos, got, tt.want)
		}
	}
}
