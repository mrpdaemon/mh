package transcript

import "testing"

func TestAgentRunLines(t *testing.T) {
	for command, want := range map[string]string{
		"mh agent run reviewer":                                    "mh agent run reviewer",
		"cd /x\n  mh agent run reviewer --resume\necho done":       "mh agent run reviewer --resume",
		"cd /x && mh agent run reviewer; echo $?":                  "cd /x && mh agent run reviewer; echo $?",
		"out=$(mh agent run reviewer)":                             "out=$(mh agent run reviewer)",
		`MH_DEBUG=1 A="b c" nice -n10 ./bin/mh agent run reviewer`: `MH_DEBUG=1 A="b c" nice -n10 ./bin/mh agent run reviewer`,
		`nice -n 10 "$HOME/bin/mh" agent run reviewer`:             `nice -n 10 "$HOME/bin/mh" agent run reviewer`,
		"nice mh agent run reviewer":                               "nice mh agent run reviewer",
		"nice \\\n  mh agent run reviewer \\\n  --brief b":         "nice    mh agent run reviewer    --brief b",
		"mh agent run reviewer --out a &\nmh agent run explorer &": "mh agent run reviewer --out a &\nmh agent run explorer &",
		"grep -rn 'mh agent run' docs":                             "",
		"echo mh agent run reviewer":                               "",
		"git log --grep 'the mh agent run reviewer'":               "",
		"mh agent running":                                         "",
		"mh agent runs; mh task list":                              "",
		"xmh agent run reviewer":                                   "",
		"mh task list | grep x":                                    "",
		"\x1b]0;;mh agent run \x07":                                "",
		"\x1b[1mmh agent run reviewer\x1b[0m\r\n":                  "mh agent run reviewer",
	} {
		if got := AgentRunLines(command); got != want {
			t.Errorf("AgentRunLines(%q) = %q, want %q", command, got, want)
		}
	}
}

// Text that a command only writes or passes on runs nothing. In these, `mh agent run fake` never runs.
func TestAgentRunLinesInText(t *testing.T) {
	const fake, real = "mh agent run fake\n", "mh agent run reviewer"
	for name, tc := range map[string]struct{ command, want string }{
		"heredoc":                     {"cat > notes.md <<E\n" + fake + "E", ""},
		"single-quoted end":           {"cat > notes.md <<'E'\nit's\n" + fake + "E\n" + real, real},
		"double-quoted end":           {"cat <<\"END OF IT\"\n" + fake + "END OF IT\n" + real, real},
		"escaped end":                 {"cat <<\\E\n" + fake + "E\n" + real, real},
		"space before the end word":   {"cat << 'E' > notes.md\n" + fake + "E\n" + real, real},
		"tab-indented end":            {"cat <<-E\n\t" + fake + "\t\tE\n" + real, real},
		"tab-indented, but not <<-":   {"cat <<E\n\tE\n" + fake + "E\n" + real, real},
		"end word inside a line":      {"cat <<E\nE x\n E\n" + fake + "E\n" + real, real},
		"two on a line":               {"diff <(cat <<A) <(cat <<-'B')\n" + fake + "B\n" + fake + "A\n" + fake + "\tB\n" + real, real},
		"one after another":           {"cat <<A\n" + fake + "A\ncat <<B\n" + fake + "B\n" + real, real},
		"never ends":                  {"cat <<E\n" + fake + "E2\n" + fake, ""},
		"never ends, after a run":     {real + " <<E\n" + fake, real + " <<E"},
		"run on the opening line":     {"cat <<E | " + real + "\n" + fake + "E", "cat <<E | " + real},
		"body ends in a backslash":    {"cat <<'E'\n" + fake + "a \\\nE\n" + real, real},
		"in a quoted substitution":    {"git commit -m \"$(cat <<'E'\nDon't \"\n" + fake + "E\n)\" && " + real, ")\" && " + real},
		"here-string":                 {"cat <<<E\n" + real, real},
		"here-string without a space": {"cat <<<'E'; " + real + "\n", "cat <<<'E'; " + real},
		"shift":                       {"echo $((1 << (2<<n))) $((1<<n))\n" + real, real},
		"shift in (( ))":              {"((n = 1<<n))\n" + real, real},
		"double-quoted lines":         {"git commit -m \"Title\n\n" + fake + "\\\"" + "\n" + fake + "it's\"\n" + real, real},
		"single-quoted lines":         {"python3 -c '\nx = 1 << n\n" + fake + "\"\\'\n" + real, real},
		"$'…' lines":                  {"printf $'it\\'s\n" + fake + "'\n" + real, real},
		"quoted separators":           {"grep -E 'a|mh agent run fake' x; grep \"(mh agent run fake)\" x", ""},
		"quoted substitution":         {"out=\"$(" + real + ")\"", "out=\"$(" + real + ")\""},
		"quotes in a substitution":    {"echo \"$(echo \"a\n" + fake + "\")\n" + fake + "\"\n" + real, real},
		"unclosed quote":              {real + "\necho 'a\n" + fake, real},
		"comment":                     {"# don't; mh agent run fake\n" + real + " # it's\n" + real, real + " # it's\n" + real},
		"not a comment":               {"echo ${#a} a#'\n" + fake + "'\n" + real, real},
		"escaped quote":               {"echo it\\'s\n" + real, real},
		"twice on a line":             {real + "; " + real, real + "; " + real},
		"unterminated escape":         {"echo \x1b]0;\n" + real + "\necho \a", real},
		"blank lines before":          {"echo a;\n\n" + real, real},
	} {
		if got := AgentRunLines(tc.command); got != tc.want {
			t.Errorf("%s: AgentRunLines(%q) = %q, want %q", name, tc.command, got, tc.want)
		}
	}
}
