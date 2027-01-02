package task

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/repo"
)

var (
	nameRE       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	fullIssueRE  = regexp.MustCompile(`^([^/#]+/[^/#]+)#[1-9][0-9]*$`)
	shortIssueRE = regexp.MustCompile(`^#[1-9][0-9]*$`)
	issueNumRE   = regexp.MustCompile(`^[1-9][0-9]*$`)
)

// ValidateName checks a task name (design §9.2). add-worktree's --name
// follows the same rules, since it becomes part of a folder name.
func ValidateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid name %q: use lowercase letters, digits, '.', '_' and '-', starting with a letter or digit", name)
	}
	return nil
}

// BranchName renders repo's branch for a standalone task, from the repo's
// branch_template or else branch.standalone_template. The caller checks the
// result with gitx.CheckRefFormatBranch.
func BranchName(c *config.Config, repo string, f *File) string {
	tmpl := c.Branch.StandaloneTemplate
	if r := c.Repos[repo]; r != nil && r.BranchTemplate != "" {
		tmpl = r.BranchTemplate
	}
	return strings.NewReplacer("{task}", f.Name, "{name}", f.FullName).Replace(tmpl)
}

// ParseIssue returns the recorded form of s when it is an issue reference:
// an ID matching the id_pattern of one of the issueTrackers, a GitHub issue as
// owner/repo#12, its URL or #12 in the default repo, or a URL made by one of their
// url_templates, tried in that order. Tracker IDs are uppercased; a GitHub issue
// keeps owner and repo as typed.
func ParseIssue(c *config.Config, s string) (string, bool) {
	ref, _, ok := parseIssue(c, s)
	return ref, ok
}

// parseIssue is ParseIssue with whether the reference is a GitHub issue.
func parseIssue(c *config.Config, s string) (ref string, github, ok bool) {
	if s == "" {
		return "", false, false
	}
	trackers := issueTrackers(c)
	for _, t := range trackers {
		if re, err := IDPattern(t.IDPattern); err == nil && re.MatchString(s) {
			return strings.ToUpper(s), false, true
		}
	}
	if ref, ok := parseGitHubIssue(s); ok {
		return ref, true, true
	}
	if IsShortIssue(s) {
		if repo, err := issueRepo(c, s); err == nil {
			return repo + s, true, true
		}
	}
	for _, t := range trackers {
		if ref, ok := trackerURLIssue(t.Tracker, s); ok {
			return ref, false, true
		}
	}
	return "", false, false
}

// IsGitHubIssue reports whether a recorded issue is a GitHub issue, owner/repo#12.
func IsGitHubIssue(ref string) bool {
	got, ok := parseGitHubIssue(ref)
	return ok && got == ref
}

// IsShortIssue reports whether s has the form #12, whether or not the config has a
// default repo for it.
func IsShortIssue(s string) bool { return shortIssueRE.MatchString(s) }

// DefaultRepo is a repo that the short form #12 can stand for, with the config key
// that names it.
type DefaultRepo struct{ Repo, Key string }

// DefaultRepos returns the default repos of the trackers of kind github, each once.
// The short form only works if there's exactly one.
func DefaultRepos(c *config.Config) []DefaultRepo {
	var repos []DefaultRepo
	for _, t := range namedTrackers(c) {
		if t.Kind != config.TrackerGitHub || t.DefaultRepo == "" ||
			slices.ContainsFunc(repos, func(have DefaultRepo) bool { return strings.EqualFold(have.Repo, t.DefaultRepo) }) {
			continue
		}
		repos = append(repos, DefaultRepo{t.DefaultRepo, t.key("default_repo")})
	}
	return repos
}

// issueRepo returns the repo that the short form id, such as #12, is an issue of:
// the default_repo that the trackers of kind github agree on.
func issueRepo(c *config.Config, id string) (string, error) {
	repos := DefaultRepos(c)
	switch len(repos) {
	case 0:
		return "", fmt.Errorf("%q needs a default repo: write the issue in full, as 'owner/repo%s', or set default_repo in a tracker of kind %q",
			id, id, config.TrackerGitHub)
	case 1:
		return repos[0].Repo, nil
	}
	var options []string
	for _, r := range repos {
		options = append(options, fmt.Sprintf("%s%s (%s)", r.Repo, id, r.Key))
	}
	return "", fmt.Errorf("%q could be %s: write the issue in full", id, strings.Join(options, " or "))
}

type namedTracker struct {
	config.Tracker
	name string
}

// namedTrackers returns all trackers: [tracker], then the named ones by name.
func namedTrackers(c *config.Config) []namedTracker {
	var out []namedTracker
	for _, name := range c.TrackerNames() {
		t, _ := c.TrackerNamed(name)
		out = append(out, namedTracker{t, name})
	}
	return out
}

// issueTrackers returns the trackers whose id_pattern and url_template make issues:
// all but those of kind github, and named ones of kind none.
func issueTrackers(c *config.Config) []namedTracker {
	return slices.DeleteFunc(namedTrackers(c), func(t namedTracker) bool {
		return t.Kind == config.TrackerGitHub || t.Kind == "none" && t.name != config.DefaultTracker
	})
}

// key returns the full name of the tracker's config key k.
func (t namedTracker) key(k string) string {
	if t.name == config.DefaultTracker {
		return config.KeyPath("tracker", k)
	}
	return config.KeyPath("trackers", t.name, k)
}

// checkIDPatterns returns an error that names the key of an invalid id_pattern.
func checkIDPatterns(c *config.Config) error {
	for _, t := range issueTrackers(c) {
		if _, err := IDPattern(t.IDPattern); err != nil {
			return fmt.Errorf("%s: %w", t.key("id_pattern"), err)
		}
	}
	return nil
}

func parseGitHubIssue(s string) (string, bool) {
	if m := fullIssueRE.FindStringSubmatch(s); m != nil && config.ValidIssueRepo(m[1]) {
		return s, true
	}
	repo, num, rest, ok := githubURL(s, "issues")
	return repo + "#" + num, ok && len(rest) == 0
}

// githubURL reads the URL of something that has a number on GitHub. kind is its part of the
// path, and rest what follows the number there.
func githubURL(s, kind string) (repo, num string, rest []string, ok bool) {
	if strings.IndexFunc(s, unicode.IsSpace) >= 0 {
		return "", "", nil, false
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Opaque != "" {
		return "", "", nil, false
	}
	if !strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http") {
		return "", "", nil, false
	}
	if !strings.EqualFold(u.Host, "github.com") && !strings.EqualFold(u.Host, "www.github.com") {
		return "", "", nil, false
	}
	segs := strings.Split(strings.TrimSuffix(u.EscapedPath(), "/"), "/")
	if len(segs) < 5 || segs[0] != "" || segs[3] != kind {
		return "", "", nil, false
	}
	repo, num = segs[1]+"/"+segs[2], segs[4]
	return repo, num, segs[5:], config.ValidIssueRepo(repo) && issueNumRE.MatchString(num)
}

// ParsePR reads a pull request on GitHub, given as owner/repo#12 or as the URL of one of its
// pages.
func ParsePR(s string) (slug repo.Slug, number int, ok bool) {
	name, num, _, ok := githubURL(s, "pull")
	if !ok {
		if m := fullIssueRE.FindStringSubmatch(s); m == nil || !config.ValidIssueRepo(m[1]) {
			return repo.Slug{}, 0, false
		}
		name, num, _ = strings.Cut(s, "#")
	}
	number, err := strconv.Atoi(num)
	if err != nil { // too large
		return repo.Slug{}, 0, false
	}
	slug.Owner, slug.Name, _ = strings.Cut(name, "/")
	return slug, number, true
}

// trackerURLIssue matches a URL made by t's url_template. Such a URL may carry
// a trailing title slug, query or fragment, as tracker links often do.
func trackerURLIssue(t config.Tracker, s string) (string, bool) {
	tmpl := t.URLTemplate
	if tmpl == "" {
		return "", false
	}
	before, after, ok := strings.Cut(tmpl, "{id}")
	if !ok {
		return "", false
	}
	re, err := regexp.Compile(`(?i)^` + regexp.QuoteMeta(before) + `(` + t.IDPattern + `)` +
		regexp.QuoteMeta(after) + `(?:/[^\s?#]*)?(?:\?[^\s#]*)?(?:#\S*)?$`)
	if err != nil {
		return "", false
	}
	m := re.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return strings.ToUpper(m[1]), true
}

// NormalizeIssues returns each issue reference in its recorded form, without
// duplicates. Tracker IDs are uppercased; the first spelling of a GitHub
// issue stays.
func NormalizeIssues(c *config.Config, ids []string) ([]string, error) {
	if err := checkIDPatterns(c); err != nil {
		return nil, err
	}
	var out []string
	for _, id := range ids {
		ref, ok := ParseIssue(c, id)
		if !ok {
			return nil, notAnIssue(c, id)
		}
		if !slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, ref) }) {
			out = append(out, ref)
		}
	}
	return out, nil
}

// notAnIssue returns the error for an id that ParseIssue doesn't take.
func notAnIssue(c *config.Config, id string) error {
	if IsShortIssue(id) {
		_, err := issueRepo(c, id)
		return err
	}
	github := "a GitHub issue as owner/repo#12 or its URL"
	if _, err := issueRepo(c, "#12"); err == nil {
		github = "a GitHub issue as owner/repo#12, #12 or its URL"
	}
	if forms := trackerForms(c); forms != "" {
		github = forms + ", or " + github
	}
	return fmt.Errorf("%q is not an issue: use %s", id, github)
}

// trackerForms says which issue references the trackers have, or nothing if they
// have none. A pattern that several trackers share is listed once.
func trackerForms(c *config.Config) string {
	var patterns, seen []string
	urls := ""
	for _, t := range issueTrackers(c) {
		if !slices.Contains(seen, t.IDPattern) {
			seen = append(seen, t.IDPattern)
			patterns = append(patterns, fmt.Sprintf("%s (%q)", t.key("id_pattern"), t.IDPattern))
		}
		if t.URLTemplate != "" {
			urls = ", a tracker issue URL"
		}
	}
	if len(patterns) == 0 {
		return ""
	}
	return "an ID matching " + strings.Join(patterns, " or ") + urls
}

// IsIssueID reports whether s is an issue reference in any accepted form.
func IsIssueID(c *config.Config, s string) bool {
	_, ok := ParseIssue(c, s)
	return ok
}

// IssueFromSource returns the recorded issue reference when the whole --from
// source is one issue, in a form that ParseIssue takes. Free text is never
// scanned.
func IssueFromSource(c *config.Config, source string) (string, bool) {
	s := strings.TrimSpace(source)
	if s == "" {
		return "", false
	}
	return ParseIssue(c, s)
}

// addIssues appends the IDs f doesn't have yet, compared case-insensitively,
// and returns the ones it added.
func addIssues(f *File, ids []string) []string {
	var added []string
	for _, id := range ids {
		if !slices.ContainsFunc(f.Issues, func(have string) bool { return strings.EqualFold(have, id) }) {
			f.Issues = append(f.Issues, id)
			added = append(added, id)
		}
	}
	return added
}
