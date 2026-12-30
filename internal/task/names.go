package task

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/mrpdaemon/mh/internal/config"
)

var (
	nameRE       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	shortIssueRE = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+)#([1-9][0-9]*)$`)
	issueOwnerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
	issueRepoRE  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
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
// a tracker ID matching tracker.id_pattern, a GitHub issue as owner/repo#12
// or its URL, or a URL made by tracker.url_template, tried in that order.
// Tracker IDs are uppercased; a GitHub issue keeps owner and repo as typed.
func ParseIssue(c *config.Config, s string) (string, bool) {
	ref, _, ok := parseIssue(c, s)
	return ref, ok
}

// parseIssue is ParseIssue with whether the reference is a GitHub issue.
func parseIssue(c *config.Config, s string) (ref string, github, ok bool) {
	if s == "" {
		return "", false, false
	}
	if re, err := IDPattern(c.Tracker.IDPattern); err == nil && re.MatchString(s) {
		return strings.ToUpper(s), false, true
	}
	if ref, ok := parseGitHubIssue(s); ok {
		return ref, true, true
	}
	if ref, ok := trackerURLIssue(c, s); ok {
		return ref, false, true
	}
	return "", false, false
}

// IsGitHubIssue reports whether a recorded issue is a GitHub issue, owner/repo#12.
func IsGitHubIssue(ref string) bool {
	got, ok := parseGitHubIssue(ref)
	return ok && got == ref
}

func parseGitHubIssue(s string) (string, bool) {
	if m := shortIssueRE.FindStringSubmatch(s); m != nil {
		if m[2] == "." || m[2] == ".." {
			return "", false
		}
		return m[1] + "/" + m[2] + "#" + m[3], true
	}
	if strings.IndexFunc(s, unicode.IsSpace) >= 0 {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Opaque != "" {
		return "", false
	}
	if !strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http") {
		return "", false
	}
	if !strings.EqualFold(u.Host, "github.com") && !strings.EqualFold(u.Host, "www.github.com") {
		return "", false
	}
	p := strings.TrimSuffix(u.EscapedPath(), "/")
	segs := strings.Split(p, "/")
	if len(segs) != 5 || segs[0] != "" || segs[3] != "issues" {
		return "", false
	}
	owner, repo, num := segs[1], segs[2], segs[4]
	if !issueOwnerRE.MatchString(owner) || !issueRepoRE.MatchString(repo) || repo == "." || repo == ".." || !issueNumRE.MatchString(num) {
		return "", false
	}
	return owner + "/" + repo + "#" + num, true
}

// trackerURLIssue matches a URL made by tracker.url_template. Such a URL may
// carry a trailing title slug, query or fragment, as tracker links often do.
func trackerURLIssue(c *config.Config, s string) (string, bool) {
	tmpl := c.Tracker.URLTemplate
	if tmpl == "" {
		return "", false
	}
	before, after, ok := strings.Cut(tmpl, "{id}")
	if !ok {
		return "", false
	}
	re, err := regexp.Compile(`(?i)^` + regexp.QuoteMeta(before) + `(` + c.Tracker.IDPattern + `)` +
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
	if _, err := IDPattern(c.Tracker.IDPattern); err != nil {
		return nil, fmt.Errorf("tracker.id_pattern: %w", err)
	}
	var out []string
	for _, id := range ids {
		ref, ok := ParseIssue(c, id)
		if !ok {
			forms := fmt.Sprintf("an ID matching tracker.id_pattern (%q)", c.Tracker.IDPattern)
			if c.Tracker.URLTemplate != "" {
				forms += ", a tracker issue URL"
			}
			return nil, fmt.Errorf("%q is not an issue: use %s, or a GitHub issue as owner/repo#12 or its URL", id, forms)
		}
		if !slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, ref) }) {
			out = append(out, ref)
		}
	}
	return out, nil
}

// IsIssueID reports whether s is an issue reference in any accepted form.
func IsIssueID(c *config.Config, s string) bool {
	_, ok := ParseIssue(c, s)
	return ok
}

// IssueFromSource returns the recorded issue reference when the whole --from
// source is one issue: an ID, a GitHub issue, or a URL made by
// tracker.url_template. Free text is never scanned.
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
