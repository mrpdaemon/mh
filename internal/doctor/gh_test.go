package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

const onGitHub = "repos.b.kind=github"

// ghLines returns the findings about gh and its login.
func ghLines(t *testing.T, sets ...string) []string {
	t.Helper()
	var lines []string
	for _, name := range []string{"gh", "gh login"} {
		if line := toolLine(t, name, sets...); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestGh(t *testing.T) {
	const (
		needed  = "; needed by the GitHub repo b"
		version = "ok gh: 2.104.0 (needs 2.103)"
		stored  = "ok gh login: gh has a stored login"
	)
	setup(t, "[repos.a]\nkind = \"git\"\ndelivery = \"pr\"\n")
	if got := ghLines(t); got != nil {
		t.Errorf("without a repo on GitHub: %q", got)
	}
	if got := ghLines(t, onGitHub); !slices.Equal(got, []string{"warn gh: not found on PATH" + needed + " [install gh 2.103 or later]"}) {
		t.Errorf("without gh: %q", got)
	}

	hub := testutil.FakeGH(t)
	for _, tc := range []struct {
		name, version string
		loggedOut     bool
		env           string // a variable to set
		want          []string
	}{
		{"fine", "", false, "", []string{version, stored}},
		{"minimum", "2.103.0", false, "", []string{"ok gh: 2.103.0 (needs 2.103)", stored}},
		{"logged out", "", true, "", []string{version, "warn gh login: gh isn't logged in" + needed + " [run gh auth login, or set GH_TOKEN]"}},
		{"GH_TOKEN", "", true, "GH_TOKEN", []string{version, "ok gh login: GH_TOKEN is set"}},
		{"GITHUB_TOKEN", "", true, "GITHUB_TOKEN", []string{version, "ok gh login: GITHUB_TOKEN is set"}},
		{"too old", "2.102.0", true, "", []string{"warn gh: 2.102.0 is older than the 2.103 that mh needs" + needed + " [upgrade to gh 2.103 or later]"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub.SetVersion(tc.version)
			hub.Online()
			if tc.loggedOut {
				hub.LoggedOut()
			}
			if tc.env != "" {
				t.Setenv(tc.env, "x")
			}
			if got := ghLines(t, onGitHub, "repos.b.delivery=merge"); !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
	if n := len(hub.Requests()); n != 0 {
		t.Errorf("%d requests to GitHub", n)
	}

	hub.SetVersion("")
	hub.LoggedOut()
	if got := toolLine(t, "gh login", onGitHub, "repos.c.kind=github"); !strings.Contains(got, "needed by the GitHub repos b and c [") {
		t.Errorf("two repos: %q", got)
	}
}

func TestGhStack(t *testing.T) {
	const (
		stacked = "repos.b.stacking=gh-stack"
		needed  = "; needed by the stacking of b"
		install = "gh extension install github/gh-stack]"
	)
	_, bin := setup(t, "")
	if got := toolLine(t, "gh stack", onGitHub, stacked); got != "" {
		t.Errorf("without gh: %q", got)
	}
	hub := testutil.FakeGH(t)
	if got := toolLine(t, "gh stack", onGitHub); got != "" {
		t.Errorf("without a repo that uses it: %q", got)
	}
	if got := toolLine(t, "gh stack", onGitHub, "repos.a.kind=git", "repos.a.stacking=gh-stack"); got != "" {
		t.Errorf("only on a repo that can't have it: %q", got)
	}
	for _, tc := range []struct {
		name       string
		extensions []string
		want       string
	}{
		{"none", nil, "warn gh stack: the extension github/gh-stack isn't installed" + needed + " [run " + install},
		{"others", []string{"github/gh-stacks", "stack/gh-dash"}, "warn gh stack: the extension github/gh-stack isn't installed" + needed + " [run " + install},
		{"GitHub's", []string{"acme/gh-dash", "github/gh-stack"}, "ok gh stack: github/gh-stack v1.0.0"},
		{"another owner's", []string{"acme/gh-stack"}, "warn gh stack: it's from acme/gh-stack, not github/gh-stack" + needed + " [run gh extension remove stack, then " + install},
		{"local", []string{"gh-stack"}, "warn gh stack: it's from a local folder, not github/gh-stack" + needed + " [run gh extension remove stack, then " + install},
	} {
		hub.SetExtensions(tc.extensions...)
		if got := toolLine(t, "gh stack", onGitHub, stacked); got != tc.want {
			t.Errorf("%s:\ngot  %q\nwant %q", tc.name, got, tc.want)
		}
	}
	hub.LoggedOut() // the finding about the login is enough
	if got := toolLine(t, "gh stack", onGitHub, stacked); got != "" {
		t.Errorf("without a login: %q", got)
	}

	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	script(t, bin, "gh", "[ \"$1\" = extension ] && { echo broken >&2; exit 3; }\necho gh version 2.104.0")
	want := "warn gh stack: can't tell whether github/gh-stack is installed: gh extension list failed: exit status 3: broken [check that gh extension list works]"
	if got := toolLine(t, "gh stack", onGitHub, stacked); got != want {
		t.Errorf("a list that fails:\ngot  %q\nwant %q", got, want)
	}
}

// Trackers of kind github need gh too. It's checked once, and only run for a repo on GitHub.
func TestGhForTrackers(t *testing.T) {
	_, bin := setup(t, "[trackers.lib]\nkind = \"github\"\n[trackers.work]\nkind = \"linear\"\n[trackers.old]\n")
	const own = "tracker.kind=github"
	for _, tc := range []struct {
		neededBy, install string
		sets              []string
	}{
		{"the issues of tracker lib", "gh", nil},
		{"the issues of [tracker] and tracker lib", "gh", []string{own}},
		{"the GitHub repo b and the issues of tracker lib", "gh 2.103 or later", []string{onGitHub}},
		{"the issues of [tracker]", "gh", []string{own, "trackers.lib.kind=none"}},
	} {
		want := "warn gh: not found on PATH; needed by " + tc.neededBy + " [install " + tc.install + "]"
		if got := ghLines(t, tc.sets...); !slices.Equal(got, []string{want}) {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
	if got := ghLines(t, "trackers.lib.kind=none"); got != nil {
		t.Errorf("no tracker of kind github: %q", got)
	}

	script(t, bin, "gh", "exit 1") // it isn't run
	for _, sets := range [][]string{nil, {own}} {
		if got := ghLines(t, sets...); !slices.Equal(got, []string{"ok gh: found at " + filepath.Join(bin, "gh")}) {
			t.Errorf("%q: %q", sets, got)
		}
	}
	testutil.FakeGH(t)
	if got := ghLines(t, own, onGitHub); !slices.Equal(got, []string{"ok gh: 2.104.0 (needs 2.103)", "ok gh login: gh has a stored login"}) {
		t.Errorf("with a repo on GitHub: %q", got)
	}
}

// What gh prints without a version, or if it fails, isn't followed by a login check.
func TestGhWithoutAVersion(t *testing.T) {
	_, bin := setup(t, "")
	for body, want := range map[string]string{
		"echo gh version DEV":     `warn gh: can't find a version in what gh --version prints: "gh version DEV" [check that it's gh 2.103 or later]`,
		"echo broken >&2; exit 3": "warn gh: gh --version failed: exit status 3: broken; needed by the GitHub repo b [install a working gh 2.103 or later]",
	} {
		ran := filepath.Join(t.TempDir(), "ran")
		script(t, bin, "gh", "[ \"$1\" = auth ] && touch '"+ran+"'\n"+body)
		if got := ghLines(t, onGitHub); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %q", body, got)
		}
		if _, err := os.Stat(ran); err == nil {
			t.Errorf("%s: gh auth token ran", body)
		}
	}
}

// Whatever `gh auth token` does with the token, doctor doesn't show it.
func TestGhTokenStaysSecret(t *testing.T) {
	const secret = "gho_secret"
	_, bin := setup(t, "")
	setFor(t, &versionTimeout, 500*time.Millisecond)
	t.Setenv("MH_DEBUG", "1")
	out := captureDebug(t)
	for _, tc := range []struct{ name, then, want string }{
		{"stored", "exit 0", "ok gh login: "},
		{"fails", "exit 1", "warn gh login: gh isn't logged in"},
		{"is killed", "kill -9 $$", "warn gh login: can't tell whether gh is logged in: gh auth token --no-refresh failed: signal: killed ["},
		{"hangs", "exec sleep 1000", "warn gh login: can't tell whether gh is logged in: gh auth token --no-refresh failed: it didn't finish within 500ms ["},
	} {
		script(t, bin, "gh", "[ \"$1\" = auth ] || { echo gh version 2.104.0; exit; }\necho "+secret+"\necho "+secret+" >&2\n"+tc.then)
		findings := run(onGitHub)
		if got := toolLine(t, "gh login", onGitHub); !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: %s", tc.name, got)
		}
		if all := fmt.Sprintf("%+v", findings); strings.Contains(all, secret) {
			t.Errorf("%s: the token is in the findings: %s", tc.name, all)
		}
	}
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		t.Run(key, func(t *testing.T) { // so that only one is set at a time
			t.Setenv(key, secret)
			if got := toolLine(t, "gh login", onGitHub); got != "ok gh login: "+key+" is set" {
				t.Error(got)
			}
			if all := fmt.Sprintf("%+v", run(onGitHub)); strings.Contains(all, secret) {
				t.Errorf("the token is in the findings: %s", all)
			}
		})
	}
	if got := out.String(); strings.Contains(got, secret) || !strings.Contains(got, "+ gh auth token --no-refresh\n") {
		t.Errorf("MH_DEBUG: %s", got)
	}
}

func TestGhTelemetryIsOff(t *testing.T) {
	_, bin := setup(t, "")
	t.Setenv("GH_TELEMETRY", "enabled")
	log := filepath.Join(t.TempDir(), "log")
	script(t, bin, "gh", "echo \"$GH_TELEMETRY $*\" >> '"+log+"'\necho gh version 2.104.0")
	run(onGitHub, "repos.b.stacking=gh-stack")
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "false --version\nfalse auth token --no-refresh\nfalse extension list\n" {
		t.Errorf("%q", got)
	}
}
