package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

// Fork makes a fork of origin, a repo from OriginFor, for another owner: a bare repo with the
// same name and branches. A PR from it is pushed from a Clone of it with fakegh's Hub.Push,
// and opened with Hub.OpenFork. Make the clones of origin that shouldn't have its commits yet
// before that: cloning a local repo copies all of its objects.
func Fork(t testing.TB, origin, owner string) string {
	t.Helper()
	dir := filepath.Join(tempDir(t), owner)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fork := filepath.Join(dir, filepath.Base(origin))
	Git(t, dir, "clone", "--quiet", "--bare", origin, fork)
	return fork
}
