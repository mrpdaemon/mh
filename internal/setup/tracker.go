package setup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
)

const (
	tracker = "tracker" // the config's table
	linear  = "linear"
)

var (
	errNotIssueURL = errors.New("that isn't the URL of an issue in a tracker that mh knows. It takes one such as " +
		"https://github.com/<owner>/<repo>/issues/12 or https://linear.app/<workspace>/issue/ABC-123")

	linearPath = regexp.MustCompile(`^/([A-Za-z0-9_-]+)/issue/([A-Za-z0-9]+)(-[0-9]+)(?:/|$)`)
	teamKey    = regexp.MustCompile(`^[A-Z][A-Z0-9]*$`)
)

// issueURLs has a recognizer for each tracker, which returns the settings and the issue's ID.
var issueURLs = []func(*url.URL) (t config.Tracker, id string, ok bool){linearIssue, githubIssue}

// parseIssueURL returns the tracker settings that follow from an issue's URL, whose
// scheme may be missing, and the issue's ID.
func parseIssueURL(text string) (config.Tracker, string, error) {
	text = strings.TrimSpace(text)
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return config.Tracker{}, "", errNotIssueURL
	}
	for _, recognize := range issueURLs {
		if t, id, ok := recognize(u); ok {
			return t, id, nil
		}
	}
	return config.Tracker{}, "", errNotIssueURL
}

func linearIssue(u *url.URL) (config.Tracker, string, bool) {
	m := linearPath.FindStringSubmatch(u.Path)
	if !strings.EqualFold(u.Host, "linear.app") || m == nil {
		return config.Tracker{}, "", false
	}
	workspace, team, number := m[1], strings.ToUpper(m[2]), m[3]
	if !teamKey.MatchString(team) {
		return config.Tracker{}, "", false
	}
	return config.Tracker{
		Kind:        linear,
		DefaultTeam: team,
		IDPattern:   teamPattern(team),
		URLTemplate: "https://linear.app/" + workspace + "/issue/{id}",
	}, team + number, true
}

func githubIssue(u *url.URL) (config.Tracker, string, bool) {
	// With only a tracker of this kind, no ID or URL of another one counts as an issue.
	id, ok := task.ParseIssue(&config.Config{Tracker: config.Tracker{Kind: config.TrackerGitHub}}, u.String())
	if !ok {
		return config.Tracker{}, "", false
	}
	repo, _, _ := strings.Cut(id, "#")
	return config.Tracker{Kind: config.TrackerGitHub, DefaultRepo: repo}, id, true
}

// teamPattern matches the IDs of a team's issues.
func teamPattern(team string) string { return regexp.QuoteMeta(team) + "-[0-9]+" }

// trackerSettings has the keys that t's kind uses, in the order in which they're written.
func trackerSettings(t config.Tracker) []setting {
	if t.Kind == config.TrackerGitHub {
		return []setting{
			{tracker, "kind", t.Kind},
			{tracker, "default_repo", t.DefaultRepo},
		}
	}
	return []setting{
		{tracker, "kind", t.Kind},
		{tracker, "default_team", t.DefaultTeam},
		{tracker, "id_pattern", t.IDPattern},
		{tracker, "url_template", t.URLTemplate},
	}
}

// asksTracker reports whether an issue's URL would settle anything that config.d doesn't.
func (w *wizard) asksTracker(context.Context) (bool, error) {
	if !w.elsewhere(tracker, "kind") {
		return true, nil
	}
	switch w.base.Config.Tracker.Kind {
	case none:
		return false, nil
	case config.TrackerGitHub:
		return !w.elsewhere(tracker, "default_repo"), nil
	}
	return !w.elsewhere(tracker, "default_team") || !w.elsewhere(tracker, "url_template"), nil
}

// askTracker reads the tracker from an issue's URL.
func (w *wizard) askTracker(ctx context.Context) error {
	if w.Yes {
		return w.defaultTracker(ctx)
	}
	without := "for no tracker"
	question, enter := ", or Enter for no tracker", "Enter goes on without a tracker"
	if w.noteElsewhere(tracker, "kind", w.base.Config.Tracker.Kind) { // Enter doesn't remove that one
		without = "to go without one"
		question, enter = ", or Enter to go on without one", "Enter goes on without one"
	}
	answered := w.issue != "" // Enter can set a key too
	if answered {
		question = fmt.Sprintf(", none %s, or Enter to keep %s", without, trackerName(w.cur.Config.Tracker))
		enter = "Enter keeps " + trackerName(w.cur.Config.Tracker)
	}
	return w.ask("Paste the URL of any issue"+question, "", func(answer string) error {
		switch {
		case answer == "" && answered:
			return nil
		case answer == "" || answer == none && !answered:
			return w.withoutIssue(ctx)
		case answer == none:
			if err := w.drop(ctx, tracker); err != nil {
				return err
			}
			w.issue = ""
			if err := w.withoutIssue(ctx); err != nil {
				return err
			}
			if t := w.cur.Config.Tracker; t.Kind == none {
				w.notef("→ no tracker")
			} else {
				w.notef("→ %s, as config.d sets it", trackerName(t))
			}
			return nil
		}
		t, id, err := parseIssueURL(answer)
		if err != nil {
			return fmt.Errorf("%w; %s", err, enter)
		}
		if kind := w.base.Config.Tracker.Kind; t.Kind != kind && w.elsewhere(tracker, "kind") {
			return fmt.Errorf("that's a %s issue, but tracker.kind is %q in %s; %s", kindTitle(t.Kind), kind, w.source(tracker, "kind"), enter)
		}
		parsed := trackerSettings(t)
		// An earlier answer can have set keys that this kind doesn't use.
		settings := slices.DeleteFunc(slices.Clone(w.settings), func(s setting) bool { return s.table == tracker })
		for _, s := range parsed {
			if !w.elsewhere(s.table, s.key) {
				settings = append(settings, s)
			}
		}
		if err := w.apply(ctx, settings, w.repos); err != nil {
			return err
		}
		w.issue = id
		w.notef("→ %s", describeTracker(w.cur.Config.Tracker, id))
		for i, s := range trackerSettings(w.cur.Config.Tracker) {
			if s != parsed[i] {
				w.notef("%s.%s stays %q, as %s sets it, and not %q", s.table, s.key, s.value, w.source(s.table, s.key), parsed[i].value)
			}
		}
		return nil
	})
}

// withoutIssue sets the ID pattern of the Linear team that config.d sets, if it sets none.
func (w *wizard) withoutIssue(ctx context.Context) error {
	if t := w.base.Config.Tracker; t.Kind != linear || t.DefaultTeam == "" || w.elsewhere(tracker, "id_pattern") {
		return nil
	}
	return w.set(ctx, setting{tracker, "id_pattern", w.defaultPattern()})
}

// defaultPattern matches the issue IDs of the team that config.d sets, or else of any.
func (w *wizard) defaultPattern() string {
	if team := w.base.Config.Tracker.DefaultTeam; team != "" {
		return teamPattern(team)
	}
	return config.Default(tracker, "id_pattern")
}

// defaultTracker is what --yes writes: no tracker, or for one that config.d sets, the
// keys that it leaves out.
func (w *wizard) defaultTracker(ctx context.Context) error {
	if !w.noteElsewhere(tracker, "kind", "") {
		return w.set(ctx, setting{tracker, "kind", none})
	}
	switch w.base.Config.Tracker.Kind {
	case linear:
	case config.TrackerGitHub:
		w.noteElsewhere(tracker, "default_repo", "")
		return nil
	default:
		return nil
	}
	for _, s := range []setting{{tracker, "default_team", ""}, {tracker, "id_pattern", w.defaultPattern()}} {
		if w.noteElsewhere(tracker, s.key, "") {
			continue
		}
		if err := w.set(ctx, s); err != nil {
			return err
		}
	}
	w.noteElsewhere(tracker, "url_template", "")
	return nil
}

// describeTracker says what t is in a few words, with id in the example of a link.
func describeTracker(t config.Tracker, id string) string {
	text := trackerName(t)
	if t.Kind != config.TrackerGitHub && t.URLTemplate != "" {
		text += ", issue links like " + strings.ReplaceAll(t.URLTemplate, "{id}", id)
	}
	return text
}

func trackerName(t config.Tracker) string {
	name := kindTitle(t.Kind)
	switch {
	case t.Kind == config.TrackerGitHub && t.DefaultRepo != "":
		return name + ", issues in " + t.DefaultRepo
	case t.Kind != config.TrackerGitHub && t.DefaultTeam != "":
		return name + ", team " + t.DefaultTeam
	}
	return name
}

func kindTitle(kind string) string {
	if kind == config.TrackerGitHub {
		return "GitHub"
	}
	return title(kind)
}
