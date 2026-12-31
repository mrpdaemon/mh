package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// RepoEntry is a new [repos.<name>] block. Empty fields are left out so their
// defaults apply.
type RepoEntry struct {
	Name, Path, Label, Kind, Delivery, Stacking, DefaultBranch string
}

// AddRepo appends a [repos.<name>] block to ReposFile, leaving the rest of the
// file untouched (design §5.3). It refuses names that are already configured.
func (l *Loaded) AddRepo(e RepoEntry) error {
	if err := l.CheckNewRepoName(e.Name); err != nil {
		return err
	}
	text, err := readOptional(l.ReposFile)
	if err != nil {
		return err
	}
	return writeChecked(l.ReposFile, AppendRepo(text, e), e.Name, true)
}

// AppendRepo returns text, the content of a repos.toml, with e's block added at the end.
func AppendRepo(text string, e RepoEntry) string {
	var b strings.Builder
	b.WriteString(text)
	if text != "" && !strings.HasSuffix(text, "\n") {
		b.WriteString("\n")
	}
	if text != "" {
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "[%s]\n", KeyPath("repos", e.Name))
	for _, f := range []struct{ k, v string }{
		{"path", e.Path}, {"label", e.Label}, {"kind", e.Kind},
		{"delivery", e.Delivery}, {"stacking", e.Stacking}, {"default_branch", e.DefaultBranch},
	} {
		if f.v != "" {
			fmt.Fprintf(&b, "%s = %s\n", f.k, tomlValue(f.v))
		}
	}
	return b.String()
}

// CheckNewRepoName checks that name is valid and not configured yet.
func (l *Loaded) CheckNewRepoName(name string) error {
	if _, ok := l.Config.Repos[name]; ok {
		return fmt.Errorf("repo %q already exists (defined in %s)", name, strings.Join(l.repoSources[name], ", "))
	}
	if !repoName.MatchString(name) {
		return fmt.Errorf("invalid repo name %q; use letters, digits, '.', '_' and '-'", name)
	}
	return nil
}

// RemoveRepo deletes the [repos.<name>] block, and any [repos.<name>.…]
// subtables, from ReposFile. It refuses when the repo is also defined in
// another file, or when its header isn't found.
func (l *Loaded) RemoveRepo(name string) error {
	if _, ok := l.Config.Repos[name]; !ok {
		return fmt.Errorf("no repo named %q", name)
	}
	var elsewhere []string
	for _, s := range l.repoSources[name] {
		if s != l.ReposFile {
			elsewhere = append(elsewhere, s)
		}
	}
	if len(elsewhere) > 0 {
		return fmt.Errorf("repo %q is defined in %s; remove it there by hand (nothing was changed)", name, strings.Join(elsewhere, ", "))
	}
	text, err := readOptional(l.ReposFile)
	if err != nil {
		return err
	}
	stmts, err := scanTOML(text)
	if err != nil {
		return fmt.Errorf("%s: %w; edit it by hand (nothing was changed)", l.ReposFile, err)
	}
	target := []string{"repos", name}
	header := slices.IndexFunc(stmts, func(s statement) bool {
		return s.kind == stmtTable && slices.Equal(s.path, target)
	})
	if header < 0 {
		return fmt.Errorf("no [%s] header in %s; edit it by hand (nothing was changed)", KeyPath("repos", name), l.ReposFile)
	}
	// Comment lines directly above a header belong to that header's block,
	// except a run that starts the file, which likely describes the whole file.
	above := 0
	if header > 0 {
		above = stmts[header-1].end
	}
	start := commentStart(text, above, stmts[header].start)
	end := len(text)
	for next := header + 1; next < len(stmts); next++ {
		s := stmts[next]
		if (s.kind == stmtTable || s.kind == stmtArray) && !hasPrefix(s.path, target) {
			end = commentStart(text, stmts[next-1].end, s.start)
			break
		}
	}
	out := text[:start] + text[end:]
	if end == len(text) {
		out = strings.TrimRight(out, "\n") + "\n"
		if strings.TrimSpace(out) == "" {
			out = ""
		}
	}
	return writeRemoved(l.ReposFile, text, out, name)
}

// commentsAbove returns the first line of the comment run directly above line i.
func commentsAbove(lines []string, i int) int {
	for i > 0 && strings.HasPrefix(strings.TrimSpace(lines[i-1]), "#") {
		i--
	}
	return i
}

// tableHeader parses a [table] or [[array]] header line into key segments.
func tableHeader(line string) ([]string, bool) {
	s := strings.TrimSpace(line)
	opener, closer := "[", "]"
	if strings.HasPrefix(s, "[[") {
		opener, closer = "[[", "]]"
	}
	if !strings.HasPrefix(s, opener) {
		return nil, false
	}
	s = s[len(opener):]
	// Find the closing bracket outside quotes.
	end := -1
	for i := 0; i < len(s) && end < 0; i++ {
		switch s[i] {
		case '"':
			j := closingQuote(s[i:])
			if j < 0 {
				return nil, false
			}
			i += j
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, false
			}
			i += j + 1
		case ']':
			end = i
		}
	}
	if end < 0 || !strings.HasPrefix(s[end:], closer) {
		return nil, false
	}
	if rest := strings.TrimSpace(s[end+len(closer):]); rest != "" && !strings.HasPrefix(rest, "#") {
		return nil, false
	}
	segs, err := SplitKey(s[:end])
	return segs, err == nil
}

// writeChecked parses text before writing it atomically, and checks the repo
// is present or absent as intended.
func writeChecked(path, text, name string, wantRepo bool) error {
	var parsed struct {
		Repos map[string]any `toml:"repos"`
	}
	if _, err := toml.Decode(text, &parsed); err != nil {
		return fmt.Errorf("editing %s would leave invalid TOML; edit it by hand (nothing was changed): %w", path, err)
	}
	if _, ok := parsed.Repos[name]; ok != wantRepo {
		return fmt.Errorf("editing %s didn't work as expected; edit it by hand (nothing was changed)", path)
	}
	return writeConfigFile(path, text)
}

// writeRemoved writes after to path only if it decodes to before without
// repos.<name>.
func writeRemoved(path, before, after, name string) error {
	var old map[string]any
	if _, err := toml.Decode(before, &old); err != nil {
		return fmt.Errorf("%s: %w; edit it by hand (nothing was changed)", path, err)
	}
	var got map[string]any
	if _, err := toml.Decode(after, &got); err != nil {
		return fmt.Errorf("editing %s would leave invalid TOML; edit it by hand (nothing was changed): %w", path, err)
	}
	target := []string{"repos", name}
	deleteKey(old, target)
	if deleteKey(got, target) || !reflect.DeepEqual(got, old) {
		return fmt.Errorf("editing %s didn't work as expected; edit it by hand (nothing was changed)", path)
	}
	return writeConfigFile(path, after)
}

func readOptional(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}
