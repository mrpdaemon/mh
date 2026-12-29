package config

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	m := map[string]any{}
	if _, err := toml.Decode(text, &m); err != nil {
		t.Fatalf("%v in\n%s", err, text)
	}
	return m
}

func splitKey(t *testing.T, key string) []string {
	t.Helper()
	path, err := SplitKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// The TOML library reads these forms of TOML 1.1, so the edits have to handle them.
func TestInlineTableForms(t *testing.T) {
	want := map[string]any{"a": map[string]any{"b": int64(1), "c": int64(2)}}
	for _, text := range []string{
		"a = {b = 1, c = 2,}\n",
		"a = {\n  b = 1,\n  c = 2\n}\n",
		"a = { # }\n  b = 1 # ,\n  , c = 2,\n\n}\n",
	} {
		if got := decode(t, text); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v", text, got)
		}
	}
	for _, text := range []string{"a = {,}\n", "a = {b = 1,,}\n", "a = {b = 1 c = 2}\n"} {
		if _, err := toml.Decode(text, &map[string]any{}); err == nil {
			t.Errorf("%q is valid", text)
		}
	}
}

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

		{"member", "a = {b = 1}\n", "a.b", "a = {b = NEW}\n"},
		{"member among others", "[a]\nb = { c = 1, d = \"x\" , e = true } # why\n", "a.b.d", "[a]\nb = { c = 1, d = NEW , e = true } # why\n"},
		{"last bare member", "a = { b = 1, c = true }\n", "a.c", "a = { b = 1, c = NEW }\n"},
		{"member after tricky strings", "a = { b = \"}, c = 1 #\", 'x,y' = ['{', \"\\\"}\"], c = 2 }\n", "a.c", "a = { b = \"}, c = 1 #\", 'x,y' = ['{', \"\\\"}\"], c = NEW }\n"},
		{"quoted member", "a = { \"x.y\" = 1, x.y = 2 }\n", `a."x.y"`, "a = { \"x.y\" = NEW, x.y = 2 }\n"},
		{"nested member", "a = { b = { c = 1 }, d = { c = 2 } }\n", "a.d.c", "a = { b = { c = 1 }, d = { c = NEW } }\n"},
		{"dotted member", "a = { b.c = 1, b.d = 2 }\n", "a.b.d", "a = { b.c = 1, b.d = NEW }\n"},
		{"member of a dotted key", "a.b = { c = 1 }\n", "a.b.c", "a.b = { c = NEW }\n"},
		{"member on its own line", "a = {\n  b = 1, # b\n  c = 2  # c\n}\n", "a.c", "a = {\n  b = 1, # b\n  c = NEW  # c\n}\n"},

		{"add a member", "[a]\nb = { c = 1 } # why\n", "a.b.d", "[a]\nb = { c = 1, d = NEW } # why\n"},
		{"add a member without spaces", "a = {b = 1}\n", "a.c", "a = {b = 1, c = NEW}\n"},
		{"add a member after a comma", "a = { b = 1, }\n", "a.c", "a = { b = 1, c = NEW, }\n"},
		{"add a member without a final newline", "a = { b = 1 }", "a.c", "a = { b = 1, c = NEW }"},
		{"add a member that needs quotes", "a = { b = 1 }\n", `a."x y"`, "a = { b = 1, \"x y\" = NEW }\n"},
		{"add to {}", "[a]\nb = {}\n", "a.b.c", "[a]\nb = { c = NEW }\n"},
		{"add to { }", "[a]\nb = { }\n", "a.b.c", "[a]\nb = { c = NEW }\n"},
		{"add to an empty one with a comment", "a = {\n  # none\n}\n", "a.b", "a = { b = NEW\n  # none\n}\n"},
		{"add to a nested one", "a = { b = { c = 1 }, d = 2 }\n", "a.b.e", "a = { b = { c = 1, e = NEW }, d = 2 }\n"},
		{"add a nested one", "a = { b = { c = 1 } }\n", "a.d.e.f", "a = { b = { c = 1 }, d = { e = { f = NEW } } }\n"},
		{"add a nested one to {}", "[a]\nb = {}\n", "a.b.c.d", "[a]\nb = { c = { d = NEW } }\n"},
		{"add next to a dotted member", "a = { b.c = 1, d = 2 }\n", "a.b.e", "a = { b.c = 1, d = 2, b.e = NEW }\n"},
		{"add below a dotted member's table", "a = { b.c.d = 1 }\n", "a.b.e.f", "a = { b.c.d = 1, b.e = { f = NEW } }\n"},
		{"add a line", "a = {\n\tb = 1, # b\n\tc = 2  # c\n\t# end\n}\n", "a.d", "a = {\n\tb = 1, # b\n\tc = 2,  # c\n\td = NEW\n\t# end\n}\n"},
		{"add a line after a comma", "a = {\n  b = 1, # b\n}\n", "a.c", "a = {\n  b = 1, # b\n  c = NEW,\n}\n"},
		{"add a line after a long value", "a = {\n  b = [\n    1\n  ]\n}\n", "a.c", "a = {\n  b = [\n    1\n  ],\n  c = NEW\n}\n"},
		{"add a line with CRLF", "a = {\r\n  b = 1\r\n}\r\n", "a.c", "a = {\r\n  b = 1,\r\n  c = NEW\r\n}\r\n"},
		{"add before a brace on the last line", "a = {\n  b = 1,\n  c = 2 }\n", "a.d", "a = {\n  b = 1,\n  c = 2, d = NEW }\n"},
		{"add before a comment", "a = { b = 1 # b\n}\n", "a.c", "a = { b = 1, c = NEW # b\n}\n"},

		{"header-like lines", tricky, "repos.a.path", strings.Replace(tricky, `"old"`, "NEW", 1)},
		{"add after header-like lines", tricky, "repos.a.label", tricky + "label = NEW\n"},
		{"add between header-like lines", tricky, "runner.tmux.split", strings.Replace(tricky, "[ ]\n]\n", "[ ]\n]\nsplit = NEW\n", 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := splitKey(t, tt.key)
			for _, value := range []string{`"new"`, "[1, 2]"} {
				want := strings.Replace(tt.want, "NEW", value, 1)
				got, err := setKey(tt.text, path, value)
				if err != nil || got != want {
					t.Fatalf("%v, got\n%q\nwant\n%q", err, got, want)
				}
				data := decode(t, tt.text)
				if !insertKey(data, path, decode(t, "v = "+value)["v"]) || !reflect.DeepEqual(decode(t, got), data) {
					t.Errorf("%q reads as %v, want %v", got, decode(t, got), data)
				}
			}
		})
	}

	for _, tt := range []struct{ name, text, key, want string }{
		{"array over several lines", "[a]\nb = [\n1]\n", "a.b", "the value of a.b spans several lines"},
		{"string over several lines", "[a]\nb = '''\n'''\n", "a.b", "the value of a.b spans several lines"},
		{"whole inline table", "[a]\nb = {c = 1} # x\n", "a.b", "a.b is an inline table"},
		{"inline table over several lines", "[a]\nb = {c = [\n1]}\n", "a.b", "a.b is an inline table"},
		{"inline table in an inline table", "a = {b = {c = 1}}\n", "a.b", "a.b is an inline table"},
		{"dotted keys in an inline table", "a = {b.c = 1}\n", "a.b", "a.b is a table"},
		{"member over several lines", "a = {b = [\n1]}\n", "a.b", "the value of a.b spans several lines"},
		{"key below a string in an inline table", "a = {b = \"x\"}\n", "a.b.c", "a.b isn't a table"},
		{"key below an array of inline tables", "a = {b = [{c = 1}]}\n", "a.b.c", "a.b isn't a table"},
		{"member it can't parse", "a = {\nb = 1,\n\"\\q\" = 1}\n", "a.c", "can't read line 3"},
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
			got, err := setKey(tt.text, splitKey(t, tt.key), "1")
			if err == nil || got != "" || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%q, %v; want %q", got, err, tt.want)
			}
			if errors.Is(err, errIsTable) != strings.HasSuffix(tt.want, " is a table") {
				t.Errorf("%v: errIsTable is wrong", err)
			}
		})
	}
}

func TestUnsetKey(t *testing.T) {
	for _, tt := range []struct{ name, text, key, want string }{
		{"key", "[a]\nb = 1 # why\nc = 2\n", "a.b", "[a]\nc = 2\n"},
		{"key over several lines", "[a]\nb = [\n  1, # ]\n] # why\nc = 2\n", "a.b", "[a]\nc = 2\n"},
		{"comments around a key", "[a]\n# b\nb = 1\n# c\nc = 2\n", "a.b", "[a]\n# b\n# c\nc = 2\n"},
		{"blank lines around a key", "[a]\nb = 1\n\n\nc = 2\n\n\nd = 3\n", "a.c", "[a]\nb = 1\n\nd = 3\n"},
		{"last key in the file", "[a]\nb = 1  \n\nc = 2", "a.c", "[a]\nb = 1  \n"},
		{"first key in the file", "\na.b = 1\n\na.c = 2\n", "a.b", "a.c = 2\n"},
		{"byte order mark", "\ufeffa.b = 1\na.c = 2\n", "a.b", "\ufeffa.c = 2\n"},
		{"quoted key", "[a.\"x.y\"]\n'b c' = 1\nd = 1\n[a.x.y]\n\"b c\" = 2\n", `a."x.y"."b c"`, "[a.\"x.y\"]\nd = 1\n[a.x.y]\n\"b c\" = 2\n"},
		{"CRLF", "[a]\r\nb = 1\r\n\r\nc = 2\r\n\r\nd = 3\r\n", "a.c", "[a]\r\nb = 1\r\n\r\nd = 3\r\n"},
		{"dotted key in a table", "[a]\nb.c = 1\nb.d = 2\n", "a.b.c", "[a]\nb.d = 2\n"},

		{"only key of a table", "[a]\nx = 1\n\n# b\n[a.b]\n# c\nc = 1\n\n# d\n[d]\n", "a.b.c", "[a]\nx = 1\n\n# d\n[d]\n"},
		{"only key of a table with a comment after it", "[a]\nx = 1\n[b]\nc = 1\n# was d = 2\n", "b.c", "[a]\nx = 1\n# was d = 2\n"},
		{"only key of a table with subtables", "[a]\nb = 1\n[a.c]\nd = 1\n", "a.b", "[a.c]\nd = 1\n"},
		{"only dotted key below a header", "[a]\nb.c = 1\n", "a.b.c", "[a]\n"},
		{"only key of the file", "[a.b]\nc = 1\n", "a.b.c", ""},

		{"first member", "a = { b = 1, c = 2 } # why\n", "a.b", "a = { c = 2 } # why\n"},
		{"middle member", "a = {b = 1, c = [1, 2], d = 3}\n", "a.c", "a = {b = 1, d = 3}\n"},
		{"last member", "a = { b = 1, c = 2 }\n", "a.c", "a = { b = 1 }\n"},
		{"last member with a comma", "a = { b = 1, c = 2, }\n", "a.c", "a = { b = 1, }\n"},
		{"member among tricky strings", "a = { b = \"}, c = 1 #\", c = '},{', d = \"\\\", c\" }\n", "a.c", "a = { b = \"}, c = 1 #\", d = \"\\\", c\" }\n"},
		{"dotted members", "a = { b.c = 1, d = 2, b.e = 3 }\n", "a.b", "a = { d = 2 }\n"},
		{"one dotted member", "a = { b.c = 1, b.e = 3 }\n", "a.b.c", "a = { b.e = 3 }\n"},
		{"nested member", "a = { b = { c = 1, d = 2 }, e = 3 }\n", "a.b.c", "a = { b = { d = 2 }, e = 3 }\n"},
		{"nested table", "a = { b = { c = 1, d = 2 }, e = 3 }\n", "a.b", "a = { e = 3 }\n"},
		{"only member of a nested table", "a = { b = { c = 1 }, e = 3 }\n", "a.b.c", "a = { e = 3 }\n"},
		{"only member of the only nested table", "[x]\na = { b = { c = 1 } }\n", "x.a.b.c", "[x]\na = {}\n"},
		{"only dotted member", "a = { b.c = 1 }\n", "a.b.c", "a = {}\n"},
		{"only member", "[a]\nb = { c = 1 } # why\nd = { c = 1 }\n", "a.b.c", "[a]\nd = { c = 1 }\n"},
		{"only member below a header", "[a]\nb = { c = 1 }\n", "a.b.c", "[a]\n"},
		{"only member with a comma", "[a]\nx = { b = { c = 1, }, }\n", "a.x.b.c", "[a]\nx = {}\n"},

		{"member on its own line", "a = {\n  # b\n  b = 1, # why\n  # c\n  c = 2\n}\n", "a.b", "a = {\n  # b\n  # c\n  c = 2\n}\n"},
		{"last member on its own line", "a = {\n  b = 1, # b\n  c = 2 # c\n}\n", "a.c", "a = {\n  b = 1 # b\n}\n"},
		{"last member on its own line with a comma", "a = {\n  b = 1, # b\n  c = 2, # c\n}\n", "a.c", "a = {\n  b = 1, # b\n}\n"},
		{"last member before a brace", "a = { b = 1, # b\n  c = 2 }\n", "a.c", "a = { b = 1 # b\n }\n"},
		{"member before a comma on the next line", "a = {\n  b = 1\n  , c = 2\n}\n", "a.b", "a = {\n  c = 2\n}\n"},
		{"member after a comma on its line", "a = {\n  b = 1\n  , c = 2\n}\n", "a.c", "a = {\n  b = 1\n  \n}\n"},
		{"member on its own line with CRLF", "a = {\r\n  b = 1,\r\n  c = 2\r\n}\r\n", "a.b", "a = {\r\n  c = 2\r\n}\r\n"},

		{"nothing there", "[a]\nb = 1\n\n\n", "a.c", "[a]\nb = 1\n\n\n"},
		{"nothing in an inline table", "a = { b = 1 }\n", "a.c", "a = { b = 1 }\n"},
		{"nothing in an empty inline table", "[a]\nb = {}\n", "a.b.c", "[a]\nb = {}\n"},
		{"nothing in a nested inline table", "a = { b = {} }\n", "a.b.c", "a = { b = {} }\n"},
		{"nothing below a value", "[a]\nb = 1\n", "a.b.c", "[a]\nb = 1\n"},
		{"nothing below a value in an inline table", "a = { b = 1 }\n", "a.b.c", "a = { b = 1 }\n"},
		{"nothing below an empty header", "[a]\n[b]\n", "a.c", "[a]\n[b]\n"},
	} {
		t.Run(tt.name, func(t *testing.T) { checkUnset(t, tt.text, tt.key, tt.want) })
	}

	for _, tt := range []struct{ name, text, key, want string }{
		{"only key", "# a\n[a] # why\nb = 1\n\n[c]\n", "a.b", "# a\n[a] # why\n\n[c]\n"},
		{"only inline table", "[a]\n# b\nb = { c = 1 }\n", "a.b", "[a]\n# b\n"},
		{"table below the header", "[a]\n\n# b\n[a.b]\nc = 1\n\n[d]\n", "a.b", "[a]\n\n[d]\n"},
		{"inline table above the key", "[a]\nb = { c = 1 }\nd = 1\n", "a.b.c", "[a]\nd = 1\n"},
	} {
		t.Run("keep the header/"+tt.name, func(t *testing.T) {
			if got, removed, err := unsetKey(tt.text, splitKey(t, tt.key), true); err != nil || !removed || got != tt.want {
				t.Errorf("%v, %v, got\n%q\nwant\n%q", err, removed, got, tt.want)
			}
		})
	}

	for _, tt := range []struct{ name, text, key, want string }{
		{"array of tables", "[[a.b]]\nc = 1\n", "a.b", "[[a.b]] is an array of tables"},
		{"key in an array of tables", "[[a.b]]\nc = 1\n", "a.b.c", "[[a.b]] is an array of tables"},
		{"array of tables below a table", "[a]\nb = 1\n[[a.c]]\nd = 1\n", "a", "[[a.c]] is an array of tables"},
		{"key it can't parse", "[a]\nb = 1\n\"\\q\" = 1\n", "a.b", "can't read line 3"},
		{"member it can't parse", "a = {b = 1, \"\\q\" = 1}\n", "a.b", "can't read line 1"},
		{"no comma between members", "a = { b = 1\nc = 2 }\n", "a.c", "can't read line 2"},
		{"no comma after a string", "a = { b = \"x\" c = 2 }\n", "a.c", "can't read line 1"},
		{"two commas", "a = { b = 1,\n, c = 2 }\n", "a.c", "can't read line 2"},
		{"only a comma", "a = {,}\n", "a.b", "can't read line 1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got, removed, err := unsetKey(tt.text, splitKey(t, tt.key), false); err == nil || got != "" || removed || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%q, %v, %v; want %q", got, removed, err, tt.want)
			}
		})
	}
}

// checkUnset also checks what the text decodes to, apart from empty tables above key.
func checkUnset(t *testing.T, text, key, want string) {
	t.Helper()
	path := splitKey(t, key)
	got, removed, err := unsetKey(text, path, false)
	if err != nil || got != want || removed != (got != text) {
		t.Fatalf("%v, %v, got\n%s\nwant\n%s\n(%q)", err, removed, got, want, got)
	}
	before, after := decode(t, text), decode(t, got)
	if deleteKey(before, path) != removed || deleteKey(after, path) || !reflect.DeepEqual(after, before) {
		t.Errorf("%q reads as %v, want %v", got, after, before)
	}
}

// Every form a profile can have, with other tables around it.
func TestUnsetProfile(t *testing.T) {
	const (
		head = "# My profiles.\n[roles]\nprofile = \"main\"\n"
		tail = "\n# The main one.\n[profiles.main.roles]\ncoordinator = { harness = \"agy\" }\n"
	)
	// key and role are what's left without the reviewer's model and without the reviewer.
	for _, tt := range []struct{ name, text, key, role string }{
		{
			"inline tables",
			"# Quick.\n[profiles.quick.roles]\n# r\nreviewer = { harness = \"agy\", model = \"a,{}#b\" } # why\nbuilder = { model = \"sonnet\" }\n",
			"# Quick.\n[profiles.quick.roles]\n# r\nreviewer = { harness = \"agy\" } # why\nbuilder = { model = \"sonnet\" }\n",
			"# Quick.\n[profiles.quick.roles]\n# r\nbuilder = { model = \"sonnet\" }\n",
		},
		{
			"headers",
			"# Quick.\n[profiles.quick.roles.builder]\nmodel = \"sonnet\"\n\n# r\n# r2\n[profiles.quick.roles.reviewer] # why\nharness = \"agy\"\n\nmodel = \"[x]\" # m\n",
			"# Quick.\n[profiles.quick.roles.builder]\nmodel = \"sonnet\"\n\n# r\n# r2\n[profiles.quick.roles.reviewer] # why\nharness = \"agy\"\n",
			"# Quick.\n[profiles.quick.roles.builder]\nmodel = \"sonnet\"\n",
		},
		{
			"dotted keys",
			"[profiles]\nquick.roles.reviewer.harness = \"agy\"\nquick.roles.reviewer.model = \"x\"\nquick.roles.builder.model = \"sonnet\"\n",
			"[profiles]\nquick.roles.reviewer.harness = \"agy\"\nquick.roles.builder.model = \"sonnet\"\n",
			"[profiles]\nquick.roles.builder.model = \"sonnet\"\n",
		},
		{
			"dotted keys in the profile's table",
			"[profiles.quick]\nroles.reviewer.harness = \"agy\"\nroles.reviewer.model = \"x\"\nroles.builder = { model = \"sonnet\" }\n",
			"[profiles.quick]\nroles.reviewer.harness = \"agy\"\nroles.builder = { model = \"sonnet\" }\n",
			"[profiles.quick]\nroles.builder = { model = \"sonnet\" }\n",
		},
		{
			"nested inline tables",
			"[profiles.quick]\nroles = { reviewer = { harness = \"agy\", model = \"x\" }, builder.model = \"sonnet\" }\n",
			"[profiles.quick]\nroles = { reviewer = { harness = \"agy\" }, builder.model = \"sonnet\" }\n",
			"[profiles.quick]\nroles = { builder.model = \"sonnet\" }\n",
		},
		{
			"headers and inline tables",
			"[profiles.quick.roles]\nbuilder = { model = \"sonnet\" }\n\n[profiles.quick.roles.reviewer]\nharness = \"agy\"\nmodel = \"x\"\n",
			"[profiles.quick.roles]\nbuilder = { model = \"sonnet\" }\n\n[profiles.quick.roles.reviewer]\nharness = \"agy\"\n",
			"[profiles.quick.roles]\nbuilder = { model = \"sonnet\" }\n",
		},
	} {
		for _, step := range []struct{ name, key, want string }{
			{"key", "profiles.quick.roles.reviewer.model", "\n" + tt.key},
			{"role", "profiles.quick.roles.reviewer", "\n" + tt.role},
			{"profile", "profiles.quick", ""},
		} {
			t.Run(tt.name+"/"+step.name, func(t *testing.T) {
				inside, wantInside := head+"\n"+tt.text+tail, head+step.want+tail
				checkUnset(t, inside, step.key, wantInside)
				checkUnset(t, head+tail+"\n"+tt.text, step.key, head+tail+step.want)
				crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
				checkUnset(t, crlf(inside), step.key, crlf(wantInside))
			})
		}
	}

	for _, tt := range []struct{ name, text, want string }{
		{
			"spread over the file",
			"# File.\n[profiles.q.roles.builder]\nmodel = \"x\"\n\n[a]\nb = 1\n\n# q\n\n# r\n[profiles.q.roles.reviewer]\nmodel = \"x\"\n# after\n\n[c]\n",
			"# File.\n\n[a]\nb = 1\n\n# q\n\n# after\n\n[c]\n",
		},
		{
			"dotted keys at the root",
			"profiles.q.roles.builder.model = \"x\"\nprofiles.r.roles.builder.model = \"x\"\n",
			"profiles.r.roles.builder.model = \"x\"\n",
		},
		{
			"a member of profiles",
			"profiles = { q = { roles = { builder = { model = \"x\" } } }, r = { roles = {} } }\n",
			"profiles = { r = { roles = {} } }\n",
		},
		{
			"similar names",
			"[profiles.q.roles]\n[profiles.qq.roles]\n[profiles.\"q.roles\".roles]\n",
			"[profiles.qq.roles]\n[profiles.\"q.roles\".roles]\n",
		},
		{
			"below a string that ends like a comment",
			"[a]\nb = \"\"\"\n# end\"\"\"\n[profiles.q.roles]\n\n[c]\n",
			"[a]\nb = \"\"\"\n# end\"\"\"\n\n[c]\n",
		},
		{
			"below a comment after such a string",
			"[a]\nb = '''\n# x\n# end'''\n# q\n[profiles.q.roles]\n",
			"[a]\nb = '''\n# x\n# end'''\n",
		},
		{
			"after such a string in an inline table",
			"a = { b = \"\"\"\n# end\"\"\" }\r\n# q\r\n[profiles.q.roles]\r\n",
			"a = { b = \"\"\"\n# end\"\"\" }\r\n",
		},
		{
			"below the file's first comment with a byte order mark",
			"\ufeff# File.\n# More.\n[profiles.q.roles]\n\n[a]\n",
			"\ufeff# File.\n# More.\n\n[a]\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) { checkUnset(t, tt.text, "profiles.q", tt.want) })
	}
}

// The callers decode the text first, so what these return doesn't matter.
func TestEditsOfBrokenTOML(t *testing.T) {
	const text = "\ufeff# x\n[a]\nb = { c = 1, 'd' = { e = [\"\\\"\", {f = 1}], g.h = '''\n''' }, # y\n  i = 2,\n}\r\n[[j]]\n[a.\"k\"] # z\nl = \"\"\"\n\"\"\"\"\n"
	edit := func(text string) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%q: %v", text, r)
			}
		}()
		for _, key := range []string{"a.b", "a.b.c", "a.b.i", "a.b.d.e", "a.b.d.g.h", "a.b.d.g.x", "a.b.x.y", "a.k", "a.k.l", "j.x"} {
			path := splitKey(t, key)
			_, _ = setKey(text, path, "1")
			_, _, _ = unsetKey(text, path, false)
		}
	}
	edit(text)
	for i := range text {
		edit(text[:i])
		edit(text[i:])
		edit(text[:i] + text[i+1:])
		for _, c := range "{}[],=#\"'\\\n .x" {
			edit(text[:i] + string(c) + text[i:])
			edit(text[:i] + string(c) + text[i+1:])
		}
	}
}

func TestInsertAfter(t *testing.T) {
	for _, tt := range []struct {
		name, text, after string
		lines             []string
		want              string
	}{
		{"line", "[a]\nb = 1 # b\n\n[c]\n", "a.b", []string{"d = 2"}, "[a]\nb = 1 # b\nd = 2\n\n[c]\n"},
		{"below a header", "[a]\n[c]\n", "a", []string{"d = 2"}, "[a]\nd = 2\n[c]\n"},
		{"after a long value", "[a]\nb = [\n]\n# x\n", "a.b", []string{"d = 2"}, "[a]\nb = [\n]\nd = 2\n# x\n"},
		{"block", "[a]\nb = 1\n\n[c]\n", "a.b", []string{"", "[a.d]", "e = 1"}, "[a]\nb = 1\n\n[a.d]\ne = 1\n\n[c]\n"},
		{"no final newline", "[a]\nb = 1", "a.b", []string{"d = 2"}, "[a]\nb = 1\nd = 2\n"},
		{"CRLF", "[a]\r\nb = 1\r\n", "a.b", []string{"", "[c]"}, "[a]\r\nb = 1\r\n\r\n[c]\r\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stmts, err := scanTOML(tt.text)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(stmts, func(s statement) bool { return KeyPath(s.path...) == tt.after })
			if got := insertAfter(tt.text, stmts[i], tt.lines...); got != tt.want {
				t.Errorf("got\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}
