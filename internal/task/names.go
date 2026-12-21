package task

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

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

// NormalizeIssues checks that every ID matches tracker.id_pattern and returns
// them uppercased, without duplicates.
func NormalizeIssues(c *config.Config, ids []string) ([]string, error) {
	re, err := IDPattern(c.Tracker.IDPattern)
	if err != nil {
		return nil, fmt.Errorf("tracker.id_pattern: %w", err)
	}
	var out []string
	for _, id := range ids {
		if !re.MatchString(id) {
			return nil, fmt.Errorf("%q is not an issue ID (tracker.id_pattern is %q)", id, c.Tracker.IDPattern)
		}
		if up := strings.ToUpper(id); !slices.Contains(out, up) {
			out = append(out, up)
		}
	}
	return out, nil
}

// IsIssueID reports whether s is an issue ID, compared case-insensitively.
func IsIssueID(c *config.Config, s string) bool {
	re, err := IDPattern(c.Tracker.IDPattern)
	return err == nil && re.MatchString(s)
}

// IssueFromSource returns the issue ID when the whole --from source is one
// issue reference: an ID, or a URL made by tracker.url_template. Such a URL
// may carry a trailing title slug, query or fragment, as tracker links often
// do. Free text is never scanned.
func IssueFromSource(c *config.Config, source string) (string, bool) {
	s := strings.TrimSpace(source)
	if s == "" {
		return "", false
	}
	if IsIssueID(c, s) {
		return strings.ToUpper(s), true
	}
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
