package transcript

import (
	"regexp"
	"strings"
)

// agentRunRE matches `mh agent run` where a command starts, after optional assignments, nice and a path.
var agentRunRE = regexp.MustCompile(`^[ \t]*` +
	`(?:[A-Za-z_]\w*=(?:"[^"]*"|'[^']*'|[^\s;&|()"'])*[ \t]+)*` +
	`(?:nice(?:[ \t]+-n[ \t]*-?\d+|[ \t]+--adjustment=-?\d+|[ \t]+-\d+)?[ \t]+)?` +
	`(?:["']?[^\s;&|()"']*/mh["']?|mh)[ \t]+agent[ \t]+run(?:[\s;&|)]|$)`)

// AgentRunLines returns the lines of a shell command that run `mh agent run`, cleaned.
func AgentRunLines(command string) string {
	var b strings.Builder
	for line := range strings.Lines(command) { // so that an unterminated escape ends with its line
		b.WriteString(stripControl(line))
	}
	text, starts := scanShell(b.String())
	var lines []string
	end := -1 // of the last line added
	for _, i := range starts {
		if i <= end || !agentRunRE.MatchString(text[i:]) {
			continue
		}
		end = len(text)
		if n := strings.IndexByte(text[i:], '\n'); n >= 0 {
			end = i + n
		}
		lines = append(lines, strings.TrimSpace(text[strings.LastIndexByte(text[:i], '\n')+1:end]))
	}
	return strings.Join(lines, "\n")
}

var (
	heredocRE = regexp.MustCompile(`^<<(-?)[ \t]*((?:\\.|'[^'\n]*'|"[^"\n]*"|[^\s;&|<>()'"\\])+)`)
	// literalRE matches '…' and $'…', to the end if they aren't closed.
	literalRE = regexp.MustCompile(`^(?:'[^']*'?|\$'(?:[^'\\]|\\[\s\S])*'?)`)
	unquoter  = strings.NewReplacer(`\`, "", `'`, "", `"`, "")
)

type heredoc struct {
	end  string
	tabs bool // <<-, whose lines can be indented with tabs
}

// scanShell returns command without its heredoc bodies and with continued lines
// joined, and the offsets in that where a command can start, which are never in
// a quoted string or a comment. It knows just enough shell syntax for that.
func scanShell(command string) (text string, starts []int) {
	var out strings.Builder
	var docs []heredoc // opened on this line
	var open []byte    // the enclosing `"`, `(` and, for each parenthesis in arithmetic, `+`
	starts = []int{0}
	for s := command; s != ""; {
		var in byte
		if len(open) > 0 {
			in = open[len(open)-1]
		}
		n, start := 1, false // how much of s to copy, and whether a command can start after it
		switch {
		case strings.HasPrefix(s, "\\\n"):
			out.WriteByte(' ')
			s = s[2:]
			continue
		case s[0] == '\n' && in != '"':
			out.WriteByte('\n')
			starts = append(starts, out.Len())
			s = s[1:]
			for _, d := range docs {
				s = d.skip(s)
			}
			docs = nil
			continue
		case s[0] == '\\':
			n = min(2, len(s))
		case strings.HasPrefix(s, "$(("):
			n, open = 3, append(open, '+', '+')
		case strings.HasPrefix(s, "$("):
			n, start, open = 2, true, append(open, '(')
		case s[0] == '"' && in == '"':
			open = open[:len(open)-1]
		case in == '"':
		case s[0] == '"':
			open = append(open, '"')
		case s[0] == '\'', strings.HasPrefix(s, "$'"):
			n = len(literalRE.FindString(s))
		case s[0] == '#' && (out.Len() == 0 || strings.IndexByte(" \t\n;&|()", out.String()[out.Len()-1]) >= 0):
			if n = strings.IndexByte(s, '\n'); n < 0 {
				n = len(s)
			}
		case in == '+' && s[0] == '(':
			open = append(open, '+')
		case strings.HasPrefix(s, "(("):
			n, start, open = 2, true, append(open, '+', '+')
		case s[0] == '(':
			start, open = true, append(open, '(')
		case s[0] == ')' && in != 0:
			open = open[:len(open)-1]
		case strings.IndexByte(";&|", s[0]) >= 0:
			start = true
		case strings.HasPrefix(s, "<<<"):
			n = 3
		case in != '+' && strings.HasPrefix(s, "<<"):
			if m := heredocRE.FindStringSubmatch(s); m != nil {
				n, docs = len(m[0]), append(docs, heredoc{unquoter.Replace(m[2]), m[1] != ""})
			}
		}
		out.WriteString(s[:n])
		s = s[n:]
		if start {
			starts = append(starts, out.Len())
		}
	}
	return out.String(), starts
}

// skip returns what follows the heredoc's end in s, which is nothing if it never ends.
func (h heredoc) skip(s string) string {
	for s != "" {
		var line string
		line, s, _ = strings.Cut(s, "\n")
		if h.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == h.end {
			break
		}
	}
	return s
}
