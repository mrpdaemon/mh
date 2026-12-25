package gates

import (
	"regexp"
	"slices"
	"strings"
)

// Words that can come before a command: variable assignments, and the shell's own.
var (
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	keywords   = []string{"if", "then", "elif", "else", "while", "until", "do", "{", "!", "time"}
)

// Match returns the first of cmds that the shell command line runs, or nil. It
// looks behind separators and into command substitutions, but not into what
// other programs run, such as sh -c.
func Match(line string, cmds []Command) Command {
	p := parser{line: line}
	p.list(0)
	for _, words := range p.commands {
		for _, c := range cmds {
			if c.matches(words) {
				return c
			}
		}
	}
	return nil
}

func (c Command) matches(words []string) bool {
	for len(words) > 0 && (assignment.MatchString(words[0]) || slices.Contains(keywords, words[0])) {
		words = words[1:]
	}
	if len(words) < len(c) {
		return false
	}
	for i, w := range c {
		if w != AnyWord && w != words[i] {
			return false
		}
	}
	return true
}

// maxDepth keeps a line of nothing but parentheses from exhausting the stack.
const maxDepth = 100

// parser splits a command line into commands and their words. It knows enough of
// the shell's syntax that quoted text, comments and here-documents neither look
// like commands nor hide the ones after them.
type parser struct {
	line     string
	pos      int
	depth    int
	commands [][]string
	heredocs []heredoc // their text starts after the current line
}

type heredoc struct {
	end  string
	tabs bool // <<- allows tabs before end
}

// list reads commands up to the unquoted byte end, or all of them if it's 0.
func (p *parser) list(end byte) {
	if p.depth >= maxDepth {
		return
	}
	p.depth++
	defer func() { p.depth-- }()

	var words []string
	var word strings.Builder
	inWord := false // tells an empty word from none
	add := func(s string) { word.WriteString(s); inWord = true }
	endWord := func() {
		if inWord {
			words = append(words, word.String())
		}
		word.Reset()
		inWord = false
	}
	endCommand := func() {
		if endWord(); len(words) > 0 {
			p.commands = append(p.commands, words)
		}
		words = nil
	}
	defer endCommand()

	for p.pos < len(p.line) {
		c := p.line[p.pos]
		p.pos++
		if end != 0 && c == end {
			return
		}
		switch c {
		case ' ', '\t', '\r', '>':
			endWord()
		case ';', '&', '|', ')':
			endCommand()
		case '\n':
			endCommand()
			p.skipHeredocs()
		case '(':
			endCommand()
			p.list(')')
		case '\'':
			text, _, _ := strings.Cut(p.line[p.pos:], "'")
			p.pos = min(p.pos+len(text)+1, len(p.line))
			add(text)
		case '"':
			add(p.quoted())
		case '`':
			add("")
			p.list('`')
		case '\\':
			if next := p.next(); next != "\n" {
				add(next)
			}
		case '#':
			if inWord {
				add("#")
			} else {
				comment, _, _ := strings.Cut(p.line[p.pos:], "\n")
				p.pos += len(comment)
			}
		case '<':
			endWord()
			p.redirect()
		default:
			if c == '$' && p.skip("'") {
				add(p.ansiQuoted())
				continue
			}
			add(string([]byte{c}))
			if c == '$' && p.skip("(") {
				p.list(')')
			}
		}
	}
}

// next reads one byte, or "" at the end.
func (p *parser) next() string {
	if p.pos == len(p.line) {
		return ""
	}
	p.pos++
	return p.line[p.pos-1 : p.pos]
}

func (p *parser) skip(prefix string) bool {
	ok := strings.HasPrefix(p.line[p.pos:], prefix)
	if ok {
		p.pos += len(prefix)
	}
	return ok
}

// ansiQuoted reads the rest of a $'…' text, in which \' doesn't end it. Other
// escapes aren't decoded.
func (p *parser) ansiQuoted() string {
	var text strings.Builder
	for {
		switch c := p.next(); c {
		case "", "'":
			return text.String()
		case `\`:
			text.WriteString(p.next())
		default:
			text.WriteString(c)
		}
	}
}

// quoted reads the rest of a double-quoted text, whose substitutions still run.
func (p *parser) quoted() string {
	var text strings.Builder
	for {
		switch c := p.next(); c {
		case "", `"`:
			return text.String()
		case `\`:
			next := p.next()
			if next != "" && !strings.Contains("$`\"\\\n", next) {
				text.WriteString(c)
			}
			if next != "\n" {
				text.WriteString(next)
			}
		case "`":
			p.list('`')
		default:
			text.WriteString(c)
			if c == "$" && p.skip("(") {
				p.list(')')
			}
		}
	}
}

var heredocStart = regexp.MustCompile(`^<(-?)[ \t]*((?:'[^'\n]*'|"[^"\n]*"|[^\s;&|()<>'"])+)`)

// redirect reads what follows a <, and remembers a here-document.
func (p *parser) redirect() {
	if p.skip("<<") {
		return
	}
	if m := heredocStart.FindStringSubmatch(p.line[p.pos:]); m != nil {
		p.pos += len(m[0])
		p.heredocs = append(p.heredocs, heredoc{strings.NewReplacer("'", "", `"`, "", `\`, "").Replace(m[2]), m[1] != ""})
	}
}

// skipHeredocs skips the here-documents of the line that just ended. One without
// an end is read as commands, since the << may have been something else.
func (p *parser) skipHeredocs() {
	for _, h := range p.heredocs {
		pos := p.pos
		for line := range strings.Lines(p.line[p.pos:]) {
			pos += len(line)
			line = strings.TrimSuffix(line, "\n")
			if h.tabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == h.end {
				p.pos = pos
				break
			}
		}
	}
	p.heredocs = nil
}
