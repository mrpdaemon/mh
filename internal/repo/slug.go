package repo

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/mrpdaemon/mh/internal/gitx"
)

// Slug names a repo on GitHub.
type Slug struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

func (s Slug) String() string { return s.Owner + "/" + s.Name }

// Same reports whether both name the same repo. GitHub ignores the case.
func (s Slug) Same(o Slug) bool {
	return strings.EqualFold(s.Owner, o.Owner) && strings.EqualFold(s.Name, o.Name)
}

// ParseRemote returns the repo that a remote's URL names: the last two segments of
// its path, without .git. It doesn't look at the host, since that can be an ssh alias.
func ParseRemote(remote string) (Slug, bool) {
	path := remote
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return Slug{}, false
		}
		path = u.Path
	} else {
		path = strings.TrimPrefix(path, scpURL.FindString(path))
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 {
		return Slug{}, false
	}
	s := Slug{Owner: parts[len(parts)-2], Name: strings.TrimSuffix(parts[len(parts)-1], ".git")}
	for _, part := range []string{s.Owner, s.Name} {
		if part == "" || part == "." || part == ".." {
			return Slug{}, false
		}
	}
	return s, true
}

// Origin returns the repo on GitHub that a checkout's origin names.
func Origin(ctx context.Context, checkout string) (Slug, error) {
	url, err := gitx.RemoteURL(ctx, checkout, "origin")
	if err != nil {
		return Slug{}, err
	}
	s, ok := ParseRemote(url)
	if !ok {
		return Slug{}, errors.New("the URL of its origin doesn't name a repo on GitHub")
	}
	return s, nil
}
