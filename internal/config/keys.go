package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// quoteKey returns a TOML key segment, quoted when it isn't a bare key.
func quoteKey(s string) string {
	if bareKey.MatchString(s) {
		return s
	}
	return strconv.Quote(s)
}

// KeyPath joins key segments into a dotted TOML key, quoting where needed.
func KeyPath(segs ...string) string {
	q := make([]string, len(segs))
	for i, s := range segs {
		q[i] = quoteKey(s)
	}
	return strings.Join(q, ".")
}

// SplitKey parses a dotted TOML key such as repos."my.repo".path.
func SplitKey(key string) ([]string, error) {
	var segs []string
	rest := strings.TrimSpace(key)
	for {
		var seg string
		switch {
		case strings.HasPrefix(rest, `"`):
			end := closingQuote(rest)
			if end < 0 {
				return nil, errors.New("unterminated quote in key")
			}
			s, err := strconv.Unquote(rest[:end+1])
			if err != nil {
				return nil, err
			}
			seg, rest = s, rest[end+1:]
		case strings.HasPrefix(rest, "'"):
			end := strings.IndexByte(rest[1:], '\'')
			if end < 0 {
				return nil, errors.New("unterminated quote in key")
			}
			seg, rest = rest[1:end+1], rest[end+2:]
		default:
			i := strings.IndexByte(rest, '.')
			if i < 0 {
				i = len(rest)
			}
			seg, rest = strings.TrimSpace(rest[:i]), rest[i:]
			if !bareKey.MatchString(seg) {
				return nil, errors.New("invalid key")
			}
		}
		segs = append(segs, seg)
		rest = strings.TrimSpace(rest)
		if rest == "" {
			return segs, nil
		}
		if rest[0] != '.' {
			return nil, errors.New("invalid key")
		}
		rest = strings.TrimSpace(rest[1:])
	}
}

// renamedKeys maps old keys to new ones. The old ones are never read.
var renamedKeys = map[string]string{
	"runner.layout":       "runner.tmux.layout",
	"runner.home_session": "runner.tmux.home_session",
	"runner.session":      "runner.tmux.session",
	"runner.split":        "runner.tmux.split",
	"runner.pinned":       "runner.tmux.pinned",
	"runner.tmux_socket":  "runner.tmux.socket",
}

// RenamedError is about a key that was renamed.
type RenamedError struct{ Old, New string }

func (e *RenamedError) Error() string { return fmt.Sprintf("%s is now %s", e.Old, e.New) }

// Renamed returns the renamed key that path is or lies below, or nil.
func Renamed(path []string) *RenamedError {
	for i := range path {
		old := KeyPath(path[:i+1]...)
		if now, ok := renamedKeys[old]; ok {
			return &RenamedError{Old: old, New: now}
		}
	}
	return nil
}

// closingQuote returns the index of the quote ending the basic string at s[0].
func closingQuote(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}
