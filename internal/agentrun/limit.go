package agentrun

import (
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/harness/headless"
)

// usageLimit returns the limit that a run with this failure ran into, or nil.
// failureReason can call a run cancelled that the harness itself ended.
func usageLimit(failure string, res *headless.Result) *events.Limit {
	if failure == headless.Cancelled || res == nil || res.Limit == nil {
		return nil
	}
	return &events.Limit{Reset: res.Limit.Reset}
}

// limitEnd returns when r's limit stops counting, given the runs that finished or
// hit a limit: at its reset, at a newer success in the same harness and model, or
// at the reset that a newer limit there gave, whichever is first.
func limitEnd(r RunStatus, runs []RunStatus) time.Time {
	end := r.Limit.Reset
	for _, o := range runs {
		if o.Harness != r.Harness || o.Model != r.Model || !o.At.After(r.At) {
			continue
		}
		var at time.Time
		switch {
		case o.State == StateFinished:
			at = o.At
		case o.Limit != nil:
			at = o.Limit.Reset
		}
		if !at.IsZero() && (end.IsZero() || at.Before(end)) {
			end = at
		}
	}
	return end
}

// UntilReset words when a limit ends, as in "until 23:09", or "until Dec 28 01:09"
// if that isn't today, or returns "" if the reset time is unknown. The time is
// local, and rounded up so that it's never before the reset.
func UntilReset(l events.Limit, now time.Time) string {
	if l.Reset.IsZero() {
		return ""
	}
	reset, now := l.Reset.Add(time.Minute-1).Truncate(time.Minute).Local(), now.Local()
	layout := "15:04"
	if reset.Year() != now.Year() || reset.YearDay() != now.YearDay() {
		layout = "Jan 2 15:04"
	}
	return "until " + reset.Format(layout)
}

// limitText is the limit line of a failure report.
func limitText(harness string, l events.Limit, now time.Time) string {
	s := "out of " + harness + " usage"
	until := UntilReset(l, now)
	if until == "" {
		return s + ", reset time unknown"
	}
	s += " " + until
	if d := l.Reset.Sub(now); d > 0 {
		s += " (in " + strings.TrimSuffix((d+time.Minute-1).Truncate(time.Minute).String(), "0s") + ")"
	}
	return s
}
