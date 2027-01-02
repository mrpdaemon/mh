// Package fakegh is `mh internal fake-gh`, a stand-in for the gh CLI in tests
// (design M3 §14). It answers what mh asks gh from a state folder, which a test
// changes through a Hub. Its answers are modelled on recorded ones.
package fakegh

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// EnvDir names the state folder.
const EnvDir = "MH_FAKE_GH"

const (
	stateFile   = "prs.json"
	requestFile = "requests.jsonl"
)

const defaultVersion = "2.104.0"

// DefaultLogin is the account that gh is logged in to, until Hub.SetLogin.
const DefaultLogin = "dev"

const needsLogin = "To get started with GitHub CLI, please run:  gh auth login\n" +
	"Alternatively, populate the GH_TOKEN environment variable with a GitHub API authentication token."

// What Hub's failures put in state.Failure.
const (
	offline   = "offline"
	loggedOut = "logged out"
	hang      = "hang"
)

// state is prs.json. Only a Hub writes it.
type state struct {
	Version  string   `json:"version"` // "" for defaultVersion
	Login    string   `json:"login"`   // "" for DefaultLogin
	Failure  string   `json:"failure"`
	NoStacks bool     `json:"no_stacks"`
	Hidden   []string `json:"hidden"`  // repos, as owner/name
	Private  []string `json:"private"` // the same
	Delete   bool     `json:"delete"`  // the head branches of merged PRs
	Last     int      `json:"last"`    // the last number that a PR, an issue or a stack got
	Remarks  int      `json:"remarks"` // how many reviews, threads and comments were written, for their IDs and URLs
	PRs      []*PR    `json:"prs"`     // oldest first
	Issues   []Issue  `json:"issues"`

	Extensions []string `json:"extensions"` // see Hub.SetExtensions
}

// PR is a pull request, with the values as GitHub has them.
type PR struct {
	Number      int        `json:"number"`
	Repo        string     `json:"repo"`   // owner/name, from the path of Origin
	Origin      string     `json:"origin"` // the bare repo
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	Author      string     `json:"author"` // "" for a deleted account
	State       string     `json:"state"`  // OPEN, MERGED or CLOSED
	Draft       bool       `json:"draft"`
	Fork        bool       `json:"fork"`
	ForkOrigin  string     `json:"fork_origin"` // the fork's bare repo, if it's from Hub.OpenFork
	Branch      string     `json:"branch"`
	Head        string     `json:"head"` // a commit ID, also at refs/pull/<n>/head in Origin
	Base        string     `json:"base"`
	Mergeable   string     `json:"mergeable"`        // MERGEABLE, CONFLICTING or UNKNOWN
	Review      string     `json:"review"`           // a reviewDecision, or "" for null
	Checks      string     `json:"checks"`           // a statusCheckRollup's state, or "" for null
	Open        int        `json:"open_threads"`     // unresolved review threads that only count, next to Threads
	Resolved    int        `json:"resolved_threads"` // the same for resolved ones
	Stack       int        `json:"stack"`            // the stack's number, or 0
	Position    int        `json:"position"`         // in the stack, from 1 at the bottom
	MergeCommit string     `json:"merge_commit"`
	MergedAt    *time.Time `json:"merged_at"`

	HeadAt    *time.Time `json:"head_at"`   // see Hub.Push; nil if DeleteBranches deleted the branch
	Reviews   []Review   `json:"reviews"`   // oldest first, as are Threads and Comments
	Threads   []Thread   `json:"threads"`   //
	Comments  []Comment  `json:"comments"`  // on the PR itself
	Requested []string   `json:"requested"` // see Hub.RequestReview
}

// Issue is an issue, of which only its number matters.
type Issue struct {
	Number int    `json:"number"`
	Repo   string `json:"repo"`
}

// Review is a review of a PR, or a reply in one of its threads.
type Review struct {
	ID       string    `json:"id"`
	URL      string    `json:"url"`
	Author   string    `json:"author"` // "" for a deleted account
	Body     string    `json:"body"`
	State    string    `json:"state"`    // COMMENTED, APPROVED, CHANGES_REQUESTED, DISMISSED or PENDING
	Commit   string    `json:"commit"`   // the PR's head at the time, until Hub.SetReviewCommit
	Comments int       `json:"comments"` // inline ones
	At       time.Time `json:"at"`
}

// Comment is a comment on a PR itself, or in a thread.
type Comment struct {
	ID     string    `json:"id"`
	URL    string    `json:"url"`
	Author string    `json:"author"` // "" for a deleted account
	Body   string    `json:"body"`
	At     time.Time `json:"at"`

	// in a thread
	Commit string `json:"commit"` // the one that it was written on
	Review string `json:"review"` // the ID of the review that it's part of
}

// Place is where a thread is in the diff.
type Place struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`       // 0 for a thread on the whole file
	StartLine int    `json:"start_line"` // 0 for a thread on one line
	Old       bool   `json:"old"`        // the lines are those of the file before the change
}

// Thread is a review thread.
type Thread struct {
	Place
	ID       string    `json:"id"`
	Resolved bool      `json:"resolved"`
	Outdated bool      `json:"outdated"`
	Comments []Comment `json:"comments"` // oldest first
}

// Request is what one `gh api graphql` asked.
type Request struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func readState(dir string) (*state, error) {
	s := &state{}
	b, err := os.ReadFile(filepath.Join(dir, stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return nil, err
	}
	return s, json.Unmarshal(b, s)
}

func (s *state) version() string { return cmp.Or(s.Version, defaultVersion) }

func (s *state) login() string { return cmp.Or(s.Login, DefaultLogin) }

// Run is the fake gh.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(stderr, format+"\n", a...)
		return code
	}
	dir := os.Getenv(EnvDir)
	if dir == "" {
		return fail(1, "fake-gh: %s isn't set", EnvDir)
	}
	s, err := readState(dir)
	if err != nil {
		return fail(1, "fake-gh: %v", err)
	}
	switch line := strings.Join(args, " "); line {
	case "--version":
		fmt.Fprintf(stdout, "gh version %[1]s (2026-11-16)\nhttps://github.com/cli/cli/releases/tag/v%[1]s\n", s.version())
		return 0
	case "auth token --no-refresh": // without the flag, gh can use the network
		if s.Failure == loggedOut {
			return fail(1, "no oauth token found for github.com")
		}
		fmt.Fprintln(stdout, "fake-token")
		return 0
	case "extension list": // reads only local files, but gh wants a login for it
		if s.Failure == loggedOut {
			return fail(4, needsLogin)
		}
		for _, e := range s.Extensions {
			repo, version := e, "v1.0.0"
			if !strings.Contains(e, "/") {
				repo, version = "", ""
			}
			fmt.Fprintf(stdout, "gh %s\t%s\t%s\n", strings.TrimPrefix(path.Base(e), "gh-"), repo, version)
		}
		return 0
	case "api graphql --input -":
	default:
		return fail(1, "fake-gh: no answer for: gh %s", line)
	}

	body, err := io.ReadAll(stdin)
	if err != nil {
		return fail(1, "fake-gh: %v", err)
	}
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		return fail(1, "fake-gh: the request isn't JSON: %v\n%s", err, body)
	}
	if err := logRequest(dir, req); err != nil {
		return fail(1, "fake-gh: %v", err)
	}
	switch s.Failure {
	case offline:
		return fail(1, "error connecting to api.github.com\ncheck your internet connection or https://githubstatus.com")
	case loggedOut:
		return fail(4, needsLogin)
	case hang:
		time.Sleep(time.Minute) // longer than mh waits, but not forever if nothing kills it
		return 1
	}
	answer, err := s.answer(req)
	if err != nil {
		return fail(1, "fake-gh: can't answer this query: %v\n%s", err, req.Query)
	}
	if err := json.NewEncoder(stdout).Encode(answer); err != nil {
		return fail(1, "fake-gh: %v", err)
	}
	if len(answer.Errors) == 0 {
		return 0
	}
	var messages []string
	for _, e := range answer.Errors {
		messages = append(messages, e["message"].(string))
	}
	return fail(1, "gh: %s", strings.Join(messages, "\n"))
}

func logRequest(dir string, req Request) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, requestFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// slug is the owner/name that a bare repo's path stands for: /tmp/x/acme/app.git is acme/app.
func slug(origin string) string {
	origin = filepath.Clean(origin)
	return filepath.Base(filepath.Dir(origin)) + "/" + strings.TrimSuffix(filepath.Base(origin), ".git")
}

func (pr *PR) url() string { return fmt.Sprintf("https://github.com/%s/pull/%d", pr.Repo, pr.Number) }

func (s *state) pr(number int) *PR {
	i := slices.IndexFunc(s.PRs, func(pr *PR) bool { return pr.Number == number })
	if i < 0 {
		return nil
	}
	return s.PRs[i]
}
