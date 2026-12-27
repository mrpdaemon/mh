package config

import (
	"strings"
	"testing"
)

func TestSetKey(t *testing.T) {
	const tricky = `# [repos.a]
[identity]
display_name = """
[repos.a]
path = "no" \""""""
github_owner = '''
[repos.a]
it's''''
[runner.tmux]
pinned = [ # ] "
  {name = "x]", panes = ["[repos.a]", 'a"']},
[ ]
]
[repos.a] # ["real"]
path = "old"
`
	for _, tt := range []struct{ name, text, key, want string }{
		{"empty file", "", "a.b.c", "[a.b]\nc = NEW\n"},
		{"trailing comment", "[a]\nb  =  \"x # y\"  # why\nc = 1\n", "a.b", "[a]\nb  =  NEW  # why\nc = 1\n"},
		{"bare value", "[a]\nb = true# why\n", "a.b", "[a]\nb = NEW# why\n"},
		{"array on one line", "[a]\nb = [\"]\", ']', [1]] # why\n", "a.b", "[a]\nb = NEW # why\n"},
		{"one-line triple quotes", "[a]\nb = \"\"\"x\"\" \\\"\"\"\"\"\" # why\n", "a.b", "[a]\nb = NEW # why\n"},
		{"no final newline", "[a]\nb = 1", "a.b", "[a]\nb = NEW"},
		{"quoted keys", "[a.\"x.y\"]\n'b' = 1\n[a.x.y]\nb = 2\n", `a."x.y".b`, "[a.\"x.y\"]\n'b' = NEW\n[a.x.y]\nb = 2\n"},
		{"quoted key with = and #", "[a]\n\"=#\" = 1\n", `a."=#"`, "[a]\n\"=#\" = NEW\n"},
		{"spaced header", "[ a . 'b' ] # x\nc = 1\n", "a.b.c", "[ a . 'b' ] # x\nc = NEW\n"},
		{"dotted key", "a . b.c = 1\n", "a.b.c", "a . b.c = NEW\n"},
		{"dotted key in a table", "[a]\nb.c = 1\n", "a.b.c", "[a]\nb.c = NEW\n"},
		{"byte order mark", "\ufeffa.b = 1\n", "a.b", "\ufeffa.b = NEW\n"},
		{"CRLF", "[a]\r\nb = 1\r\nc = 2 # x\r\n", "a.b", "[a]\r\nb = NEW\r\nc = 2 # x\r\n"},

		{"add to a table", "[a]\nb = 1 # x\n\n# about c\n[c]\nd = 1\n", "a.e", "[a]\nb = 1 # x\ne = NEW\n\n# about c\n[c]\nd = 1\n"},
		{"add after a long value", "[a]\nb = [\n  1,\n] # x\n[c]\n", "a.e", "[a]\nb = [\n  1,\n] # x\ne = NEW\n[c]\n"},
		{"add with indentation", "[a]\n\tb = 1\n  c = 2\n", "a.e", "[a]\n\tb = 1\n  c = 2\n  e = NEW\n"},
		{"add to an empty table", "[a] # x\n\n[b]\n", "a.e", "[a] # x\ne = NEW\n\n[b]\n"},
		{"add without a final newline", "[a]\nb = 1", "a.e", "[a]\nb = 1\ne = NEW\n"},
		{"add below a header without a newline", "[a]", "a.e", "[a]\ne = NEW\n"},
		{"add with CRLF", "[a]\r\nb = 1\r\n", "a.e", "[a]\r\nb = 1\r\ne = NEW\r\n"},
		{"add a key that needs quotes", "[a]\nb = 1\n", `a."x y"`, "[a]\nb = 1\n\"x y\" = NEW\n"},
		{"add a dotted key", "a.b.c = 1\na.b.d = 2\na.x = 3\n[z]\n", "a.b.e", "a.b.c = 1\na.b.d = 2\na.b.e = NEW\na.x = 3\n[z]\n"},
		{"add a dotted key in a table", "[a]\n  b.c.d = 1\n  x = 2\n", "a.b.e", "[a]\n  b.c.d = 1\n  b.e = NEW\n  x = 2\n"},
		{"add to a table with subtables", "[a]\nb = 1\n[a.c]\nd = 1\n", "a.e", "[a]\nb = 1\ne = NEW\n[a.c]\nd = 1\n"},

		{"new table", "[a]\nb = 1\n", "c.d", "[a]\nb = 1\n\n[c]\nd = NEW\n"},
		{"new table that needs quotes", "[a]\n", `a."x.y".b`, "[a]\n\n[a.\"x.y\"]\nb = NEW\n"},
		{"new table after a blank line", "[a]\n\n", "c.d", "[a]\n\n[c]\nd = NEW\n"},
		{"new table without a final newline", "[a]\nb = 1", "c.d", "[a]\nb = 1\n\n[c]\nd = NEW\n"},
		{"new table with CRLF", "[a]\r\nb = 1\r\n", "c.d", "[a]\r\nb = 1\r\n\r\n[c]\r\nd = NEW\r\n"},
		{"new table above its subtable", "[a.b.c]\nd = 1\n", "a.b.x", "[a.b.c]\nd = 1\n\n[a.b]\nx = NEW\n"},
		{"new table below a dotted one", "[a]\nb.c = 1\n", "a.b.x.y", "[a]\nb.c = 1\n\n[a.b.x]\ny = NEW\n"},
		{"similar names", "[ab]\nc = 1\n[a.b]\nc = 1\n", "a.c", "[ab]\nc = 1\n[a.b]\nc = 1\n\n[a]\nc = NEW\n"},

		{"header-like lines", tricky, "repos.a.path", strings.Replace(tricky, `"old"`, "NEW", 1)},
		{"add after header-like lines", tricky, "repos.a.label", tricky + "label = NEW\n"},
		{"add between header-like lines", tricky, "runner.tmux.split", strings.Replace(tricky, "[ ]\n]\n", "[ ]\n]\nsplit = NEW\n", 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path, err := SplitKey(tt.key)
			if err != nil {
				t.Fatal(err)
			}
			for _, value := range []string{`"new"`, "[1, 2]"} {
				want := strings.Replace(tt.want, "NEW", value, 1)
				if got, err := setKey(tt.text, path, value); err != nil || got != want {
					t.Errorf("%v, got\n%q\nwant\n%q", err, got, want)
				}
			}
		})
	}

	for _, tt := range []struct{ name, text, key, want string }{
		{"array over several lines", "[a]\nb = [\n1]\n", "a.b", "the value of a.b spans several lines"},
		{"string over several lines", "[a]\nb = '''\n'''\n", "a.b", "the value of a.b spans several lines"},
		{"inline table", "a = {b = 1}\n", "a.b", "a is an inline table"},
		{"whole inline table", "[a]\nb = {c = 1} # x\n", "a.b", "a.b is an inline table"},
		{"inline table over several lines", "[a]\nb = {c = [\n1]}\n", "a.b", "a.b is an inline table"},
		{"new key in an inline table", "[a]\nb = {}\n", "a.b.c.d", "a.b is an inline table"},
		{"new key below a string", "[a]\nb = \"x\"\n", "a.b.c", "a.b isn't a table"},
		{"table header", "[a.b]\nc = 1\n", "a.b", "a.b is a table"},
		{"empty table", "[a.b]\n", "a.b", "a.b is a table"},
		{"subtable header", "[a]\n[a.b.c]\nd = 1\n", "a.b", "a.b is a table"},
		{"dotted keys", "[a]\nb.c = 1\n", "a.b", "a.b is a table"},
		{"dotted keys at the top", "a.b.c = 1\n", "a.b", "a.b is a table"},
		{"array of tables", "[a]\n[[a.b]]\nc = 1\n", "a.b", "[[a.b]] is an array of tables"},
		{"key in an array of tables", "[[a.b]]\nc = 1\n", "a.b.c", "[[a.b]] is an array of tables"},
		{"key below an array of tables", "[[a]]\n[a.b]\nc = 1\n", "a.b.c", "[[a]] is an array of tables"},
		{"key it can't parse", "[a]\nb = 1\n\"\\q\" = 1\n", "a.b", "can't read line 3"},
		{"header it can't parse", "[a\n", "a.b", "can't read line 1"},
		{"unterminated value", "[a]\nb = [1\n", "a.b", "can't read line 2"},
		{"no value", "[a]\nb =", "a.b", "can't read line 2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path, err := SplitKey(tt.key)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := setKey(tt.text, path, "1"); err == nil || got != "" || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%q, %v; want %q", got, err, tt.want)
			}
		})
	}
}
