package doctor

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
)

// minimum is the oldest version of a program that mh works with, the version
// an adapter was tested with, or both.
type minimum struct {
	command     string
	name        string // as the README has it
	version     string // the oldest that mh works with; "" if any will do
	coordinator string // the oldest that can run the coordinator; "" if that's version
	tested      string // the version an adapter was tested with; "" if none
	flag        string // prints the version
	hooksBuild  string // the dev build that its hooks were tested with; "" if none
}

// minimums is the list in the README's Requirements.
var minimums = []minimum{
	{command: "git", name: "git", version: "2.38", flag: "--version"},
	{command: "tmux", name: "tmux", version: "3.0", flag: "-V"},
	{command: "claude", name: "Claude Code", version: "2.1.357", flag: "--version"},
	{command: "agy", name: "agy", version: "1.6.2", flag: "--version"},
	{command: "fx", name: "fx", tested: "0.0.21", flag: "--version", hooksBuild: "0.0.21-3653e26"},
	{command: "gh", name: "gh", version: "2.103", flag: "--version"},
	{command: "pi", name: "pi", version: "1.1.0", coordinator: "1.8.0", tested: "1.12.0", flag: "--version"},
}

// minimumFor returns the entry of a command, or nil.
func minimumFor(command string) *minimum {
	for i := range minimums {
		if minimums[i].command == command {
			return &minimums[i]
		}
	}
	return nil
}

var versionNumber = regexp.MustCompile(`\d+\.\d+(\.\d+)?`)

// findVersion returns the first N.N or N.N.N in s, or "".
func findVersion(s string) string { return versionNumber.FindString(s) }

// compareVersions compares two results of findVersion. A missing third number is 0.
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(as), len(bs)) {
		if c := cmp.Compare(part(as, i), part(bs, i)); c != 0 {
			return c
		}
	}
	return 0
}

func part(parts []string, i int) uint64 {
	if i >= len(parts) {
		return 0
	}
	n, _ := strconv.ParseUint(parts[i], 10, 64) // all digits; if too large, the maximum
	return n
}
