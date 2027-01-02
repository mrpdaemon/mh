package review

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// Two pull requests with one number, one of them in a repo that's no longer registered.
func TestTargetsInTask(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.OriginFor(t, "acme", "app"))
	web := testutil.Clone(t, testutil.OriginFor(t, "acme", "web"))
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[identity]\ngithub_owner = \"a b\"\n"+
		"[repos.app]\npath = \""+app+"\"\nkind = \"github\"\n[repos.gone]\npath = \""+filepath.Join(e.Root, "gone")+"\"\nkind = \"github\"\n")
	dir := filepath.Join(tasks, "r1")
	worktree := func(name, clone, number string) string {
		testutil.Git(t, clone, "worktree", "add", "--quiet", "--detach", filepath.Join(dir, name+"-pr-"+number))
		return "[[worktrees]]\ndir = \"" + name + "-pr-" + number + "\"\nrepo = \"" + name + "\"\npr = " + number + "\nhead = \"x\"\n"
	}
	write(filepath.Join(dir, ".mh", "task.toml"), "schema = 5\ntype = \"review\"\nname = \"r1\"\n[roles.coordinator]\nharness = \"claude-code\"\n"+
		worktree("app", app, "12")+worktree("web", web, "12")+worktree("web", web, "13"))
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	x, err := NewIndex(context.Background(), l)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ arg, dir, want string }{
		{"12", dir, "12 could be acme/app#12 or acme/web#12: write it in full"},
		{"13", dir, "acme/web#13 in "},
		{"13", filepath.Join(dir, "app-pr-12"), "acme/web#13 in "}, // the task comes first
		{"14", filepath.Join(dir, "app-pr-12"), "acme/app#14 in app"},
		{"14", filepath.Join(dir, "web-pr-12"), "14 isn't enough here, since " + web + " isn't a registered repo: write it as owner/repo#14"},
		{"ACME/app#1", e.Root, "acme/app#1 in app"},
		{"app#1", e.Root, `"app#1" names no repo on GitHub, with "a b" from identity.github_owner`},
		{"99999999999999999999", e.Root, `"99999999999999999999" isn't a pull request: give its URL, owner/repo#12, repo#12 or 12`},
	} {
		got := ""
		if targets, err := x.Targets(context.Background(), []string{tc.arg, tc.arg}, tc.dir); err != nil {
			got = err.Error()
		} else if len(targets) == 1 {
			got = targets[0].String() + " in " + targets[0].Repo
		}
		if got != tc.want {
			t.Errorf("%s in %s: %s, want %s", tc.arg, tc.dir, got, tc.want)
		}
	}
	web13, err := x.Targets(context.Background(), []string{"acme/web#13"}, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if e, err := x.Task(web13); err != nil || e == nil || e.Name != "r1" {
		t.Errorf("the task of an unregistered repo's pull request: %v, %v", e, err)
	}
	// There's no main checkout to compare its worktree with, and GitHub isn't asked.
	if add, there, err := x.CheckAdd(context.Background(), x.tasks[0], web13); err != nil || len(add) != 0 || len(there) != 1 {
		t.Errorf("adding it again: %v, %v, %v", add, there, err)
	}
	if got := x.unregistered(web13[0].Slug); !strings.HasSuffix(got, "https://github.com/acme/web (the origin of gone couldn't be read)") {
		t.Error(got)
	}
}
