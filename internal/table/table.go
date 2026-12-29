// Package table prints the tables that mh's commands and mh init share.
package table

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"
	"unicode/utf8"
)

// Print prints a table, with its last column shortened to fit width. A width of 0
// means unknown.
func Print(out io.Writer, header []string, rows [][]string, width int) error {
	available := lastColumnWidth(header, rows, width)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	line := func(cells []string) {
		if last := len(cells) - 1; last >= 0 {
			cells = append(slices.Clone(cells[:last]), Truncate(cells[last], available))
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	line(header)
	for _, row := range rows {
		line(row)
	}
	return tw.Flush()
}

// lastColumnWidth returns what is left of width for the last column once the
// fixed columns have taken their share. A fixed column is as wide as its widest
// cell, the header included, plus the tabwriter's padding of 2; the last column of
// a line is not padded. It returns 0, for no limit, when the width is unknown or
// too narrow to leave one column of room; the line then wraps.
func lastColumnWidth(header []string, rows [][]string, width int) int {
	if width <= 0 || len(header) == 0 {
		return 0
	}
	fixed := 0
	for i := range header[:len(header)-1] {
		w := utf8.RuneCountInString(header[i])
		for _, row := range rows {
			w = max(w, utf8.RuneCountInString(row[i]))
		}
		fixed += w + 2
	}
	return max(width-fixed, 0)
}

// Truncate shortens s to at most n runes, marking the cut with "…". It returns s
// unchanged when it already fits or n < 1. Rune-based, like tabwriter's cell
// measurement; wide characters such as CJK count as one.
func Truncate(s string, n int) string {
	r := []rune(s)
	if n < 1 || len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// Printable replaces control characters, which would break the table, with spaces.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// OrDash returns s, or "-" for an empty one.
func OrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
