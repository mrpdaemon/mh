package fsx

import (
	"io"
	"os"
	"regexp"
	"strings"
)

// maxTail bounds how much of a file TailFile reads.
const maxTail = 256 << 10

// CSI and OSC sequences, then any other two-byte escape.
var ansi = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-_]`)

// TailFile returns the last n lines of the log at path as LastLines does, or
// nil if it can't be read.
func TailFile(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > maxTail {
		if _, err := f.Seek(-maxTail, io.SeekEnd); err != nil {
			return nil
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, 2*maxTail))
	if err != nil {
		return nil
	}
	return LastLines(string(b), n)
}

// LastLines returns the last n lines of text without ANSI codes, and without
// the empty lines at its end.
func LastLines(text string, n int) []string {
	text = strings.TrimRight(ansi.ReplaceAllString(text, ""), " \r\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	lines = lines[max(0, len(lines)-n):]
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \r")
	}
	return lines
}
