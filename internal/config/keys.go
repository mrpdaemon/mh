package config

import (
	"errors"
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

// splitKey parses a dotted TOML key such as repos."my.repo".path.
func splitKey(key string) ([]string, error) {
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
