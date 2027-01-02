package gates

import (
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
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
		f := &task.File{}
		for _, r := range tt.repos {
			f.Worktrees = append(f.Worktrees, task.Worktree{Repo: r})
		}
		if got := GatesPushes(cfg, f); got != tt.want {
			t.Errorf("%q: %v, want %v", tt.repos, got, tt.want)
		}
		f.Type = tasktype.Review.Name
		if !GatesPushes(cfg, f) {
			t.Errorf("%q: not gated in a review", tt.repos)
		}
	}
}
