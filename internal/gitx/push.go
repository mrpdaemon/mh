package gitx

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// PushError is a failed push.
type PushError struct {
	Err    error
	Reason string // git's status for the branch, such as "[rejected] (fetch first)", or ""
	// Rejected means that nothing was pushed. Otherwise the commit may have
	// arrived, or may still.
	Rejected bool
}

func (e *PushError) Error() string {
	if e.Reason != "" {
		return e.Reason + ": " + e.Err.Error()
	}
	return e.Err.Error()
}

func (e *PushError) Unwrap() error { return e.Err }

// An empty ID would delete the branch, and a name could have moved.
var fullID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// PushCommit pushes the commit with the full ID sha, and nothing else, to a
// branch of origin. It never forces. Failures of git push are *PushError.
func PushCommit(ctx context.Context, dir, sha, branch string) error {
	if !fullID.MatchString(sha) {
		return &PushError{Err: fmt.Errorf("%q isn't a full commit ID", sha), Rejected: true}
	}
	if err := CheckRefFormatBranch(ctx, dir, branch); err != nil {
		return &PushError{Err: err, Rejected: true}
	}
	ctx = underPushBlock(ctx)
	// Tags and submodules would otherwise follow if the user's config says so.
	out, err := run(ctx, dir, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=check",
		"origin", sha+":refs/heads/"+branch)
	if err == nil {
		return nil
	}
	pe := &PushError{Err: err}
	refused, sent := false, false
	for line := range strings.Lines(out) {
		flag, rest, isRef := strings.Cut(strings.TrimRight(line, "\r\n"), "\t")
		if !isRef || len(flag) != 1 {
			continue
		}
		_, status, _ := strings.Cut(rest, "\t")
		pe.Reason = status
		if flag == "!" && (strings.HasPrefix(status, "[rejected]") || strings.HasPrefix(status, "[remote rejected]")) {
			refused = true
		} else {
			sent = true // or "[remote failure]", when the remote never answered
		}
	}
	switch {
	case exitCode(err) != 1 || sent:
	case refused:
		pe.Rejected = true
	default:
		// Without any output, git stopped before it sent anything, as after a failing
		// pre-push hook. But a remote helper that lost its connection looks the same.
		pe.Rejected = strings.TrimSpace(out) == "" && !usesHelper(ctx, dir)
	}
	return pe
}

// PushURLs returns where PushCommit pushes to from the checkout at dir, which may be what
// AddPushBlock put in place of a URL.
func PushURLs(ctx context.Context, dir string) ([]string, error) {
	out, err := run(underPushBlock(ctx), dir, "remote", "get-url", "--push", "--all", "origin")
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n"), nil // not trimmed further: a URL can end with a space
}

// usesHelper reports whether origin is pushed to through a remote helper, as
// for https, rather than by git itself.
func usesHelper(ctx context.Context, dir string) bool {
	urls, err := PushURLs(ctx, dir)
	if err != nil {
		return true
	}
	for _, url := range urls {
		if strings.Contains(url, "::") {
			return true
		}
		if scheme, _, ok := strings.Cut(url, "://"); ok {
			switch strings.ToLower(scheme) {
			case "file", "ssh", "git", "git+ssh", "ssh+git":
			default:
				return true
			}
		}
	}
	return false
}
