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
// TOML value on one line. The key may be in an inline table. text must be valid
// TOML; everything else in it stays as it is.
func setKey(text string, path []string, value string) (string, error) {
	stmts, err := scanTOML(text)
	if err != nil {
		return "", err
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
			return replaceValue(text, s.keyValue, value)
		case hasPrefix(path, s.path):
			return setMember(text, s.keyValue, path, value)
		case hasPrefix(s.path, parent) && len(s.table) <= len(parent):
			after = s
		}
	}

	if after != nil {
		// after.table is shorter than parent if parent is defined by dotted keys.
		return insertAfter(text, *after, indentAt(text, after.start)+KeyPath(path[len(after.table):]...)+" = "+value), nil
	}

	return appendTable(text, parent, quoteKey(path[len(parent)])+" = "+value), nil
}

// appendTable adds a header with the lines below it at the end of text, after a
// blank line.
func appendTable(text string, path []string, lines ...string) string {
	eol := lineEnding(text)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += eol
	}
	if text != "" && !strings.HasSuffix(text, "\n"+eol) {
		text += eol
	}
	return text + strings.Join(append([]string{headerLine(path)}, lines...), eol) + eol
}

func headerLine(path []string) string { return "[" + KeyPath(path...) + "]" }

// replaceValue refuses values that it might lose something of.
func replaceValue(text string, kv keyValue, value string) (string, error) {
	if text[kv.valueStart] == '{' {
		return "", fmt.Errorf("%s is an inline table", KeyPath(kv.path...))
	}
	if strings.Contains(text[kv.valueStart:kv.valueEnd], "\n") {
		return "", fmt.Errorf("the value of %s spans several lines", KeyPath(kv.path...))
	}
	return text[:kv.valueStart] + value + text[kv.valueEnd:], nil
}

// setMember sets the key at path, which is below kv's, in kv's inline table.
func setMember(text string, kv keyValue, path []string, value string) (string, error) {
	if text[kv.valueStart] != '{' {
		return "", fmt.Errorf("%s isn't a table", KeyPath(kv.path...))
	}
	t, err := scanInline(text, kv)
	if err != nil {
		return "", err
	}
	defined := len(t.path) // how much of path exists, as t or through its dotted keys
	for _, m := range t.members {
		switch {
		case slices.Equal(m.path, path):
			return replaceValue(text, m.keyValue, value)
		case hasPrefix(path, m.path):
			return setMember(text, m.keyValue, path, value)
		case hasPrefix(m.path, path):
			return "", fmt.Errorf("%s %w", KeyPath(path...), errIsTable)
		}
		n := len(t.path)
		for m.path[n] == path[n] {
			n++
		}
		defined = max(defined, n)
	}
	for i := len(path) - 1; i > defined; i-- {
		value = "{ " + quoteKey(path[i]) + " = " + value + " }"
	}
	return t.add(text, KeyPath(path[len(t.path):defined+1]...)+" = "+value), nil
}

// unsetKey removes the key or table at path, in every form it can have: a
// key/value, a member of an inline table, or a table with everything below it,
// whether it has headers, dotted keys or both. If that leaves the table right
// above path without keys, its header or its inline table goes too, but nothing
// further up; with keepHeader, that header stays. A table that only dotted keys
// or longer headers define ends with the last of them. It returns whether there
// was anything to remove. text must be valid TOML.
//
// Comments between removed lines go with them, and so do those directly above a
// removed header, except at the start of the file, where they likely describe
// the file. At most one blank line is left in place of what's removed.
func unsetKey(text string, path []string, keepHeader bool) (string, bool, error) {
	stmts, err := scanTOML(text)
	if err != nil {
		return "", false, err
	}
	parent := path[:len(path)-1]
	cut := make([]bool, len(stmts))
	header := -1 // parent's
	for i, s := range stmts {
		switch {
		case s.kind == stmtArray && (hasPrefix(path, s.path) || hasPrefix(s.path, path)):
			return "", false, fmt.Errorf("[[%s]] is an array of tables", KeyPath(s.path...))
		case hasPrefix(s.path, path):
			cut[i] = true
		case s.kind == stmtTable:
			if slices.Equal(s.path, parent) {
				header = i
			}
		case s.kind == stmtKey && hasPrefix(path, s.path):
			out, removed, empty, err := unsetMember(text, s.keyValue, path)
			if err != nil {
				return "", false, err
			}
			if !empty || !slices.Equal(s.path, parent) {
				return out, removed, nil
			}
			cut[i] = true
		}
	}
	if header >= 0 && !keepHeader {
		end := header + 1
		for end < len(stmts) && stmts[end].kind == stmtKey {
			end++
		}
		keys := cut[header+1 : end]
		cut[header] = len(keys) > 0 && !slices.Contains(keys, false)
	}

	removed := false
	for last := len(stmts) - 1; last >= 0; last-- {
		if !cut[last] {
			continue
		}
		first := last
		for first > 0 && cut[first-1] {
			first--
		}
		start := stmts[first].start
		if stmts[first].kind == stmtTable {
			above := 0
			if first > 0 {
				above = stmts[first-1].end
			}
			start = commentStart(text, above, start)
		}
		text = cutLines(text, start, stmts[last].end)
		removed, last = true, first
	}
	return text, removed, nil
}

// unsetMember removes what's at path, which is below kv's, from kv's inline
// table. empty is true if that left the table without members.
func unsetMember(text string, kv keyValue, path []string) (out string, removed, empty bool, err error) {
	if text[kv.valueStart] != '{' {
		return text, false, false, nil
	}
	for {
		t, err := scanInline(text, kv)
		if err != nil {
			return "", false, false, err
		}
		i := slices.IndexFunc(t.members, func(m member) bool { return hasPrefix(m.path, path) || hasPrefix(path, m.path) })
		if i < 0 {
			return text, removed, removed && len(t.members) == 0, nil
		}
		m := t.members[i]
		if !hasPrefix(m.path, path) {
			out, removed, empty, err := unsetMember(text, m.keyValue, path)
			if err != nil || !empty || len(m.path) != len(path)-1 {
				return out, removed, false, err
			}
		}
		text, removed = t.remove(text, i), true
	}
}

// insertAfter adds lines, given without their newlines, below the statement s of
// text. They're written as they are, so the caller indents them, with indentAt
// for a key next to s. An empty line is a blank one.
func insertAfter(text string, s statement, lines ...string) string {
	eol := lineEnding(text)
	block := strings.Join(lines, eol) + eol
	if !strings.HasSuffix(text[:s.end], "\n") {
		block = eol + block
	}
	return text[:s.end] + block + text[s.end:]
}

// cutLines removes the lines in text[start:end] and the blank lines around them,
// of which one stays between two other lines.
func cutLines(text string, start, end int) string {
	before, after := text[:start], text[end:]
	if n := len(strings.TrimRight(before, " \t\r\n")); n == 0 {
		before = ""
	} else {
		before = before[:lineEnd(before, n)]
	}
	blank := len(before) < start
	for after != "" {
		n := lineEnd(after, 0)
		if strings.TrimSpace(after[:n]) != "" {
			break
		}
		after, blank = after[n:], true
	}
	if blank && before != "" && after != "" {
		before += lineEnding(text)
	}
	return before + after
}

// commentStart returns the start of the comment lines directly above the line at
// start, or start if there are none or they begin the file. above is the end of
// the statement before, whose last line can look like a comment, or 0.
func commentStart(text string, above, start int) int {
	lines := strings.SplitAfter(strings.TrimPrefix(text[above:start], "\ufeff"), "\n")
	n := commentsAbove(lines, len(lines)-1)
	if above == 0 && n == 0 {
		return start
	}
	return start - len(strings.Join(lines[n:], ""))
}

func lineEnding(text string) string {
	if i := strings.IndexByte(text, '\n'); i > 0 && text[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// indentAt returns the spaces and tabs at i, such as a line's indentation.
func indentAt(text string, i int) string {
	return text[i : i+len(text[i:])-len(strings.TrimLeft(text[i:], " \t"))]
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

// keyValue is a key with its value, as a statement or in an inline table.
type keyValue struct {
	path                 []string // from the root
	valueStart, valueEnd int
}

// statement is a header or a key/value in a TOML text.
type statement struct {
	keyValue   // a header only has the path
	kind       stmtKind
	table      []string // the header it's under; for a header, its own path
	start, end int      // its lines, with the last line's newline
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
			s.valueStart = eq + 1 + len(indentAt(text, eq+1))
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

// inlineTable is a {…} value. It can span several lines, have comments, and end
// with a comma, as in TOML 1.1.
type inlineTable struct {
	path        []string
	open, close int // its braces
	members     []member
}

type member struct {
	keyValue
	start int // of its key
	comma int // the one after it, or -1
}

// scanInline lists the members of kv's inline table, but not those of the inline
// tables in it.
func scanInline(text string, kv keyValue) (inlineTable, error) {
	t := inlineTable{path: kv.path, open: kv.valueStart}
	pos := t.open + 1
	comma := false // whether the next member needs one before it
	for pos < len(text) {
		switch text[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		case '#':
			pos = lineEnd(text, pos)
		case '}':
			t.close = pos
			return t, nil
		case ',':
			if !comma {
				return t, scanError(text, pos)
			}
			t.members[len(t.members)-1].comma = pos
			comma = false
			pos++
		default:
			if comma {
				return t, scanError(text, pos)
			}
			m := member{start: pos, comma: -1}
			eq := scanUntil(text, pos, "=")
			if eq < 0 {
				return t, scanError(text, pos)
			}
			segs, err := SplitKey(text[pos:eq])
			if err != nil {
				return t, scanError(text, pos)
			}
			m.path = slices.Concat(t.path, segs)
			m.valueStart = eq + 1 + len(indentAt(text, eq+1))
			if m.valueEnd = valueEnd(text, m.valueStart); m.valueEnd < 0 {
				return t, scanError(text, pos)
			}
			t.members = append(t.members, m)
			pos, comma = m.valueEnd, true
		}
	}
	return t, scanError(text, t.open)
}

// add adds a member, given as key = value, after the last one.
func (t inlineTable) add(text, kv string) string {
	if len(t.members) == 0 {
		rest := text[t.open+1:]
		if strings.TrimSpace(text[t.open+1:t.close]) == "" {
			rest = " " + text[t.close:]
		}
		return text[:t.open+1] + " " + kv + rest
	}
	last := t.members[len(t.members)-1]
	start, end, ok := t.ownLines(text, last)
	if !ok {
		return text[:last.valueEnd] + ", " + kv + text[last.valueEnd:]
	}
	line := indentAt(text, start) + kv
	between := text[last.valueEnd:end]
	if last.comma < 0 {
		between = "," + between
	} else {
		line += ","
	}
	return text[:last.valueEnd] + between + line + lineEnding(text) + text[end:]
}

// remove removes the member at i with one comma.
func (t inlineTable) remove(text string, i int) string {
	m := t.members[i]
	start, end, ok := t.ownLines(text, m)
	if !ok {
		start, end = m.start, m.valueEnd
		if m.comma >= 0 {
			end = m.comma + 1
		}
		if i == len(t.members)-1 {
			start = len(strings.TrimRight(text[:start], " \t"))
		} else {
			end += len(indentAt(text, end))
		}
	}
	after := text[end:]
	if len(t.members) == 1 && strings.TrimSpace(text[t.open+1:start]+text[end:t.close]) == "" {
		start, after = t.open+1, text[t.close:]
	}
	before := text[:start]
	if m.comma < 0 && i > 0 {
		comma := t.members[i-1].comma
		before = text[:comma] + text[comma+1:start]
	}
	return before + after
}

// ownLines returns the lines of m, with a comment on the last one. ok is false if
// something else is on them.
func (t inlineTable) ownLines(text string, m member) (start, end int, ok bool) {
	start = strings.LastIndexByte(text[:m.start], '\n') + 1
	last := max(m.valueEnd, m.comma+1)
	end = lineEnd(text, last)
	rest := strings.TrimSpace(text[last:end])
	return start, end, strings.TrimSpace(text[start:m.start]) == "" && (rest == "" || rest[0] == '#')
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
	if n := strings.IndexAny(text[i:], "#\n,}"); n >= 0 {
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
