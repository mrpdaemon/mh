package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/review"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// prFixture has the registered repos app and web, and pull requests: own for a branch of
// acme/app, fork for one of octocat's fork of it, and web for one of acme/web.
type prFixture struct {
	t              *testing.T
	hub            *fakegh.Hub
	config         string // the config file
	tasks          string
	app            string            // the main checkout
	origins        map[string]string // by name
	own, fork, web int
	heads          map[int]string
}

var prTemplate testutil.Template[*prFixture]

func newPRFixture(t *testing.T) *prFixture {
	t.Helper()
	built, c := prTemplate.Copy(t, func() *prFixture { return buildPRFixture(t) })
	f := &prFixture{t: t, hub: c.Hub, config: c.Env.ConfigFile, tasks: c.Path(built.tasks), app: c.Path(built.app), origins: map[string]string{},
		own: built.own, fork: built.fork, web: built.web, heads: maps.Clone(built.heads)}
	for name, origin := range built.origins {
		f.origins[name] = c.Path(origin)
	}
	// Another mh on PATH would be a warning.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(self, filepath.Join(bin, "mh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(c.Env.Root)
	return f
}

func buildPRFixture(t *testing.T) *prFixture {
	t.Helper()
	e := testutil.Env(t)
	f := &prFixture{t: t, hub: testutil.FakeGH(t), config: e.ConfigFile, tasks: filepath.Join(e.Root, "tasks"), origins: map[string]string{}, heads: map[int]string{}}
	text := "[paths]\ntasks_dir = \"" + f.tasks + "\"\n[identity]\nreview_marker = \"[mh]\"\ngithub_owner = \"acme\"\n[runner]\nkind = \"terminal\"\n"
	for _, name := range []string{"app", "web"} {
		f.origins[name] = testutil.OriginFor(t, "acme", name)
		clone := testutil.Clone(t, f.origins[name]) // before the pull requests, whose commits it would copy
		text += "[repos." + name + "]\npath = \"" + clone + "\"\nkind = \"github\"\n"
		if name == "app" {
			f.app = clone
		}
	}
	writeTestFile(t, e.ConfigFile, text)
	if err := os.Mkdir(f.tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	f.own = f.open("app", "")
	f.fork = f.open("app", testutil.Fork(t, f.origins["app"], "octocat"))
	f.web = f.open("web", "")
	return f
}

// open opens a pull request for a new branch of the repo or of its fork.
func (f *prFixture) open(name, fork string) (number int) {
	f.t.Helper()
	origin := f.origins[name]
	from := origin
	if fork != "" {
		from = fork
	}
	author := testutil.Clone(f.t, from)
	branch := fmt.Sprintf("b%d", len(f.heads))
	testutil.Git(f.t, author, "switch", "--quiet", "-c", branch)
	head := testutil.Commit(f.t, author, branch+".txt", branch+"\n", "Change "+branch)
	f.hub.Push(author, branch)
	if fork != "" {
		number = f.hub.OpenFork(origin, fork, branch, "main")
	} else {
		number = f.hub.Open(origin, branch, "main")
		f.hub.Edit(number, func(pr *fakegh.PR) { pr.Author = "octocat" })
	}
	f.heads[number] = head
	return number
}

func (f *prFixture) ref(number int) string { return fmt.Sprintf("acme/app#%d", number) }

// name is that of a review that begins with the pull request number of app.
func (f *prFixture) name(number int) string { return fmt.Sprintf("review-app-%d", number) }

// create makes a review without a session.
func (f *prFixture) create(args ...string) {
	f.t.Helper()
	if code, out, errOut := run(f.t, append([]string{"review", "--no-run"}, args...)...); code != ExitOK || errOut != "" {
		f.t.Fatalf("mh review %q: exit %d, stderr %q\n%s", args, code, errOut, out)
	}
}

// refused checks that mh refuses with this error, and that neither a task nor the repo app changes.
func (f *prFixture) refused(wantCode int, want string, args ...string) {
	f.t.Helper()
	state := func() map[string]string {
		files := testutil.Tree(f.t, f.tasks)
		files["refs"] = testutil.Git(f.t, f.app, "for-each-ref")
		return files
	}
	before := state()
	code, out, errOut := run(f.t, args...)
	if wantCode == ExitUsage {
		errOut, _, _ = strings.Cut(errOut, "\nRun 'mh ")
	}
	if code != wantCode || out != "" || strings.TrimSuffix(errOut, "\n") != "mh: "+want {
		f.t.Errorf("%q: exit %d, stdout %q, stderr:\n%s\nwant:\nmh: %s", args, code, out, errOut, want)
	}
	if !maps.Equal(before, state()) {
		f.t.Errorf("%q changed something", args)
	}
}

// wantPRs checks the pull requests of a task, and that each has a detached worktree at its
// head, and its data.
func (f *prFixture) wantPRs(name string, want ...string) {
	f.t.Helper()
	dir := filepath.Join(f.tasks, name)
	file, err := task.Load(dir)
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, w := range file.Worktrees {
		got = append(got, w.Dir)
		wt := filepath.Join(dir, w.Dir)
		if at := testutil.Git(f.t, wt, "rev-parse", "HEAD"); at != f.heads[w.PR] || w.Head != at || w.Branch != "" {
			f.t.Errorf("%s is at %s, want %s; recorded %+v", w.Dir, at, f.heads[w.PR], w)
		}
		if branch, err := gitx.CurrentBranch(context.Background(), wt); err != nil || branch != "" {
			f.t.Errorf("%s is on branch %q, %v", w.Dir, branch, err)
		}
		for _, file := range []string{"pr.json", "full.diff", "threads.json", "rounds.json"} {
			if _, err := os.Stat(filepath.Join(dir, "prs", w.Dir, file)); err != nil {
				f.t.Error(err)
			}
		}
	}
	if !slices.Equal(got, want) {
		f.t.Errorf("%s has %q, want %q", name, got, want)
	}
}

func TestReviewNew(t *testing.T) {
	f := newPRFixture(t)
	files := func() map[string]string {
		tree := testutil.Tree(t, f.app)
		maps.DeleteFunc(tree, func(path, _ string) bool { return strings.HasPrefix(path, filepath.Join(f.app, ".git")) })
		tree["branches"] = testutil.Git(t, f.app, "for-each-ref", "refs/heads")
		tree["HEAD"] = testutil.Git(t, f.app, "symbolic-ref", "HEAD")
		tree["status"] = testutil.Git(t, f.app, "status", "--porcelain")
		return tree
	}
	before := files()
	for _, n := range []int{f.own, f.fork} {
		if has, err := gitx.CommitExists(context.Background(), f.app, f.heads[n]); err != nil || has {
			t.Fatalf("the main checkout has #%d already: %v, %v", n, has, err)
		}
	}

	// One of them twice, in two of the forms.
	code, out, errOut := run(t, "review", f.ref(f.fork), "https://github.com/Acme/App/pull/"+fmt.Sprint(f.own)+"/files#r1", fmt.Sprintf("app#%d", f.own), "--no-run", "--reviewer", ",haiku")
	name := f.name(f.fork)
	dir := filepath.Join(f.tasks, name)
	want := "\ntask " + name + ": " + dir + " (created)\n  role reviewer: agy, model haiku, effort high, as a separate process (another harness than the coordinator's), with auto permissions\n" +
		fmt.Sprintf("  %s: ready, app-pr-%d at %s\n", f.ref(f.fork), f.fork, f.heads[f.fork][:12]) +
		fmt.Sprintf("  %s: ready, app-pr-%d at %s\n", f.ref(f.own), f.own, f.heads[f.own][:12])
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
	}
	f.wantPRs(name, fmt.Sprintf("app-pr-%d", f.fork), fmt.Sprintf("app-pr-%d", f.own))
	if after := files(); !maps.Equal(before, after) {
		t.Errorf("the main checkout has\n%v\nand had\n%v", after, before)
	}
	file, err := task.Load(dir)
	if err != nil || file.TaskType().Name != "review" || file.Playbook != "guided" || file.Roles["reviewer"]["model"] != "haiku" {
		t.Errorf("%+v, %v", file, err)
	}
	_, out, _ = run(t, "task", "events", name)
	if strings.Count(out, "worktree.added") != 2 || !strings.Contains(out, "task.created") {
		t.Errorf("events:\n%s", out)
	}

	// With another name, and a repo that has the pull request's of its own.
	f.create(fmt.Sprintf("web#%d", f.web), "--name", "w1")
	f.wantPRs("w1", fmt.Sprintf("web-pr-%d", f.web))
}

// In a registered repo, its worktrees and a review's folder, a number is enough.
func TestReviewByNumber(t *testing.T) {
	f := newPRFixture(t)
	outside, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	n := fmt.Sprint(f.own)
	f.refused(ExitUsage, n+" isn't enough here: outside a registered repo, write it as owner/repo#"+n, "review", n)
	t.Chdir(f.app)
	f.create(n)
	f.wantPRs(f.name(f.own), "app-pr-"+n)

	// In the task's folder, which is in no repo.
	t.Chdir(filepath.Join(f.tasks, f.name(f.own)))
	setTerminal(t, true)
	testutil.StubClaude(t)
	execs := countExecs(t)
	if code, out, errOut := run(t, "review", n); code != ExitOK || *execs != 1 {
		t.Errorf("the task's own: exit %d, %d launches, stderr %q\n%s", code, *execs, errOut, out)
	}
	f.refused(ExitUsage, fmt.Sprintf("%d isn't enough here: outside a registered repo, write it as owner/repo#%d", f.fork, f.fork), "review", fmt.Sprint(f.fork))
	t.Chdir("app-pr-" + n)
	if code, out, errOut := run(t, "review", "add", fmt.Sprint(f.fork)); code != ExitOK || errOut != "" {
		t.Errorf("add in a worktree: exit %d, stderr %q\n%s", code, errOut, out)
	}
	f.wantPRs(f.name(f.own), "app-pr-"+n, fmt.Sprintf("app-pr-%d", f.fork))

	t.Chdir(outside)
	f.refused(ExitUsage, `"app#1" needs the repo's owner: write it as owner/app#1, or set identity.github_owner`, "review", "app#1", "--set", "identity.github_owner=")
}

func TestReviewStartsSession(t *testing.T) {
	f := newPRFixture(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	t.Setenv("MH_TEST_AS_MH", "1") // for the mh in front of the session's command
	t.Setenv("MH_SET", "runner.kind=tmux")
	set := []string{"--set", "runner.tmux.socket=" + sock}
	name := f.name(f.own)
	dir := filepath.Join(f.tasks, name)
	code, out, errOut := run(t, append([]string{"review", f.ref(f.own)}, set...)...)
	if code != ExitOK || !strings.Contains(out, "coordinator started in tmux session home, window "+name) || errOut != "" {
		t.Fatalf("exit %d, stderr %q\n%s", code, errOut, out)
	}
	end := "[/mh:new-task]\nPWD " + dir + "\nENV coordinator " + name + "\n"
	if got := waitCalls(t, log, 1); !strings.HasSuffix(got, end) {
		t.Errorf("launched %q, want at the end %q", got, end)
	}

	// Again, it opens that task.
	waitShell(t, sock, "=home:"+name+".1")
	code, out, errOut = run(t, append([]string{"review", f.ref(f.own)}, set...)...)
	if code != ExitOK || !strings.HasPrefix(out, "coordinator started in tmux session home, window "+name) || errOut != "" {
		t.Errorf("again: exit %d, stderr %q\n%s", code, errOut, out)
	}
	waitCalls(t, log, 2)

	// A failed start is only a warning, as in mh task new.
	code, _, errOut = run(t, "review", f.ref(f.fork), "--set", "runner.kind=terminal", "--here")
	if code != ExitOK || errOut != "" {
		t.Errorf("without a terminal: exit %d, stderr %q", code, errOut)
	}
	testutil.FailTmux(t, "new-window")
	code, out, errOut = run(t, append([]string{"review", fmt.Sprintf("web#%d", f.web)}, set...)...)
	if code != ExitOK || !strings.Contains(out, ": ready, ") || !strings.Contains(errOut, fmt.Sprintf("mh: start it later with: mh task run review-web-%d\n", f.web)) {
		t.Errorf("a failing tmux: exit %d, stderr %q\n%s", code, errOut, out)
	}
}

func TestReviewFailedWorktree(t *testing.T) {
	f := newPRFixture(t)
	setTerminal(t, true)
	testutil.StubClaude(t)
	execs := countExecs(t)
	good := f.heads[f.fork]
	// GitHub names a head that it doesn't give out.
	f.hub.Edit(f.fork, func(pr *fakegh.PR) { pr.Head = strings.Repeat("a", 40) })
	name := f.name(f.own)
	dir := filepath.Join(f.tasks, name)
	addLine := "cd " + dir + " && mh review add '" + f.ref(f.fork) + "'"
	code, out, errOut := run(t, "review", f.ref(f.own), f.ref(f.fork))
	if code != ExitFailure || *execs != 0 || !strings.Contains(out, "  "+f.ref(f.own)+": ready, ") || !strings.Contains(out, "  "+f.ref(f.fork)+": FAILED: not fetched: GitHub gave another head") {
		t.Errorf("exit %d, %d launches\n%s", code, *execs, out)
	}
	want := "mh: not starting the coordinator; once the others are there, run: mh task run " + name + "\n" +
		"mh: no worktree for " + f.ref(f.fork) + "; to try again, run: " + addLine + "\n"
	if errOut != want {
		t.Errorf("stderr %q, want %q", errOut, want)
	}
	f.wantPRs(name, fmt.Sprintf("app-pr-%d", f.own))

	// Nothing has the missing one, and the name of the first is taken by a review.
	f.refused(ExitFailure, "these pull requests aren't all in one task, and nothing was changed:\n  "+f.ref(f.own)+": "+name+"\n  "+f.ref(f.fork)+": no task\n"+
		"Open a task with mh task run <task>. mh review add <pr>, run in its folder, adds one that has no task", "review", f.ref(f.own), f.ref(f.fork))

	t.Chdir(dir)
	if code, out, errOut := run(t, "review", "add", f.ref(f.fork)); code != ExitFailure || !strings.Contains(out, "FAILED") || !strings.HasSuffix(errOut, addLine+"\n") {
		t.Errorf("add fails too: exit %d, stderr %q\n%s", code, errOut, out)
	}
	f.hub.Edit(f.fork, func(pr *fakegh.PR) { pr.Head = good })
	further := f.open("app", "")
	code, out, errOut = run(t, "review", "add", f.ref(f.fork), fmt.Sprintf("web#%d", f.web), f.ref(further), f.ref(f.own))
	if code != ExitOK || errOut != "" || !strings.HasPrefix(out, "  "+f.ref(f.own)+": there already\n  "+f.ref(f.fork)+": ready, ") {
		t.Errorf("add: exit %d, stderr %q\n%s", code, errOut, out)
	}
	f.wantPRs(name, fmt.Sprintf("app-pr-%d", f.own), fmt.Sprintf("app-pr-%d", f.fork), fmt.Sprintf("web-pr-%d", f.web), fmt.Sprintf("app-pr-%d", further))
	if *execs != 0 {
		t.Errorf("%d launches", *execs)
	}
}

// Without all its data, a pull request still has its worktree, and the session starts.
func TestReviewDataFails(t *testing.T) {
	f := newPRFixture(t)
	setTerminal(t, true)
	testutil.StubClaude(t)
	execs := countExecs(t)
	f.hub.Edit(f.own, func(pr *fakegh.PR) { pr.Open = 1 }) // a thread that the fake can't describe
	code, out, errOut := run(t, "review", f.ref(f.own))
	if code != ExitOK || *execs != 1 || !strings.Contains(out, ": ready, ") || !strings.HasPrefix(errOut, "mh: warning: "+f.ref(f.own)+" has a worktree, but not all of its data: not looked up: ") ||
		!strings.Contains(errOut, "; to try again, run: mh review refresh "+f.name(f.own)+"\n") {
		t.Errorf("exit %d, %d launches, stderr %q\n%s", code, *execs, errOut, out)
	}
}

func TestReviewExisting(t *testing.T) {
	f := newPRFixture(t)
	setTerminal(t, true)
	testutil.StubClaude(t)
	execs := countExecs(t)
	f.create(f.ref(f.own), f.ref(f.fork))
	name := f.name(f.own)
	dir := filepath.Join(f.tasks, name)

	// Without GitHub, and also once it's closed.
	f.hub.Offline()
	for i, args := range [][]string{{f.ref(f.own)}, {f.ref(f.fork), f.ref(f.own)}, {f.ref(f.own), "--here"}, {f.ref(f.fork), "--reviewer", ",haiku"}} {
		if code, out, errOut := run(t, append([]string{"review"}, args...)...); code != ExitOK || *execs != i+1 || errOut != "" {
			t.Errorf("%q: exit %d, %d launches, stderr %q\n%s", args, code, *execs, errOut, out)
		}
	}
	if file, err := task.Load(dir); err != nil || file.Roles["reviewer"]["model"] != "haiku" {
		t.Errorf("the role flag changed nothing: %+v, %v", file, err)
	}
	for _, flag := range []string{"--name=x", "--no-run"} {
		flagName, _, _ := strings.Cut(flag, "=")
		f.refused(ExitUsage, "the task "+name+" has the pull requests already, and "+flagName+" is only for a new one", "review", f.ref(f.own), flag)
	}
	t.Setenv("MH_ROLE", "builder")
	f.refused(ExitFailure, "mh review with --profile, --role or a per-role flag is refused for the builder (MH_ROLE=builder); only the coordinator does this", "review", f.ref(f.own), "--reviewer", ",opus")
	t.Setenv("MH_ROLE", "")
	f.hub.Online()

	f.create(fmt.Sprintf("web#%d", f.web))
	web := fmt.Sprintf("review-web-%d", f.web)
	mixed := func(lines string) string {
		return "these pull requests aren't all in one task, and nothing was changed:\n  " + lines +
			"\nOpen a task with mh task run <task>. mh review add <pr>, run in its folder, adds one that has no task"
	}
	f.refused(ExitFailure, mixed(f.ref(f.own)+": "+name+fmt.Sprintf("\n  acme/web#%d: ", f.web)+web), "review", f.ref(f.own), fmt.Sprintf("web#%d", f.web))
	f.refused(ExitFailure, mixed("acme/app#999: no task\n  "+f.ref(f.own)+": "+name), "review", "app#999", f.ref(f.own))

	freeze(t, f.tasks, name, "")
	before := *execs
	if code, _, errOut := run(t, "review", f.ref(f.own)); code != ExitFailure || !strings.HasPrefix(errOut, "mh: "+name+" is frozen") || *execs != before {
		t.Errorf("a frozen one: exit %d, stderr %q", code, errOut)
	}
}

func TestReviewRefuses(t *testing.T) {
	f := newPRFixture(t)
	lib := testutil.OriginFor(t, "acme", "lib")
	other := testutil.OriginFor(t, "octocat", "app")
	gone := testutil.OriginFor(t, "acme", "gone")
	f.origins["lib"], f.origins["other"], f.origins["gone"] = lib, other, gone
	unregistered, sameName, hidden := f.open("lib", ""), f.open("other", ""), f.open("gone", "")
	f.hub.Hide(gone)
	issue := f.hub.OpenIssue(f.origins["app"])
	merged, closed := f.open("app", ""), f.open("app", "")
	f.hub.Close(closed)
	f.hub.Edit(merged, func(pr *fakegh.PR) { pr.State = "MERGED" })

	const head = "nothing was changed, since there are problems:\n  "
	lines := map[string]string{
		f.ref(issue):  f.ref(issue) + ": it's an issue, not a pull request",
		f.ref(merged): f.ref(merged) + ": it's merged already",
		f.ref(closed): f.ref(closed) + ": it's closed",
		f.ref(999):    f.ref(999) + ": there's no pull request with that number",
		// GitHub would refuse the whole request for it.
		"acme/app#99999999999":                   "acme/app#99999999999: there's no pull request with that number",
		fmt.Sprintf("acme/lib#%d", unregistered): fmt.Sprintf("acme/lib#%d: acme/lib isn't registered; to do that, run: mh repo add https://github.com/acme/lib", unregistered),
		fmt.Sprintf("octocat/app#%d", sameName):  fmt.Sprintf("octocat/app#%d: octocat/app isn't registered; to do that, run: mh repo add https://github.com/octocat/app --name octocat-app", sameName),
	}
	for arg, want := range lines {
		f.refused(ExitFailure, head+want, "review", arg)
	}
	hiddenRef := fmt.Sprintf("acme/gone#%d", hidden)
	f.refused(ExitFailure, head+hiddenRef+": acme/gone isn't registered; to do that, run: mh repo add https://github.com/acme/gone\n  "+
		hiddenRef+": gh can't see acme/gone: there's no such repo, or your login has no access to it", "review", hiddenRef)

	// All of them at once, next to a good one.
	f.refused(ExitFailure, head+lines[f.ref(issue)]+"\n  "+lines[f.ref(closed)]+"\n  "+lines[f.ref(999)],
		"review", f.ref(f.own), f.ref(issue), f.ref(closed), f.ref(999))

	// The name.
	if err := os.MkdirAll(filepath.Join(f.tasks, f.name(f.own)), 0o755); err != nil {
		t.Fatal(err)
	}
	f.refused(ExitFailure, head+filepath.Join(f.tasks, f.name(f.own))+" exists already; choose another name with --name\n  "+lines[f.ref(999)],
		"review", f.ref(f.own), f.ref(999))
	newReview(t, "rev")
	if code, _, errOut := run(t, "task", "new", "dev", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	f.refused(ExitFailure, head+"the review task rev exists already; to add to it, run: cd "+filepath.Join(f.tasks, "rev")+" && mh review add '"+f.ref(f.fork)+"'",
		"review", f.ref(f.fork), "--name", "rev")
	f.refused(ExitFailure, head+"there's a task dev already, which isn't a review; choose another name with --name", "review", f.ref(f.fork), "--name", "dev")

	f.refused(ExitFailure, `no profile named "nope"; want one of test (nothing was changed)`, "review", f.ref(f.fork), "--profile", "nope")
	f.hub.LoggedOut()
	f.refused(ExitFailure, head+"GitHub couldn't be asked: gh isn't logged in", "review", f.ref(f.fork), f.ref(f.own), "--name", "x")
	f.hub.Online()

	// A repo that's there, but not as one on GitHub.
	if code, _, errOut := run(t, "review", f.ref(f.fork), "--set", "repos.app.kind=git"); code != ExitFailure ||
		!strings.Contains(errOut, "repo app has an origin of that name, but the kind git: if it's on GitHub, set its kind to github in the config") {
		t.Errorf("another kind: exit %d, stderr %q", code, errOut)
	}
}

// Of two repos with one origin, the first by name has it.
func TestReviewRepoTwice(t *testing.T) {
	f := newPRFixture(t)
	writeTestFile(t, filepath.Join(filepath.Dir(f.config), "config.d", "more.toml"), "[repos.aaa]\npath = \""+testutil.Clone(t, f.origins["app"])+"\"\nkind = \"github\"\n")
	code, out, errOut := run(t, "review", f.ref(f.own), "--no-run")
	if code != ExitOK || !strings.Contains(out, fmt.Sprintf(": ready, aaa-pr-%d at ", f.own)) || !strings.HasSuffix(out, "\n    note: acme/app is registered more than once; this is aaa, not app\n") || errOut != "" {
		t.Errorf("exit %d, stderr %q\n%s", code, errOut, out)
	}
	// In a folder of the other, a number is one of that.
	t.Chdir(f.app)
	f.create(fmt.Sprint(f.fork))
	name, folder := f.name(f.fork), fmt.Sprintf("app-pr-%d", f.fork)
	f.wantPRs(name, folder)

	// A missing worktree is made again for the repo that it was recorded with.
	t.Chdir(filepath.Join(f.tasks, name))
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = run(t, "review", "add", f.ref(f.fork))
	if want := fmt.Sprintf("  %s: ready, %s at %s\n", f.ref(f.fork), folder, f.heads[f.fork][:12]); code != ExitOK || out != want || errOut != "" {
		t.Errorf("made again: exit %d, stderr %q, stdout %q, want %q", code, errOut, out, want)
	}
	f.wantPRs(name, folder)
}

// Neither init nor a hook of the author's tree runs when a worktree is made.
func TestReviewUntrustedTree(t *testing.T) {
	f := newPRFixture(t)
	writeTestFile(t, filepath.Join(filepath.Dir(f.config), "config.d", "init.toml"), "[repos.app]\ninit = [\""+testutil.TreeInit+"\"]\n")
	code := testutil.NewTreeCode(t, f.app)
	var refs []string
	var head string
	for _, branch := range []string{"one", "two"} {
		author := testutil.Clone(t, f.origins["app"])
		testutil.Git(t, author, "switch", "--quiet", "-c", branch)
		head = code.Commit(t, author, "author")
		f.hub.Push(author, branch)
		n := f.hub.Open(f.origins["app"], branch, "main")
		f.heads[n] = head
		refs = append(refs, f.ref(n))
	}
	code.Ran(t)
	f.create(refs[0], "--name", "r1")
	t.Chdir(filepath.Join(f.tasks, "r1"))
	if code, out, errOut := run(t, "review", "add", refs[1]); code != ExitOK || errOut != "" {
		t.Fatalf("add: exit %d, stderr %q\n%s", code, errOut, out)
	}
	if ran := code.Ran(t); ran != nil {
		t.Errorf("ran %q", ran)
	}

	// Without mh's care, they do.
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "--detach", filepath.Join(t.TempDir(), "wt"), head)
	if ran := code.Ran(t); len(ran) == 0 {
		t.Error("control: nothing ran")
	}
	if code, _, errOut := run(t, "task", "new", "dev", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	if ran := code.Ran(t); !slices.Contains(ran, "user init.sh") {
		t.Errorf("control: init didn't run, only %q", ran)
	}
}

func TestReviewUsage(t *testing.T) {
	f := newPRFixture(t)
	own := f.ref(f.own)
	for _, tc := range []struct {
		want string
		args []string
	}{
		{"name a pull request; only a terminal has the menu of those that wait for your review", nil},
		{`unknown command "refersh" for "mh review"`, []string{"refersh"}},
		{`unknown command "0" for "mh review"`, []string{"0"}},
		{"\"add\" isn't a pull request; give " + prForms, []string{own, "add"}},
		{"\"https://github.com/acme/app/issues/1\" isn't a pull request; give " + prForms, []string{"https://github.com/acme/app/issues/1"}},
		{"\"nope\" isn't a pull request; give " + prForms, []string{"add", "nope"}},
		{"requires at least 1 arg(s), only received 0", []string{"add"}},
		{"a review task has no builder; its roles are coordinator, explorer, reviewer", []string{own, "--builder", ",opus"}},
		{"a review task has no builder; its roles are coordinator, explorer, reviewer", []string{own, "--role", "builder.model=opus"}},
		{"--profile needs a profile name", []string{own, "--profile", ""}},
		{"--here starts the coordinator, so it can't be combined with --no-run", []string{own, "--here", "--no-run"}},
		{`invalid name "": use lowercase letters, digits, '.', '_' and '-', starting with a letter or digit`, []string{own, "--name", ""}},
	} {
		f.refused(ExitUsage, tc.want, append([]string{"review"}, tc.args...)...)
	}
	if code, out, _ := run(t, "review", "--help"); code != ExitOK || !strings.Contains(out, "\n  refresh ") || !strings.Contains(out, "\n  add ") {
		t.Errorf("--help: exit %d\n%s", code, out)
	}
}

func TestReviewAdd(t *testing.T) {
	f := newPRFixture(t)
	f.create(f.ref(f.own))
	f.create(fmt.Sprintf("web#%d", f.web))
	name := f.name(f.own)
	dir := filepath.Join(f.tasks, name)
	outside, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MH_TASK", name)
	f.refused(ExitFailure, "mh review add works on the task whose folder it runs in, and "+outside+" isn't in one", "review", "add", f.ref(f.fork))

	t.Chdir(dir)
	const head = "nothing was changed, since there are problems:\n  "
	f.refused(ExitFailure, fmt.Sprintf("%sacme/web#%d: it's in the task review-web-%d already\n  %s: there's no pull request with that number", head, f.web, f.web, f.ref(999)),
		"review", "add", f.ref(f.fork), fmt.Sprintf("web#%d", f.web), f.ref(999))

	// One that's there isn't asked about. Without its folder, it's made again.
	f.hub.Offline()
	if code, out, errOut := run(t, "review", "add", f.ref(f.own)); code != ExitOK || out != "  "+f.ref(f.own)+": there already\n" || errOut != "" {
		t.Errorf("there already: exit %d, stderr %q\n%s", code, errOut, out)
	}
	f.hub.Online()
	f.hub.Comment(f.own, "octocat", "Before")
	if code, _, errOut := run(t, "review", "refresh"); code != ExitOK {
		t.Fatal(errOut)
	}
	f.hub.Comment(f.own, "octocat", "After")
	if err := os.RemoveAll(filepath.Join(dir, fmt.Sprintf("app-pr-%d", f.own))); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := run(t, "review", "add", f.ref(f.own)); code != ExitOK || !strings.HasPrefix(out, "  "+f.ref(f.own)+": ready, ") ||
		!strings.HasSuffix(out, "\n    note: answers that are new since the last refresh: 1\n") || errOut != "" {
		t.Errorf("made again: exit %d, stderr %q\n%s", code, errOut, out)
	}
	f.wantPRs(name, fmt.Sprintf("app-pr-%d", f.own))

	windDown(t, dir)
	refused := func(want string) {
		t.Helper()
		before := testutil.Tree(t, f.tasks)
		requests := len(f.hub.Requests())
		if code, out, errOut := run(t, "review", "add", f.ref(f.fork)); code != ExitFailure || out != "" || !strings.HasPrefix(errOut, "mh: "+name+want) {
			t.Errorf("exit %d, stderr %q\n%s", code, errOut, out)
		}
		if !maps.Equal(before, testutil.Tree(t, f.tasks)) || len(f.hub.Requests()) != requests {
			t.Error("it changed something, or asked GitHub")
		}
	}
	refused(" is winding down since ")
	freeze(t, f.tasks, name, "")
	refused(" is frozen")
}

// The record moves on when a missing worktree is made again, so what's new since then is said.
func TestReviewAddAgain(t *testing.T) {
	f := newPRFixture(t)
	f.create(f.ref(f.own), f.ref(f.fork))
	t.Chdir(filepath.Join(f.tasks, f.name(f.own)))
	again := func(number int, notes string) {
		t.Helper()
		folder := fmt.Sprintf("app-pr-%d", number)
		if err := os.RemoveAll(folder); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := run(t, "review", "add", f.ref(number))
		if want := fmt.Sprintf("  %s: ready, %s at %s\n", f.ref(number), folder, f.heads[number][:12]) + notes; code != ExitOK || out != want || errOut != "" {
			t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
		}
	}

	// New commits.
	before := f.heads[f.own]
	author := testutil.Clone(t, f.origins["app"])
	testutil.Git(t, author, "switch", "--quiet", "b0")
	f.heads[f.own] = testutil.Commit(t, author, "b0.txt", "more\n", "Change b0 again")
	f.hub.Push(author, "b0")
	again(f.own, "    note: the worktree was at "+before[:12]+" before\n")
	again(f.own, "")

	// An answer, where there was none at the last refresh.
	f.hub.Comment(f.fork, "octocat", "First")
	again(f.fork, "    note: answers that are new since the last refresh: 1\n")
	again(f.fork, "")
	f.wantPRs(f.name(f.own), fmt.Sprintf("app-pr-%d", f.own), fmt.Sprintf("app-pr-%d", f.fork))
}

// A folder that git can't use any more isn't taken for the worktree.
func TestReviewAddBroken(t *testing.T) {
	f := newPRFixture(t)
	f.create(f.ref(f.own), f.ref(f.fork))
	dir := filepath.Join(f.tasks, f.name(f.own))
	own, fork := fmt.Sprintf("app-pr-%d", f.own), fmt.Sprintf("app-pr-%d", f.fork)
	t.Chdir(dir)
	remove := func(path string) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	clone := func(to string) { testutil.Git(t, dir, "clone", "--quiet", f.origins["app"], to) }
	broken := func(number int, want string) {
		t.Helper()
		before := testutil.Tree(t, dir)
		code, out, errOut := run(t, "review", "add", f.ref(number))
		if code != ExitFailure || out != "" || !strings.HasPrefix(errOut, "mh: nothing was changed, since there are problems:\n  "+f.ref(number)+": "+want) ||
			!strings.HasSuffix(errOut, "; once that folder is removed, mh review add makes the worktree again\n") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if !maps.Equal(before, testutil.Tree(t, dir)) {
			t.Error("it changed something")
		}
	}

	// The main checkout was cloned again, and knows nothing of the worktrees.
	remove(f.app)
	clone(f.app)
	broken(f.own, filepath.Join(dir, own)+" exists and isn't a worktree: ")
	// Something else is in the folder's place.
	remove(fork)
	writeTestFile(t, filepath.Join(fork, "notes.txt"), "mine\n")
	broken(f.fork, filepath.Join(dir, fork)+" exists and isn't a worktree")
	remove(fork)
	other := filepath.Join(t.TempDir(), "app")
	clone(other)
	testutil.Git(t, other, "worktree", "add", "--quiet", "--detach", filepath.Join(dir, fork))
	broken(f.fork, filepath.Join(dir, fork)+" is a worktree of "+other+", not of app's main checkout "+f.app)

	remove(own)
	remove(fork)
	if code, out, errOut := run(t, "review", "add", f.ref(f.own), f.ref(f.fork)); code != ExitOK || strings.Count(out, ": ready, ") != 2 || errOut != "" {
		t.Errorf("made again: exit %d, stderr %q\n%s", code, errOut, out)
	}
	f.wantPRs(f.name(f.own), own, fork)
}

func TestReviewMenu(t *testing.T) {
	f := newPRFixture(t)
	f.create(f.ref(f.own))
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	index, err := review.NewIndex(context.Background(), l)
	if err != nil {
		t.Fatal(err)
	}
	pr := func(owner, name string, n int, title string) github.Found {
		return github.Found{PRRef: github.PRRef{Slug: github.Slug{Owner: owner, Name: name}, Number: n}, Title: title, Author: "octocat", Draft: n == 7}
	}
	found := []github.Found{pr("acme", "app", f.own, "One"), pr("Acme", "App", f.fork, "Two\x1b[2J\nthree"), pr("acme", "lib", 7, "Four")}
	choose := func(input string, found []github.Found, leftOut int) (string, string, error) {
		var out strings.Builder
		chosen, err := chooseReviews(strings.NewReader(input), &out, 0, index, found, leftOut)
		var names []string
		for _, t := range chosen {
			names = append(names, t.String()+"="+t.Repo)
		}
		return strings.Join(names, " "), out.String(), err
	}
	got, out, err := choose("2, 1 2\n", found, 2)
	if want := fmt.Sprintf("acme/app#%d=app acme/app#%d=app", f.fork, f.own); err != nil || got != want {
		t.Errorf("chose %q, %v; want %q", got, err, want)
	}
	want := fmt.Sprintf(`Open pull requests that wait for your review:
    PULL REQUEST  AUTHOR   NOTE                        TITLE
1)  acme/app#%d    octocat  task review-app-%d           One
2)  Acme/App#%d    octocat                              Two [2J three
3)  acme/lib#7    octocat  repo not registered; draft  Four
gh has no access to 2 more of them
Which ones, for one task (numbers from the first column, comma-separated): `, f.own, f.own, f.fork)
	if out != want {
		t.Errorf("the menu:\n%s\nwant:\n%s", out, want)
	}
	for input, want := range map[string]string{"": "no pull requests chosen", "\n": "no pull requests chosen", "4\n": `"4" isn't a number from 1 to 3`, "0\n": `"0" isn't a number from 1 to 3`, "x\n": `"x" isn't a number from 1 to 3`} {
		if _, _, err := choose(input, found, 0); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", input, err, want)
		}
	}
	if got, out, err := choose("", nil, 1); got != "" || err != nil || out != "no open pull requests wait for your review\ngh has no access to 1 more of them\n" {
		t.Errorf("none: %q, %v\n%s", got, err, out)
	}
}

func TestResolvePR(t *testing.T) {
	f := newPRFixture(t)
	f.create(f.ref(f.fork), fmt.Sprintf("web#%d", f.web))
	issue := f.hub.OpenIssue(f.origins["app"])
	if code, _, errOut := run(t, "task", "new", "dev", "--repos", "app", "--from", f.ref(issue), "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	name := f.name(f.fork)
	for hint, want := range map[string]string{
		f.ref(f.fork): name, strings.ToUpper(f.ref(f.fork)): name, fmt.Sprintf("acme/web#%d", f.web): name,
		fmt.Sprintf("https://github.com/acme/app/pull/%d/commits", f.fork): name,
		f.ref(issue): "dev", f.ref(f.own): "", fmt.Sprintf("acme/web#%d", f.fork): "", fmt.Sprintf("https://github.com/acme/app/pull/%d", f.own): "",
	} {
		code, out, errOut := run(t, "task", "resolve", hint)
		wantCode, wantOut := ExitOK, "found\n"+want+"\t"+filepath.Join(f.tasks, want)+"\n"
		if want == "" {
			wantCode, wantOut = ExitFailure, "none\n"
		}
		if code != wantCode || out != wantOut || errOut != "" {
			t.Errorf("%s: exit %d, stderr %q, stdout %q, want %q", hint, code, errOut, out, wantOut)
		}
	}
	// As the argument of another command.
	if code, out, errOut := run(t, "review", "refresh", f.ref(f.fork)); code != ExitOK || strings.Count(out, "unchanged at") != 2 {
		t.Errorf("refresh: exit %d, stderr %q\n%s", code, errOut, out)
	}

	// mh task new still takes it for an issue, and then both have it.
	if code, _, errOut := run(t, "task", "new", "dev2", "--repos", "app", "--from", f.ref(f.fork), "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	if file, err := task.Load(filepath.Join(f.tasks, "dev2")); err != nil || !slices.Equal(file.Issues, []string{f.ref(f.fork)}) || file.TaskType().Name != "development" {
		t.Errorf("--from: %+v, %v", file, err)
	}
	if code, out, _ := run(t, "task", "resolve", f.ref(f.fork)); code != ExitFailure || !strings.HasPrefix(out, "ambiguous\ndev2\t") || !strings.Contains(out, "\n"+name+"\t") {
		t.Errorf("both: exit %d\n%s", code, out)
	}
}

// The whole command, with what GitHub answers, at a real terminal.
func TestReviewMenuAtTerminal(t *testing.T) {
	f := newPRFixture(t)
	sock := testutil.Tmux(t)
	f.hub.RequestReview(f.fork, fakegh.DefaultLogin)
	f.hub.RequestReview(f.web, fakegh.DefaultLogin)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MH_TEST_AS_MH", "1")
	tmuxOutput(t, sock, "new-session", "-d", "-s", "menu", "-x", "200", "-y", "50", self+" review --no-run; echo exit $?; exec sleep 1000")
	waitScreen(t, sock, "=menu:", "comma-separated):")
	tmuxOutput(t, sock, "send-keys", "-t", "=menu:", "1,2", "Enter")
	waitScreen(t, sock, "=menu:", "exit 0")
	tasks, err := task.List(f.tasks)
	if err != nil || len(tasks) != 1 || len(tasks[0].File.Worktrees) != 2 {
		t.Fatalf("%d tasks, %v", len(tasks), err)
	}
}

// waitScreen waits until the screen of a pane has want.
func waitScreen(t *testing.T, sock, pane, want string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		screen := tmuxOutput(t, sock, "capture-pane", "-p", "-J", "-t", pane)
		if strings.Contains(screen, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the screen never had %q:\n%s", want, screen)
		}
	}
}
