package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// errIsTable is wrapped by setKey's error if the key is a table with its own
// header or dotted keys, which a value can't replace.
var errIsTable = errors.New("is a table")

// setKey sets the key at path, which has at least two segments, to value, a
// TOML value on one line. text must be valid TOML; everything else in it stays
// as it is.
func setKey(text string, path []string, value string) (string, error) {
	stmts, err := scanTOML(text)
	if err != nil {
		return "", err
	}
	eol := "\n"
	if i := strings.IndexByte(text, '\n'); i > 0 && text[i-1] == '\r' {
		eol = "\r\n"
	}
	parent := path[:len(path)-1]
	var after *statement // the last one that defines parent or a key in it
	for i := range stmts {
		s := &stmts[i]
		if hasPrefix(s.path, path) && (s.kind == stmtTable || len(s.path) > len(path)) {
			return "", fmt.Errorf("%s %w", KeyPath(path...), errIsTable)
		}
		switch {
		case s.kind == stmtArray:
			if hasPrefix(path, s.path) {
				return "", fmt.Errorf("[[%s]] is an array of tables", KeyPath(s.path...))
			}
		case s.kind == stmtTable:
			if slices.Equal(s.path, parent) {
				after = s
			}
		case slices.Equal(s.path, path):
			if text[s.valueStart] == '{' { // it may have keys that value would drop
				return "", fmt.Errorf("%s is an inline table", KeyPath(path...))
			}
			if strings.Contains(text[s.valueStart:s.valueEnd], "\n") {
				return "", fmt.Errorf("the value of %s spans several lines", KeyPath(path...))
			}
			return text[:s.valueStart] + value + text[s.valueEnd:], nil
		case hasPrefix(path, s.path):
			if text[s.valueStart] != '{' {
				return "", fmt.Errorf("%s isn't a table", KeyPath(s.path...))
			}
			return "", fmt.Errorf("%s is an inline table", KeyPath(s.path...))
		case hasPrefix(s.path, parent) && len(s.table) <= len(parent):
			after = s
		}
	}

	if after != nil {
		line := text[after.start:after.end]
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if !strings.HasSuffix(line, "\n") {
			line += eol
		}
		// after.table is shorter than parent if parent is defined by dotted keys.
		line += indent + KeyPath(path[len(after.table):]...) + " = " + value + eol
		return text[:after.start] + line + text[after.end:], nil
	}

	if text != "" && !strings.HasSuffix(text, "\n") {
		text += eol
	}
	if text != "" && !strings.HasSuffix(text, "\n"+eol) {
		text += eol
	}
	return text + "[" + KeyPath(parent...) + "]" + eol + KeyPath(path[len(parent):]...) + " = " + value + eol, nil
}

func hasPrefix(path, prefix []string) bool {
	return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
}

type stmtKind int

const (
	stmtKey   stmtKind = iota // key = value
	stmtTable                 // [table]
	stmtArray                 // [[array]]
)

// statement is a header or a key/value in a TOML text.
type statement struct {
	kind                 stmtKind
	path                 []string // from the root, also for keys in a table
	table                []string // the header it's under; for a header, its own path
	start, end           int      // its lines, with the last line's newline
	valueStart, valueEnd int      // for stmtKey
}

// scanTOML lists the statements of a valid TOML text.
func scanTOML(text string) ([]statement, error) {
	var stmts []statement
	var table []string
	pos := 0
	if strings.HasPrefix(text, "\ufeff") {
		pos = len("\ufeff")
	}
	for pos < len(text) {
		s := statement{start: pos, end: lineEnd(text, pos)}
		line := text[s.start:s.end]
		first := s.start + len(line) - len(strings.TrimLeft(line, " \t\r\n"))
		switch {
		case first == s.end || text[first] == '#':
			pos = s.end
			continue
		case text[first] == '[':
			segs, ok := tableHeader(line)
			if !ok {
				return nil, scanError(text, pos)
			}
			s.kind, s.path, s.table = stmtTable, segs, segs
			if strings.HasPrefix(text[first:], "[[") {
				s.kind = stmtArray
			}
			table = segs
		default:
			eq := scanUntil(text, first, "=")
			if eq < 0 {
				return nil, scanError(text, pos)
			}
			segs, err := SplitKey(text[first:eq])
			if err != nil {
				return nil, scanError(text, pos)
			}
			s.path, s.table = slices.Concat(table, segs), table
			s.valueStart = eq + 1 + len(text[eq+1:]) - len(strings.TrimLeft(text[eq+1:], " \t"))
			if s.valueEnd = valueEnd(text, s.valueStart); s.valueEnd < 0 {
				return nil, scanError(text, pos)
			}
			s.end = lineEnd(text, s.valueEnd)
		}
		stmts = append(stmts, s)
		pos = s.end
	}
	return stmts, nil
}

func scanError(text string, pos int) error {
	return fmt.Errorf("mh can't read line %d", 1+strings.Count(text[:pos], "\n"))
}

// lineEnd returns the index after the newline that ends the line at i.
func lineEnd(text string, i int) int {
	if n := strings.IndexByte(text[i:], '\n'); n >= 0 {
		return i + n + 1
	}
	return len(text)
}

// valueEnd returns the index after the value that starts at i, or -1.
func valueEnd(text string, i int) int {
	if i == len(text) {
		return -1
	}
	switch text[i] {
	case '"', '\'':
		return stringEnd(text, i)
	case '[', '{':
		for depth := 0; ; {
			if i = scanUntil(text, i, "[]{}"); i < 0 {
				return -1
			}
			if text[i] == '[' || text[i] == '{' {
				depth++
			} else {
				depth--
			}
			i++
			if depth == 0 {
				return i
			}
		}
	}
	end := len(text)
	if n := strings.IndexAny(text[i:], "#\n"); n >= 0 {
		end = i + n
	}
	return i + len(strings.TrimRight(text[i:end], " \t\r"))
}

// scanUntil returns the index of the first of chars at or after i that isn't in
// a string or comment, or -1.
func scanUntil(text string, i int, chars string) int {
	for i >= 0 && i < len(text) {
		switch c := text[i]; {
		case strings.IndexByte(chars, c) >= 0:
			return i
		case c == '"' || c == '\'':
			i = stringEnd(text, i)
		case c == '#':
			i = lineEnd(text, i)
		default:
			i++
		}
	}
	return -1
}

// stringEnd returns the index after the string that starts at i, or -1.
func stringEnd(text string, i int) int {
	quote := text[i : i+1]
	if long := strings.Repeat(quote, 3); strings.HasPrefix(text[i:], long) {
		for j := i + 3; j < len(text); j++ {
			if text[j] == '\\' && quote == `"` {
				j++
			} else if strings.HasPrefix(text[j:], long) {
				j += 3
				// Up to two more quotes belong to the string.
				for n := 0; n < 2 && strings.HasPrefix(text[j:], quote); n++ {
					j++
				}
				return j
			}
		}
		return -1
	}
	end := strings.IndexByte(text[i+1:], '\'') + 1
	if quote == `"` {
		end = closingQuote(text[i:])
	}
	if end <= 0 {
		return -1
	}
	return i + end + 1
}
