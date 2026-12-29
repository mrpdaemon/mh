package table

import (
	"io"
	"strings"
	"testing"
)

func TestTruncate(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},      // already fits
		{"short", 5, "short"},       // exactly fits
		{"shorter", 5, "shor…"},     // cut with the mark
		{"abcdefgh", 1, "…"},        // one column leaves room for the mark only
		{"één", 2, "é…"},            // rune-based, not byte-based
		{"één", 3, "één"},           // exactly fits in runes, not bytes
		{"anything", 0, "anything"}, // n < 1 changes nothing
		{"anything", -3, "anything"},
		{"", 5, ""},
	} {
		if got := Truncate(c.s, c.n); got != c.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

func TestPrint(t *testing.T) {
	const whole = "A    LAST\none  a long cell\n"
	for width, want := range map[int]string{
		0:  whole,
		16: whole,
		10: "A    LAST\none  a lo…\n",
		7:  "A    L…\none  a…\n",
		5:  whole, // no room for the last column
	} {
		var b strings.Builder
		if err := Print(&b, []string{"A", "LAST"}, [][]string{{"one", "a long cell"}}, width); err != nil {
			t.Fatal(err)
		}
		if b.String() != want {
			t.Errorf("width %d: got\n%s\nwant\n%s", width, b.String(), want)
		}
	}
}

// The caller can print the same header and rows again, at another width.
func TestPrintKeepsItsInput(t *testing.T) {
	header, rows := []string{"A", "LAST"}, [][]string{{"one", "a long cell"}}
	if err := Print(io.Discard, header, rows, 7); err != nil {
		t.Fatal(err)
	}
	if header[1] != "LAST" || rows[0][1] != "a long cell" {
		t.Errorf("changed to %q and %q", header, rows)
	}
}

func TestPrintEmptyHeader(t *testing.T) {
	var b strings.Builder
	if err := Print(&b, nil, nil, 80); err != nil || b.String() != "\n" {
		t.Errorf("got %q, %v", b.String(), err)
	}
}

func TestPrintable(t *testing.T) {
	if got := Printable("a\tb\nc\x1b[1m é"); got != "a b c [1m é" {
		t.Errorf("got %q", got)
	}
}
