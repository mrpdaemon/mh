package frontmatter

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSnapshot(t *testing.T) {
	dir := t.TempDir()
	if err := SaveSnapshot(dir, exampleFrontMatter()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("saved without .mh/: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if fm, err := LoadSnapshot(dir); fm != nil || err != nil {
		t.Errorf("no snapshot: %+v, %v", fm, err)
	}
	for _, want := range []*FrontMatter{exampleFrontMatter(), {Phase: PhaseDesign, Steps: []Step{}}} {
		if err := SaveSnapshot(dir, want); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadSnapshot(dir); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, %v\nwant %+v", got, err, want)
		}
	}
	for _, content := range []string{"", `{"phase": "des`, "[]"} {
		if err := os.WriteFile(snapshotPath(dir), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if fm, err := LoadSnapshot(dir); fm != nil || err == nil {
			t.Errorf("%q: %+v, %v", content, fm, err)
		}
	}
}
