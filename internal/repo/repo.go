// Package repo implements the repo registry operations (design §8.1):
// add, discover, list, sync and init. Removal is config.RemoveRepo.
package repo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// Kinds and delivery modes.
const (
	KindGit        = "git"
	KindGitHub     = "github"
	DeliveryMerge  = "merge"
	DeliveryPR     = "pr"
	githubHostname = "github.com"
)

// AddOptions are the inputs to Add. Empty fields are detected or left to the
// config defaults.
type AddOptions struct {
	Source                                               string // a main checkout's path, or a URL to clone
	Name, Label, Kind, Delivery, Stacking, DefaultBranch string
	Out                                                  io.Writer // progress messages
}

// Added describes a registered repo.
type Added struct {
	Name, Path, Kind, Delivery string
	Cloned                     bool
}

// scpURL matches git's scp-like syntax, [user@]host:path: a colon before any slash.
var scpURL = regexp.MustCompile(`^[^/:]+:`)

// IsURL reports whether s looks like a git URL rather than a local path.
func IsURL(s string) bool {
	return strings.Contains(s, "://") || scpURL.MatchString(s)
}

// IsGitHub reports whether a remote URL points at github.com.
func IsGitHub(remote string) bool {
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		return err == nil && strings.EqualFold(u.Hostname(), githubHostname)
	}
	if m := scpURL.FindString(remote); m != "" {
		host := strings.TrimSuffix(m, ":")
		if _, h, ok := strings.Cut(host, "@"); ok {
			host = h
		}
		return strings.EqualFold(host, githubHostname)
	}
	return false
}

// nameFromURL returns the last path segment without .git.
func nameFromURL(u string) string {
	u = strings.TrimRight(u, "/")
	if i := strings.LastIndexAny(u, "/:"); i >= 0 {
		u = u[i+1:]
	}
	return strings.TrimSuffix(u, ".git")
}

// Add registers a main checkout, cloning it first when Source is a URL. All
// checks run before cloning, so a refusal changes nothing.
func Add(ctx context.Context, l *config.Loaded, o AddOptions) (*Added, error) {
	a, err := add(ctx, l, o)
	var ce *cloneError
	if err != nil && !errors.As(err, &ce) && !strings.HasSuffix(err.Error(), nothingChanged) {
		err = fmt.Errorf("%w%s", err, nothingChanged)
	}
	return a, err
}

const nothingChanged = " (nothing was changed)"

// cloneError is a failure after Add has cloned.
type cloneError struct {
	path string
	err  error
}

func (e *cloneError) Error() string {
	// The clone is a change, whatever the registering step says.
	return fmt.Sprintf("cloned into %s, but didn't register it: %s", e.path, strings.TrimSuffix(e.err.Error(), nothingChanged))
}

func (e *cloneError) Unwrap() error { return e.err }

func add(ctx context.Context, l *config.Loaded, o AddOptions) (*Added, error) {
	c := l.Config
	src, err := xdg.ExpandHome(o.Source)
	if err != nil {
		return nil, err
	}
	_, statErr := os.Stat(src)
	clone := statErr != nil && IsURL(o.Source)
	if statErr != nil && !clone {
		return nil, fmt.Errorf("%s: no such directory, and not a git URL", o.Source)
	}

	name := o.Name
	var path string
	if clone {
		if name == "" {
			name = nameFromURL(o.Source)
		}
		path = filepath.Join(c.Paths.CodeDir, name)
	} else {
		if path, err = MainCheckout(ctx, src); err != nil {
			return nil, err
		}
		if name == "" {
			name = filepath.Base(path)
		}
	}
	if err := l.CheckNewRepoName(name); err != nil {
		return nil, err
	}
	if other, ok := ByPath(c, path); ok {
		return nil, fmt.Errorf("%s is already registered as repo %q", path, other)
	}
	if clone {
		if _, err := os.Lstat(path); err == nil {
			return nil, fmt.Errorf("%s already exists; to register it, run mh repo add %s", path, path)
		}
	}
	if o.DefaultBranch != "" {
		// Before a clone there's no repo yet; check-ref-format doesn't need one.
		dir := path
		if clone {
			dir = os.TempDir()
		}
		if err := gitx.CheckRefFormatBranch(ctx, dir, o.DefaultBranch); err != nil {
			return nil, fmt.Errorf("invalid default branch %q", o.DefaultBranch)
		}
	}
	kind := o.Kind
	if kind == "" && clone {
		kind = kindOf(gitx.ExpandURL(ctx, os.TempDir(), o.Source))
	} else if kind == "" {
		kind = detectKind(ctx, path)
	}
	if o.Stacking == config.StackingGhStack && kind != KindGitHub {
		return nil, fmt.Errorf("stacking %s needs a repo of kind %s, and %s is of kind %s", o.Stacking, KindGitHub, name, kind)
	}

	if clone {
		if o.Out != nil {
			fmt.Fprintf(o.Out, "cloning %s into %s\n", o.Source, path)
		}
		if err := gitx.Clone(ctx, o.Source, path); err != nil {
			return nil, err
		}
	}

	entry := config.RepoEntry{
		Name: name, Path: path, Label: o.Label, Kind: kind,
		Delivery: o.Delivery, Stacking: o.Stacking, DefaultBranch: o.DefaultBranch,
	}
	if samePath(path, filepath.Join(c.Paths.CodeDir, name)) {
		entry.Path = ""
	}
	if err := l.AddRepo(entry); err != nil {
		if clone {
			return nil, &cloneError{path: path, err: err}
		}
		return nil, err
	}
	delivery := o.Delivery
	if delivery == "" {
		delivery = DefaultDelivery(kind)
	}
	return &Added{Name: name, Path: path, Kind: kind, Delivery: delivery, Cloned: clone}, nil
}

func detectKind(ctx context.Context, path string) string {
	return kindOf(gitx.RemoteURL(ctx, path, "origin"))
}

// kindOf takes the result of looking up a remote's URL.
func kindOf(remote string, err error) string {
	if err == nil && IsGitHub(remote) {
		return KindGitHub
	}
	return KindGit
}

// DefaultDelivery is pr for GitHub repos and merge otherwise (design §5.2).
func DefaultDelivery(kind string) string {
	if kind == KindGitHub {
		return DeliveryPR
	}
	return DeliveryMerge
}

// MainCheckout checks that dir is the top level of a main checkout, not a
// subfolder or a linked worktree, and returns it as an absolute path with
// symlinks kept, so a checkout behind a symlinked mount is stored as given.
func MainCheckout(ctx context.Context, dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if !gitx.IsRepo(ctx, abs) {
		return "", fmt.Errorf("%s is not a git repository", abs)
	}
	top, err := gitx.TopLevel(ctx, abs)
	if err != nil {
		return "", err
	}
	if !samePath(top, abs) {
		return "", fmt.Errorf("%s is inside the repo at %s; give its top level", abs, top)
	}
	common, err := gitx.CommonDir(ctx, abs)
	if err != nil {
		return "", err
	}
	if owner := filepath.Dir(common); !samePath(owner, abs) {
		return "", fmt.Errorf("%s is a linked worktree of %s; register the main checkout", abs, owner)
	}
	return abs, nil
}

// Found is a main checkout that isn't registered yet.
type Found struct {
	Name, Path, Kind, Delivery string
}

// Discover returns the main checkouts directly in codeDir, by name, that c
// doesn't have. It skips hidden folders and tasksDir. A symlink counts as a
// folder, unless it leads to a checkout that's already found.
func Discover(ctx context.Context, c *config.Config, codeDir, tasksDir string) ([]Found, error) {
	entries, err := os.ReadDir(codeDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dirs, links []string
	for _, e := range entries {
		path := filepath.Join(codeDir, e.Name())
		switch {
		case strings.HasPrefix(e.Name(), "."):
		case e.IsDir():
			dirs = append(dirs, path)
		case e.Type()&fs.ModeSymlink != 0:
			links = append(links, path)
		}
	}
	var found []Found
	seen := map[string]bool{resolve(tasksDir): true}
	for _, path := range append(dirs, links...) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() || seen[resolve(path)] {
			continue
		}
		if _, ok := ByPath(c, path); ok {
			continue
		}
		if _, err := MainCheckout(ctx, path); err != nil {
			continue
		}
		seen[resolve(path)] = true
		kind := detectKind(ctx, path)
		found = append(found, Found{Name: filepath.Base(path), Path: path, Kind: kind, Delivery: DefaultDelivery(kind)})
	}
	slices.SortFunc(found, func(a, b Found) int { return strings.Compare(a.Name, b.Name) })
	return found, nil
}

// ByPath returns the configured repo whose main checkout is path.
func ByPath(c *config.Config, path string) (string, bool) {
	for _, name := range sortedNames(c) {
		if samePath(c.Repos[name].Path, path) {
			return name, true
		}
	}
	return "", false
}

// samePath compares paths after resolving symlinks where they exist.
func samePath(a, b string) bool {
	return resolve(a) == resolve(b)
}

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func sortedNames(c *config.Config) []string {
	names := make([]string, 0, len(c.Repos))
	for n := range c.Repos {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// Info is one row of `mh repo list`.
type Info struct {
	Name          string `json:"name"`
	Label         string `json:"label"`
	Path          string `json:"path"`
	Kind          string `json:"kind"`
	Delivery      string `json:"delivery"`
	DefaultBranch string `json:"default_branch"`
	Exists        bool   `json:"exists"`
}

// List describes every configured repo, detecting default branches.
func List(ctx context.Context, c *config.Config) []Info {
	var out []Info
	for _, name := range sortedNames(c) {
		r := c.Repos[name]
		_, err := os.Stat(r.Path)
		exists := !errors.Is(err, fs.ErrNotExist)
		branch := r.DefaultBranch
		if exists {
			branch = gitx.DefaultBranch(ctx, r.Path, r.DefaultBranch)
		}
		out = append(out, Info{
			Name: name, Label: r.Label, Path: r.Path, Kind: r.Kind,
			Delivery: r.Delivery, DefaultBranch: branch, Exists: exists,
		})
	}
	return out
}

// SyncResult is the outcome for one repo.
type SyncResult struct {
	Repo, Branch string
	Pulled       bool // the default branch was checked out and pulled; otherwise fetched into
	Err          error
}

// Sync updates each repo's default branch from origin: pull
// --ff-only when it's checked out, otherwise `fetch origin b:b`. names
// defaults to every repo; an unknown name fails before anything runs.
func Sync(ctx context.Context, c *config.Config, names []string) ([]SyncResult, error) {
	if len(names) == 0 {
		names = sortedNames(c)
	}
	for _, n := range names {
		if c.Repos[n] == nil {
			return nil, fmt.Errorf("no repo named %q (nothing was changed)", n)
		}
	}
	var results []SyncResult
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		r := c.Repos[n]
		res := SyncResult{Repo: n}
		// Not just IsRepo, which a plain folder inside some other repo passes.
		if _, err := MainCheckout(ctx, r.Path); err != nil {
			res.Err = err
			results = append(results, res)
			continue
		}
		res.Branch = gitx.DefaultBranch(ctx, r.Path, r.DefaultBranch)
		cur, err := gitx.CurrentBranch(ctx, r.Path)
		switch {
		case err != nil:
			res.Err = err
		case cur == res.Branch:
			res.Pulled = true
			res.Err = gitx.PullFFOnly(ctx, r.Path, res.Branch)
		default:
			res.Err = gitx.FetchIntoBranch(ctx, r.Path, res.Branch)
		}
		results = append(results, res)
	}
	return results, nil
}

// Menu lists the repos as `mh task new`'s menu shows them, numbered from 1 in
// the order Select uses.
func Menu(c *config.Config) []string {
	var lines []string
	for i, name := range sortedNames(c) {
		r := c.Repos[name]
		lines = append(lines, fmt.Sprintf("%d) %s (%s)", i+1, r.Label, r.Path))
	}
	return lines
}

// Select turns repo names or 1-based menu numbers into repo names, in the
// order given and without duplicates. An unknown name or number is an error.
func Select(c *config.Config, items []string) ([]string, error) {
	names := sortedNames(c)
	var out []string
	for _, it := range items {
		name := it
		if n, err := strconv.Atoi(it); err == nil && c.Repos[it] == nil {
			if n < 1 || n > len(names) {
				return nil, fmt.Errorf("no repo number %d; there are %d", n, len(names))
			}
			name = names[n-1]
		}
		if c.Repos[name] == nil {
			return nil, fmt.Errorf("no repo named %q", name)
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}
