// Package doctor checks mh's setup and reports what's wrong (design M2 §11).
// It writes nothing and uses no network itself. What it runs may: each harness's
// command that lists its models, and each service's check from the user's config.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
)

// Status says how a check went.
type Status string

const (
	OK   Status = "ok"
	Warn Status = "warn" // it works, but something is out of date, ignored or unusual
	Fail Status = "fail" // something mh is configured to do doesn't work
)

// Finding is the result of one check.
type Finding struct {
	Group   string `json:"group"`
	Name    string `json:"name"` // what was checked
	Status  Status `json:"status"`
	Message string `json:"message"`
	Fix     string `json:"fix"` // "" if there's nothing to do
}

// Options are the inputs to Run.
type Options struct {
	Version    string         // this mh
	Config     config.Options // --set, or FilesOnly from mh init
	ManagedDir string         // Claude Code's managed settings; "" for the OS default
}

// group is a set of checks. Without needsConfig it also runs if the config
// doesn't parse, and then checker.l is nil.
type group struct {
	name        string
	needsConfig bool
	check       func(*checker, context.Context)
}

// groups are in the order of the report.
var groups = []group{
	{name: "config", check: (*checker).checkConfig},
	{name: "tools", check: (*checker).checkTools},
	{name: "roles", needsConfig: true, check: (*checker).checkRoles},
	{name: "services", needsConfig: true, check: (*checker).checkServices},
	{name: "hooks", check: (*checker).checkHooks},
	{name: "prompts", needsConfig: true, check: (*checker).checkPrompts},
	{name: "repos", needsConfig: true, check: (*checker).checkRepos},
	{name: "tasks", needsConfig: true, check: (*checker).checkTasks},
	{name: "models", needsConfig: true, check: (*checker).checkModels}, // after roles and tasks, which note them
}

// checker collects findings, and holds what several groups need.
type checker struct {
	Options
	group    string
	findings []Finding

	git      Finding        // for tools
	l        *config.Loaded // nil if the config doesn't parse
	loadErrs []error        // why it doesn't parse, or its validation errors
	tasks    []*task.Entry  // the active tasks
	tasksErr error

	modelUses []modelUse // for models
}

// gitTimeout bounds the git calls for the config, for each repo and task, and for all profiles.
var gitTimeout = 10 * time.Second

// Run runs every check. Findings are in group order, then in a stable order.
func Run(ctx context.Context, o Options) []Finding {
	c := &checker{Options: o, findings: []Finding{}}
	c.git = checkTool(ctx, gitTool())
	c.load(ctx)
	for _, g := range groups {
		if c.l == nil && g.needsConfig {
			continue
		}
		c.group = g.name
		g.check(c, ctx)
	}
	return c.findings
}

// load reads the config and lists the active tasks.
func (c *checker) load(ctx context.Context) {
	loadCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	if !c.gitWorks() {
		cancel() // git could hang; what this makes Load say about repos isn't used
	}
	l, err := config.Load(loadCtx, c.Config)
	c.l = l
	if joined, ok := err.(interface{ Unwrap() []error }); ok && l != nil {
		c.loadErrs = joined.Unwrap()
	} else if err != nil {
		c.loadErrs = []error{err}
	}
	if l != nil && c.keyError("paths.tasks_dir") == nil {
		c.tasks, c.tasksErr = task.List(l.Config.Paths.TasksDir)
	}
}

// gitWorks reports whether git runs and is recent enough for mh's commands.
func (c *checker) gitWorks() bool { return c.git.Status != Fail }

// keyError returns the first validation error about key, or nil.
func (c *checker) keyError(key string) *config.KeyError {
	for _, err := range c.loadErrs {
		var ke *config.KeyError
		if errors.As(err, &ke) && ke.Key == key {
			return ke
		}
	}
	return nil
}

func (c *checker) add(f Finding) {
	f.Group = c.group
	c.findings = append(c.findings, f)
}

func (c *checker) ok(name, format string, a ...any) {
	c.add(Finding{Name: name, Status: OK, Message: fmt.Sprintf(format, a...)})
}

func (c *checker) warn(name, fix, format string, a ...any) {
	c.add(Finding{Name: name, Status: Warn, Message: fmt.Sprintf(format, a...), Fix: fix})
}

func (c *checker) fail(name, fix, format string, a ...any) {
	c.add(Finding{Name: name, Status: Fail, Message: fmt.Sprintf(format, a...), Fix: fix})
}

// Failed reports whether any check failed.
func Failed(findings []Finding) bool {
	return slices.ContainsFunc(findings, func(f Finding) bool { return f.Status == Fail })
}

// maxName is the widest name that the messages are aligned after.
const maxName = 24

// Write prints the findings by group, then the totals.
func Write(w io.Writer, findings []Finding) error {
	width := 0
	for _, f := range findings {
		if n := utf8.RuneCountInString(f.Name); n <= maxName {
			width = max(width, n)
		}
	}
	var b strings.Builder
	group := ""
	count := map[Status]int{}
	for _, f := range findings {
		if f.Group != group {
			group = f.Group
			fmt.Fprintln(&b, group)
		}
		count[f.Status]++
		fmt.Fprintf(&b, "  %-4s  %-*s  %s\n", f.Status, width, printable(f.Name), printable(f.Message))
		if f.Fix != "" {
			fmt.Fprintf(&b, "%*sfix: %s\n", width+10, "", printable(f.Fix))
		}
	}
	fmt.Fprintf(&b, "%s, %s, %d ok\n", plural(count[Fail], "failure"), plural(count[Warn], "warning"), count[OK])
	_, err := io.WriteString(w, b.String())
	return err
}

// printable keeps each finding on its line, and escape sequences off the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

// list joins items, naming at most three.
func list(items []string) string {
	const most = 3
	if len(items) > most {
		items = append(slices.Clone(items[:most]), fmt.Sprintf("%d more", len(items)-most))
	}
	return enumerate(items)
}

// enumerate joins items, naming all of them.
func enumerate(items []string) string {
	if n := len(items); n > 1 {
		return strings.Join(items[:n-1], ", ") + " and " + items[n-1]
	}
	return strings.Join(items, "")
}
