package harness

import (
	"strings"
	"unicode"
)

// InitialPrompt is command followed by the source. Control characters in
// source become spaces, since the runner may type the prompt into a shell.
func InitialPrompt(command, source string) string {
	source = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, source)
	if source = strings.TrimSpace(source); source != "" {
		return command + " " + source
	}
	return command
}
