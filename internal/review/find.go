package review

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/task"
)

// AddCommand is the command that puts a pull request into an existing task.
const AddCommand = "mh review add"

// Target is a pull request to review.
type Target struct {
	github.PRRef
	Repo string   // mh's name for its repo, or "" if that isn't registered
	Also []string // other registered repos with the same origin
}

// Index has the registered repos on GitHub and the pull requests of the active tasks, as they
// were when it was made.
type Index struct {
	l     *config.Loaded
	tasks []*task.Entry
	prs   []task.PR
	repos []registered // by name
}

type registered struct {
	name, kind string
	slug       github.Slug
	err        error // why there's no slug
}

// NewIndex reads what's registered and the tasks, without asking GitHub.
func NewIndex(ctx context.Context, l *config.Loaded) (*Index, error) {
	c := l.Config
	tasks, err := task.List(c.Paths.TasksDir)
	if err != nil {
		return nil, err
	}
	x := &Index{l: l, tasks: tasks, prs: task.PRs(ctx, c, tasks)}
	for _, name := range slices.Sorted(maps.Keys(c.Repos)) {
		r := registered{name: name, kind: c.Repos[name].Kind}
		r.slug, r.err = github.Origin(ctx, c.Repos[name].Path)
		x.repos = append(x.repos, r)
	}
	return x, nil
}

// Target returns the pull request with the repo that's registered for it, the first by name.
func (x *Index) Target(ref github.PRRef) Target {
	t := Target{PRRef: ref}
	for _, r := range x.repos {
		switch {
		case r.err != nil || r.kind != repo.KindGitHub || !r.slug.Same(ref.Slug):
		case t.Repo == "":
			t.Repo, t.Slug = r.name, r.slug
		default:
			t.Also = append(t.Also, r.name)
		}
	}
	return t
}

var (
	shortPR  = regexp.MustCompile(`^([^/#]+)#([1-9][0-9]*)$`)
	numberPR = regexp.MustCompile(`^[1-9][0-9]*$`)
)

// IsArgument reports whether arg has one of the forms in which Targets takes a pull request.
func IsArgument(arg string) bool {
	_, _, ok := task.ParsePR(arg)
	return ok || shortPR.MatchString(arg) || numberPR.MatchString(arg)
}

// Targets reads pull requests as the user names them in the folder dir: by URL, as
// owner/repo#12, as repo#12 or as 12. Each is there once. An error is about the arguments.
func (x *Index) Targets(ctx context.Context, args []string, dir string) ([]Target, error) {
	var all []Target
	for _, arg := range args {
		t, err := x.parse(ctx, arg, dir)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(all, t.is) {
			all = append(all, t)
		}
	}
	return all, nil
}

func (t Target) is(o Target) bool { return t.Number == o.Number && t.Same(o.Slug) }

func (x *Index) parse(ctx context.Context, arg, dir string) (Target, error) {
	if slug, number, ok := task.ParsePR(arg); ok {
		return x.Target(github.PRRef{Slug: slug, Number: number}), nil
	}
	name, digits := "", arg
	if m := shortPR.FindStringSubmatch(arg); m != nil {
		name, digits = m[1], m[2]
	}
	number, err := strconv.Atoi(digits)
	if err != nil || number < 1 {
		return Target{}, fmt.Errorf("%q isn't a pull request: give its URL, owner/repo#12, repo#12 or 12", arg)
	}
	if name == "" {
		return x.byNumber(ctx, number, dir)
	}
	owner := x.l.Config.Identity.GithubOwner
	if owner == "" {
		return Target{}, fmt.Errorf("%q needs the repo's owner: write it as owner/%s, or set identity.github_owner", arg, arg)
	}
	slug, number, ok := task.ParsePR(owner + "/" + arg)
	if !ok {
		return Target{}, fmt.Errorf("%q names no repo on GitHub, with %q from identity.github_owner", arg, owner)
	}
	return x.Target(github.PRRef{Slug: slug, Number: number}), nil
}

// byNumber returns the pull request with that number of the task that dir is in, or else of
// the registered repo.
func (x *Index) byNumber(ctx context.Context, number int, dir string) (Target, error) {
	taskDir, in, err := task.Containing(x.l.Config.Paths.TasksDir, dir)
	if err != nil {
		return Target{}, err
	}
	var found []Target
	for _, pr := range x.prs {
		t := Target{PRRef: github.PRRef{Slug: pr.Slug, Number: number}, Repo: pr.Worktree.Repo}
		if in && pr.Entry.Dir == taskDir && pr.Worktree.PR == number && !slices.ContainsFunc(found, t.is) {
			if x.l.Config.Repos[t.Repo] == nil {
				t = x.Target(t.PRRef)
			}
			found = append(found, t)
		}
	}
	switch len(found) {
	case 0:
	case 1:
		return found[0], nil
	default:
		var full []string
		for _, t := range found {
			full = append(full, t.String())
		}
		return Target{}, fmt.Errorf("%d could be %s: write it in full", number, strings.Join(full, " or "))
	}

	common, err := gitx.CommonDir(gitx.WithoutHooks(ctx), dir)
	if err != nil {
		return Target{}, fmt.Errorf("%d isn't enough here: outside a registered repo, write it as owner/repo#%d", number, number)
	}
	main := filepath.Dir(common)
	name, _ := repo.ByPath(x.l.Config, main)
	i := slices.IndexFunc(x.repos, func(r registered) bool { return r.name == name })
	if i < 0 {
		return Target{}, fmt.Errorf("%d isn't enough here, since %s isn't a registered repo: write it as owner/repo#%d", number, main, number)
	}
	switch r := x.repos[i]; {
	case r.kind != repo.KindGitHub:
		return Target{}, fmt.Errorf("%d isn't enough here, since repo %s has the kind %s, not %s", number, name, r.kind, repo.KindGitHub)
	case r.err != nil:
		return Target{}, fmt.Errorf("%d isn't enough here, since the origin of repo %s can't be read: %w", number, name, r.err)
	default:
		return Target{PRRef: github.PRRef{Slug: r.slug, Number: number}, Repo: name}, nil
	}
}

// with returns the tasks that have a worktree for t.
func (x *Index) with(t Target) (tasks []*task.Entry) {
	for _, pr := range x.prs {
		if pr.Is(t.Slug, t.Number) && !slices.Contains(tasks, pr.Entry) {
			tasks = append(tasks, pr.Entry)
		}
	}
	return tasks
}

// TasksOf returns the names of the tasks that have a worktree for t.
func (x *Index) TasksOf(t Target) []string { return fullNames(x.with(t)) }

func fullNames(tasks []*task.Entry) (names []string) {
	for _, e := range tasks {
		names = append(names, e.FullName())
	}
	return names
}

// Task returns the task that has all of targets, or nil if none of them has one. Anything in
// between is an error.
func (x *Index) Task(targets []Target) (*task.Entry, error) {
	var all []*task.Entry // that have every target so far
	none, lines := true, []string{}
	for i, t := range targets {
		tasks := x.with(t)
		if i == 0 {
			all = slices.Clone(tasks)
		}
		all = slices.DeleteFunc(all, func(e *task.Entry) bool { return !slices.Contains(tasks, e) })
		what := "no task"
		if len(tasks) > 0 {
			none, what = false, strings.Join(fullNames(tasks), ", ")
		}
		lines = append(lines, fmt.Sprintf("%s: %s", t, what))
	}
	switch {
	case none:
		return nil, nil
	case len(all) == 1:
		return all[0], nil
	}
	return nil, fmt.Errorf("these pull requests aren't all in one task, and nothing was changed:\n  %s\n"+
		"Open a task with mh task run <task>. %s <pr>, run in its folder, adds one that has no task",
		strings.Join(lines, "\n  "), AddCommand)
}

// Name returns the name of a new task for targets, or "" if the repo of the first one isn't
// registered.
func Name(targets []Target) string {
	if targets[0].Repo == "" {
		return ""
	}
	return fmt.Sprintf("review-%s-%d", strings.ToLower(targets[0].Repo), targets[0].Number)
}

// Checked is an open pull request of a registered repo, with GitHub's answer about it.
type Checked struct {
	Target
	found details
}

// CheckNew asks GitHub about targets for a new task, whose name may be "" as from Name. The
// error lists everything that's in the way of the task.
func (x *Index) CheckNew(ctx context.Context, name string, targets []Target) ([]Checked, error) {
	var p problems
	if name != "" {
		if err := x.taken(name, targets); err != nil {
			p.add("", err.Error())
		}
	}
	return x.check(ctx, targets, p)
}

// taken returns an error if a new task can't have that name.
func (x *Index) taken(name string, targets []Target) error {
	dir := filepath.Join(x.l.Config.Paths.TasksDir, name)
	i := slices.IndexFunc(x.tasks, func(e *task.Entry) bool { return e.Name == name })
	if i < 0 {
		if _, err := os.Lstat(dir); err == nil {
			return fmt.Errorf("%s exists already; choose another name with --name", dir)
		}
		return nil
	}
	e := x.tasks[i]
	switch t, err := e.Type(); {
	case e.File == nil || err != nil:
		return fmt.Errorf("there's a task %s already; choose another name with --name", name)
	case !t.Allows(AddCommand):
		return fmt.Errorf("there's a task %s already, which isn't a review; choose another name with --name", name)
	}
	return fmt.Errorf("the review task %s exists already; to add to it, run: %s", name, AddLine(e.Dir, targets))
}

// RefreshLine returns the command line that refreshes the task.
func RefreshLine(taskName string) string {
	return "mh review refresh " + runner.Quote([]string{taskName})
}

// AddLine returns the command line that adds targets to the task in dir.
func AddLine(dir string, targets []Target) string {
	argv := strings.Fields(AddCommand)
	for _, t := range targets {
		argv = append(argv, t.String())
	}
	return "cd " + runner.Quote([]string{dir}) + " && " + runner.Quote(argv)
}

// CheckAdd asks GitHub about those of targets for which the task e has no worktree yet, or
// whose folder is gone. there are the others. The error lists everything that's in the way.
func (x *Index) CheckAdd(ctx context.Context, e *task.Entry, targets []Target) (add []Checked, there []Target, err error) {
	var p problems
	var missing []Target
	for _, t := range targets {
		i := slices.IndexFunc(x.prs, func(pr task.PR) bool { return pr.Entry.Dir == e.Dir && pr.Is(t.Slug, t.Number) })
		if i >= 0 {
			w := x.prs[i].Worktree
			has, err := task.HasPRWorktree(ctx, x.l.Config, e.Dir, w)
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if err != nil {
				p.add(t.String(), fmt.Sprintf("%v; once that folder is removed, %s makes the worktree again", err, AddCommand))
				continue
			}
			if has {
				there = append(there, t)
				continue
			}
			if x.l.Config.Repos[w.Repo] != nil {
				t.Repo, t.Also = w.Repo, nil // it gets that folder again
			}
		} else if others := x.TasksOf(t); len(others) > 0 {
			p.add(t.String(), "it's in the task "+strings.Join(others, ", ")+" already")
		}
		missing = append(missing, t)
	}
	add, err = x.check(ctx, missing, p)
	return add, there, err
}

// check asks GitHub about targets. p has the problems from before.
func (x *Index) check(ctx context.Context, targets []Target, p problems) ([]Checked, error) {
	var refs []github.PRRef
	for _, t := range targets {
		refs = append(refs, t.PRRef)
		if t.Repo == "" {
			p.add(t.String(), x.unregistered(t.Slug))
		}
	}
	if len(refs) == 0 {
		return nil, p.err()
	}
	a, err := github.Details(ctx, github.Run, refs)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		p.add("", "GitHub couldn't be asked: "+github.Reason(err))
		return nil, p.err()
	}
	var all []Checked
	for _, t := range targets {
		d, ok := a.PRs[t.PRRef]
		_, issue := a.Issues[t.PRRef]
		switch {
		case slices.Contains(a.Unseen, t.Slug):
			p.add(t.String(), fmt.Sprintf("gh can't see %s: there's no such repo, or your login has no access to it", t.Slug))
		case issue:
			p.add(t.String(), "it's an issue, not a pull request")
		case !ok:
			p.add(t.String(), "there's no pull request with that number")
		case d.State == github.Merged:
			p.add(t.String(), "it's merged already")
		case d.State != github.Open:
			p.add(t.String(), "it's closed")
		default:
			all = append(all, Checked{t, details{PRDetails: d, asOf: a.AsOf}})
		}
	}
	return all, p.err()
}

// unregistered says what to do about a repo that isn't registered.
func (x *Index) unregistered(slug github.Slug) string {
	name, unread := slug.Name, []string{}
	for _, r := range x.repos {
		switch {
		case r.err != nil && r.kind == repo.KindGitHub:
			unread = append(unread, r.name)
		case r.err == nil && r.slug.Same(slug): // with Target, that leaves the kind
			return fmt.Sprintf("repo %s has an origin of that name, but the kind %s: if it's on GitHub, set its kind to %s in the config", r.name, r.kind, repo.KindGitHub)
		}
	}
	argv := []string{"mh", "repo", "add", "https://github.com/" + slug.String()}
	if x.l.CheckNewRepoName(name) != nil {
		argv = append(argv, "--name", slug.Owner+"-"+slug.Name)
	}
	text := fmt.Sprintf("%s isn't registered; to do that, run: %s", slug, runner.Quote(argv))
	if len(unread) > 0 {
		text += " (the origin of " + strings.Join(unread, ", ") + " couldn't be read)"
	}
	return text
}

// problem is something in the way, and the pull requests that it's about, if any.
type problem struct {
	about []string
	text  string
}

type problems []*problem

// add adds a problem with a pull request, or with none of them if about is "".
func (p *problems) add(about, text string) {
	i := slices.IndexFunc(*p, func(o *problem) bool { return o.text == text })
	if i < 0 {
		i = len(*p)
		*p = append(*p, &problem{text: text})
	}
	if about != "" {
		(*p)[i].about = append((*p)[i].about, about)
	}
}

func (p problems) err() error {
	if len(p) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("nothing was changed, since there are problems:")
	for _, o := range p {
		b.WriteString("\n  ")
		if len(o.about) > 0 {
			b.WriteString(strings.Join(o.about, ", ") + ": ")
		}
		b.WriteString(o.text)
	}
	return errors.New(b.String())
}
