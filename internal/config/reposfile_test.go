package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

func reposFile(t *testing.T, l *config.Loaded) string {
	t.Helper()
	b, err := os.ReadFile(l.ReposFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAddRepo(t *testing.T) {
	setup(t, nil)
	l := mustLoad(t)
	if err := l.AddRepo(config.RepoEntry{Name: "mh", Path: "/nonexistent/mh", Kind: "github", Delivery: "merge"}); err != nil {
		t.Fatal(err)
	}
	if got, want := reposFile(t, l), "[repos.mh]\npath = \"/nonexistent/mh\"\nkind = \"github\"\ndelivery = \"merge\"\n"; got != want {
		t.Errorf("repos.toml = %q, want %q", got, want)
	}

	l = mustLoad(t)
	if r := l.Config.Repos["mh"]; r == nil || r.Delivery != "merge" || r.Label != "mh" {
		t.Fatalf("reloaded repo = %+v", r)
	}
	if err := l.AddRepo(config.RepoEntry{Name: "my.repo", Label: `Say "hi"`, Path: "/nonexistent/x"}); err != nil {
		t.Fatal(err)
	}
	if got := reposFile(t, l); !strings.HasSuffix(got, "delivery = \"merge\"\n\n[repos.\"my.repo\"]\npath = \"/nonexistent/x\"\nlabel = \"Say \\\"hi\\\"\"\n") {
		t.Errorf("repos.toml = %q", got)
	}
	l = mustLoad(t)
	if r := l.Config.Repos["my.repo"]; r == nil || r.Label != `Say "hi"` {
		t.Errorf("my.repo = %+v", r)
	}

	if err := l.AddRepo(config.RepoEntry{Name: "mh"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("duplicate: %v", err)
	}
	if err := l.AddRepo(config.RepoEntry{Name: "-x"}); err == nil {
		t.Error("invalid name accepted")
	}
}

func TestAddRepoKeepsHandEdits(t *testing.T) {
	setup(t, map[string]string{"config.d/repos.toml": "# my repos\n[repos.a]\npath = \"/nonexistent/a\" # trailing\n"})
	l := mustLoad(t)
	if err := l.AddRepo(config.RepoEntry{Name: "b", Path: "/nonexistent/b"}); err != nil {
		t.Fatal(err)
	}
	want := "# my repos\n[repos.a]\npath = \"/nonexistent/a\" # trailing\n\n[repos.b]\npath = \"/nonexistent/b\"\n"
	if got := reposFile(t, l); got != want {
		t.Errorf("repos.toml = %q, want %q", got, want)
	}
	entries, _ := os.ReadDir(filepath.Dir(l.ReposFile))
	if len(entries) != 2 { // the other one has the default profile
		t.Errorf("leftover files: %v", entries)
	}
}

const handWritten = `# Repos, hand-tuned.

[repos.a]
path = "/nonexistent/a"
# a's init
init = ["make"]

[ repos . "b.c" ]  # spaced header
path = "/nonexistent/b"

[repos.b.c.extra]
x = 1

[repos.d]
path = "/nonexistent/d"
`

func TestRemoveRepo(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"a", "# Repos, hand-tuned.\n\n[ repos . \"b.c\" ]  # spaced header\npath = \"/nonexistent/b\"\n\n[repos.b.c.extra]\nx = 1\n\n[repos.d]\npath = \"/nonexistent/d\"\n"},
		{"b.c", "# Repos, hand-tuned.\n\n[repos.a]\npath = \"/nonexistent/a\"\n# a's init\ninit = [\"make\"]\n\n[repos.b.c.extra]\nx = 1\n\n[repos.d]\npath = \"/nonexistent/d\"\n"},
		{"d", "# Repos, hand-tuned.\n\n[repos.a]\npath = \"/nonexistent/a\"\n# a's init\ninit = [\"make\"]\n\n[ repos . \"b.c\" ]  # spaced header\npath = \"/nonexistent/b\"\n\n[repos.b.c.extra]\nx = 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			setup(t, map[string]string{"config.d/repos.toml": handWritten})
			l := mustLoad(t)
			if err := l.RemoveRepo(c.name); err != nil {
				t.Fatal(err)
			}
			if got := reposFile(t, l); got != c.want {
				t.Errorf("repos.toml =\n%s\nwant\n%s", got, c.want)
			}
			if mustLoad(t).Config.Repos[c.name] != nil {
				t.Error("repo still configured")
			}
		})
	}
}

func TestRemoveRepoComments(t *testing.T) {
	const text = "# top\n\n# work repo\n[repos.work]\npath = \"/nonexistent/w\"\n\n# personal\n[repos.mh]\npath = \"/nonexistent/m\"\n"
	for name, want := range map[string]string{
		"work": "# top\n\n# personal\n[repos.mh]\npath = \"/nonexistent/m\"\n",
		"mh":   "# top\n\n# work repo\n[repos.work]\npath = \"/nonexistent/w\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			setup(t, map[string]string{"config.d/repos.toml": text})
			l := mustLoad(t)
			if err := l.RemoveRepo(name); err != nil {
				t.Fatal(err)
			}
			if got := reposFile(t, l); got != want {
				t.Errorf("repos.toml = %q, want %q", got, want)
			}
		})
	}
}

func TestRemoveRepoKeepsFileComment(t *testing.T) {
	setup(t, map[string]string{"config.d/repos.toml": "# my repos\n[repos.a]\npath = \"/nonexistent/a\"\n\n[repos.b]\npath = \"/nonexistent/b\"\n"})
	l := mustLoad(t)
	if err := l.RemoveRepo("a"); err != nil {
		t.Fatal(err)
	}
	if got, want := reposFile(t, l), "# my repos\n[repos.b]\npath = \"/nonexistent/b\"\n"; got != want {
		t.Errorf("repos.toml = %q, want %q", got, want)
	}
}

func TestRemoveRepoSubtables(t *testing.T) {
	setup(t, map[string]string{"config.d/repos.toml": "[repos.a]\npath = \"/nonexistent/a\"\n[repos.a.extra]\nx = 1\n[repos.ab]\npath = \"/nonexistent/ab\"\n"})
	l := mustLoad(t)
	if err := l.RemoveRepo("a"); err != nil {
		t.Fatal(err)
	}
	if got, want := reposFile(t, l), "[repos.ab]\npath = \"/nonexistent/ab\"\n"; got != want {
		t.Errorf("repos.toml = %q, want %q", got, want)
	}
	if err := mustLoad(t).RemoveRepo("ab"); err != nil {
		t.Fatal(err)
	}
	if got := reposFile(t, l); got != "" {
		t.Errorf("repos.toml = %q, want empty", got)
	}
}

func TestRemoveRepoMultilineStrings(t *testing.T) {
	const commentEnd = "[repos.a]\npath = \"/nonexistent/a\"\nnote = \"\"\"\nhello\n# end\"\"\"\n[repos.b]\npath = \"/nonexistent/b\"\n"
	for _, tt := range []struct{ name, text, repo, want string }{
		{
			"header below a string whose last line starts with #",
			commentEnd, "b",
			"[repos.a]\npath = \"/nonexistent/a\"\nnote = \"\"\"\nhello\n# end\"\"\"\n",
		},
		{
			"block ending in a string whose last line starts with #",
			commentEnd, "a",
			"[repos.b]\npath = \"/nonexistent/b\"\n",
		},
		{
			"fake header inside the removed block's string",
			"[repos.a]\npath = \"/nonexistent/a\"\nnote = \"\"\"\n[done]\nmore\n\"\"\"\n[repos.b]\npath = \"/nonexistent/b\"\n", "a",
			"[repos.b]\npath = \"/nonexistent/b\"\n",
		},
		{
			"fake target header inside a preceding string",
			"[repos.a]\npath = \"/nonexistent/a\"\nnote = \"\"\"\n[repos.b]\n\"\"\"\n[repos.b]\npath = \"/nonexistent/b\"\n", "b",
			"[repos.a]\npath = \"/nonexistent/a\"\nnote = \"\"\"\n[repos.b]\n\"\"\"\n",
		},
		{
			"fake header inside a following string",
			"[repos.a]\npath = \"/nonexistent/a\"\n[repos.b]\npath = \"/nonexistent/b\"\nnote = \"\"\"\n[done]\n\"\"\"\n", "a",
			"[repos.b]\npath = \"/nonexistent/b\"\nnote = \"\"\"\n[done]\n\"\"\"\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setup(t, map[string]string{"config.d/repos.toml": tt.text})
			l := mustLoad(t)
			if err := l.RemoveRepo(tt.repo); err != nil {
				t.Fatal(err)
			}
			if got := reposFile(t, l); got != tt.want {
				t.Errorf("repos.toml =\n%s\nwant\n%s", got, tt.want)
			}
			if mustLoad(t).Config.Repos[tt.repo] != nil {
				t.Error("repo still configured")
			}
		})
	}
}

func TestRemoveRepoSoleRepoUnderReposHeader(t *testing.T) {
	const text = "[repos]\n\n[repos.a]\npath = \"/nonexistent/a\"\n"
	setup(t, map[string]string{"config.d/repos.toml": text})
	l := mustLoad(t)
	if err := l.RemoveRepo("a"); err != nil {
		t.Fatal(err)
	}
	if got, want := reposFile(t, l), "[repos]\n"; got != want {
		t.Errorf("repos.toml = %q, want %q", got, want)
	}
	if mustLoad(t).Config.Repos["a"] != nil {
		t.Error("repo still configured")
	}
}

func TestRemoveRepoSpliceBehavior(t *testing.T) {
	for _, tt := range []struct{ name, text, repo, want string }{
		{
			"comment after the last key, not above the next header",
			"[repos.a]\npath = \"/nonexistent/a\"\n# about a\n\n[repos.b]\npath = \"/nonexistent/b\"\n", "a",
			"[repos.b]\npath = \"/nonexistent/b\"\n",
		},
		{
			"blank lines before a middle block stay",
			"[repos.a]\npath = \"/nonexistent/a\"\n\n\n# b\n[repos.b]\npath = \"/nonexistent/b\"\n\n[repos.c]\npath = \"/nonexistent/c\"\n", "b",
			"[repos.a]\npath = \"/nonexistent/a\"\n\n\n[repos.c]\npath = \"/nonexistent/c\"\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setup(t, map[string]string{"config.d/repos.toml": tt.text})
			l := mustLoad(t)
			if err := l.RemoveRepo(tt.repo); err != nil {
				t.Fatal(err)
			}
			if got := reposFile(t, l); got != tt.want {
				t.Errorf("repos.toml = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRemoveRepoRefuses(t *testing.T) {
	e := setup(t, map[string]string{
		"config.toml":         "[repos.both]\nlabel = \"Both\"\n[repos.main]\npath = \"/nonexistent/m\"\n",
		"config.d/repos.toml": "repos.dotted.path = \"/nonexistent/d\"\n\n[repos.both]\npath = \"/nonexistent/b\"\n",
	})
	l := mustLoad(t)
	before := reposFile(t, l)
	for name, want := range map[string]string{
		"both":    "defined in " + e.ConfigFile,
		"main":    "defined in " + e.ConfigFile,
		"dotted":  "no [repos.dotted] header",
		"missing": `no repo named "missing"`,
	} {
		err := l.RemoveRepo(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("RemoveRepo(%s) = %v, want %q", name, err, want)
		}
		if name != "missing" && !strings.Contains(err.Error(), "nothing was changed") {
			t.Errorf("RemoveRepo(%s): %v lacks 'nothing was changed'", name, err)
		}
	}
	if reposFile(t, l) != before {
		t.Error("repos.toml changed")
	}
}
