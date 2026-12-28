package agentrun

import (
	"cmp"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/prompt"
)

var (
	summaryLine = regexp.MustCompile(`^## Summary\s*$`)
	countsLine  = regexp.MustCompile(`(?m)^- Findings: (\d+) high, (\d+) medium, (\d+) low\s*$`)
)

// Findings returns the response from its last "## Summary" line on, ending
// in a newline. Without such a line it returns the whole response and false.
func Findings(response string) (string, bool) {
	lines := strings.Split(response, "\n")
	start := -1
	for i, l := range lines {
		if summaryLine.MatchString(l) {
			start = i
		}
	}
	ok := start >= 0
	if ok {
		response = strings.Join(lines[start:], "\n")
	}
	return strings.TrimRight(response, "\n") + "\n", ok
}

// Summary returns the "## Summary" section that starts findings, up to the
// next "## " heading, or "" when findings don't start with one.
func Summary(findings string) string {
	lines := strings.Split(findings, "\n")
	if !summaryLine.MatchString(lines[0]) {
		return ""
	}
	end := len(lines)
	for i := 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "## ") {
			end = i
			break
		}
	}
	return strings.TrimRight(strings.Join(lines[:end], "\n"), "\n \t\r") + "\n"
}

// findingCounts parses the counts line of a findings summary, or returns nil
// when there is none.
func findingCounts(summary string) *events.Findings {
	m := countsLine.FindStringSubmatch(summary)
	if m == nil {
		return nil
	}
	var n [3]int
	for i := range n {
		var err error
		if n[i], err = strconv.Atoi(m[i+1]); err != nil {
			return nil
		}
	}
	return &events.Findings{High: n[0], Medium: n[1], Low: n[2]}
}

// What PrintSuccess shows of a report and of a builder's commits.
const (
	maxReportLines = 60
	maxCommits     = 20
)

// PrintSuccess writes the success report (design §13.3 step 10, and M2.5 §6.1).
func PrintSuccess(w io.Writer, o *Outcome) {
	what := "report"
	if o.Role == prompt.RoleReviewer {
		what = "findings"
	}
	fmt.Fprintf(w, "%s: %s\n", what, o.Out)
	if o.RunAs != config.RunSubagent {
		fmt.Fprintf(w, "session: %s\n", cmp.Or(o.Session, "none"))
	}
	printWarnings(w, o)
	if o.CommitsKnown {
		printCommits(w, o)
	}
	if o.Summary != "" {
		fmt.Fprintf(w, "\n%s", o.Summary)
	}
	if o.Report != "" {
		fmt.Fprintln(w)
		printReport(w, o)
	}
}

// printCommits lists a builder's commits, only the last ones if a rebase or merge added many.
func printCommits(w io.Writer, o *Outcome) {
	fmt.Fprintf(w, "commits: %d in %s\n", len(o.Commits), o.Worktree)
	commits := o.Commits
	if n := len(commits) - maxCommits; n > 0 {
		fmt.Fprintf(w, "  … %d earlier\n", n)
		commits = commits[n:]
	}
	for _, c := range commits {
		subject, _, _ := strings.Cut(c.Message, "\n")
		fmt.Fprintf(w, "  %s %s\n", short(c.SHA), subject)
	}
}

func short(sha string) string { return sha[:min(7, len(sha))] }

func printReport(w io.Writer, o *Outcome) {
	lines := strings.SplitAfter(strings.TrimSuffix(o.Report, "\n"), "\n")
	more := len(lines) - maxReportLines
	if more <= 0 {
		fmt.Fprint(w, o.Report)
		return
	}
	noun := "lines"
	if more == 1 {
		noun = "line"
	}
	fmt.Fprintf(w, "%s… %d more %s in %s\n", strings.Join(lines[:maxReportLines], ""), more, noun, o.Out)
}

// PrintFailure writes the failure report: the reason, a usage limit, any warnings, and the tail of the log or of the service's output.
func PrintFailure(w io.Writer, o *Outcome) {
	failed := "RUN FAILED (" + o.Role + ")"
	if o.Role == prompt.RoleReviewer {
		failed = "REVIEW FAILED"
	}
	fmt.Fprintf(w, "%s: %s\n", failed, o.Failure)
	if o.Limit != nil {
		fmt.Fprintf(w, "limit: %s\n", limitText(o.Harness, *o.Limit, time.Now()))
	}
	printWarnings(w, o)
	if o.Session != "" {
		fmt.Fprintf(w, "session: %s\n", o.Session)
	}
	if o.Log == "" {
		// The reason says where a service's output is.
		if len(o.LogTail) > 0 {
			fmt.Fprintf(w, "last %d lines of %s's output:\n", len(o.LogTail), o.Service)
			printTail(w, o)
		}
		return
	}
	fmt.Fprintf(w, "log: %s\n", o.Log)
	if len(o.LogTail) == 0 {
		fmt.Fprintln(w, "(the log is empty)")
		return
	}
	fmt.Fprintf(w, "last %d log lines:\n", len(o.LogTail))
	printTail(w, o)
}

func printTail(w io.Writer, o *Outcome) {
	for _, l := range o.LogTail {
		fmt.Fprintf(w, "  %s\n", l)
	}
}

func printWarnings(w io.Writer, o *Outcome) {
	for _, s := range o.Warnings {
		fmt.Fprintf(w, "WARNING: %s\n", s)
	}
}
