package github

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/mrpdaemon/mh/internal/fsx"
)

// Cache is the last answer about a task's branches.
type Cache struct {
	AsOf   time.Time // zero if there's none
	Asked  []Ref
	PRs    []PR
	Unseen []Slug
	Failed *Failure // the last lookup, if it failed
}

// Failure is a lookup that got no answer.
type Failure struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

type cacheFile struct {
	AsOf   time.Time  `json:"as_of"`
	Asked  []Ref      `json:"asked"`
	PRs    []cachedPR `json:"prs"`
	Unseen []Slug     `json:"unseen"`
	Failed *Failure   `json:"failed"`
}

// cachedPR has the fields that PR keeps out of its own JSON.
type cachedPR struct {
	PR
	Fork    bool       `json:"fork"`
	HeadAt  *time.Time `json:"head_at"`
	Remarks []Remark   `json:"remarks"`
}

// LoadCache reads the cache at path. A file that's missing or can't be read is an
// empty cache: it only costs a lookup.
func LoadCache(path string) Cache {
	b, err := os.ReadFile(path)
	if err != nil {
		return Cache{}
	}
	var f cacheFile
	if json.Unmarshal(b, &f) != nil {
		return Cache{}
	}
	c := Cache{AsOf: f.AsOf, Asked: f.Asked, Unseen: f.Unseen, Failed: f.Failed}
	for _, p := range f.PRs {
		p.PR.Fork, p.PR.HeadAt, p.PR.Remarks = p.Fork, p.HeadAt, p.Remarks
		if p.NewReviews == nil { // the file is from a version of mh without them
			p.NewReviews = []Remark{}
		}
		c.PRs = append(c.PRs, p.PR)
	}
	return c
}

// SaveCache writes c to path. It creates the file's folder if needed, but not that
// folder's parent: a task folder with an .mh/ counts as a managed task.
func SaveCache(path string, c Cache) error {
	f := cacheFile{AsOf: c.AsOf, Asked: c.Asked, Unseen: c.Unseen, Failed: c.Failed}
	for _, pr := range c.PRs {
		f.PRs = append(f.PRs, cachedPR{PR: pr, Fork: pr.Fork, HeadAt: pr.HeadAt, Remarks: pr.Remarks})
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return fsx.WriteFileAtomic(path, append(b, '\n'), 0o644)
}
