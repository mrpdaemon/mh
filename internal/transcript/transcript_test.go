package transcript

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var t0 = time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

func TestRender(t *testing.T) {
	day := time.Date(2026, 12, 20, 18, 0, 0, 0, time.Local)
	entries := []Entry{
		{Time: day, Kind: KindPrompt, Text: "/mh:new-task ABC-12"},
		{Time: day.Add(time.Minute), Kind: KindDispatch, Description: "Build step 1", Text: "First run"},
		{Time: day.Add(7 * time.Hour), Kind: KindMessage, To: "builder", Text: "go on"},
		{Time: day.Add(8 * time.Hour), Kind: KindAgentRun, Status: "exit 0", Text: "mh agent run reviewer"},
		{Time: day.Add(9 * time.Hour), Kind: KindMarker, Text: "context compacted"},
		{Time: day.Add(10 * time.Hour), Kind: KindAssistant, Text: "a\nb"},
		{Time: day.Add(11 * time.Hour), Kind: KindMessage, From: "mh", Text: "go on"},
	}
	want := `[18:00:00] user
/mh:new-task ABC-12

[18:01:00] subagent: Build step 1
First run

[2026-12-21 01:00:00] message to builder
go on

[02:00:00] agent run (exit 0)
mh agent run reviewer

[03:00:00] context compacted

[04:00:00] assistant
a
b

[05:00:00] message from mh
go on
`
	if got := Render(entries, day); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestTail(t *testing.T) {
	var entries []Entry
	for i := range 6 {
		entries = append(entries, Entry{Time: t0.Add(time.Duration(i) * 9 * time.Hour), Kind: KindAssistant, Text: fmt.Sprintf("entry %d é", i)})
	}
	for n := 1; n <= len(entries); n++ {
		size := len(Render(entries[len(entries)-n:], t0))
		if kept, omitted := Tail(entries, t0, size); len(kept) != n || omitted != len(entries)-n {
			t.Errorf("exact fit of %d: kept %d, omitted %d", n, len(kept), omitted)
		}
		if n == 1 {
			continue
		}
		if kept, omitted := Tail(entries, t0, size-1); len(kept) != n-1 || omitted != len(entries)-n+1 {
			t.Errorf("one byte less than %d: kept %d, omitted %d", n, len(kept), omitted)
		}
	}

	newest := entries[5:]
	newest[0].Text = strings.Repeat("aé€😀", 50)
	full := len(Render(newest, t0))
	overhead := full - len(newest[0].Text)
	for maxBytes := overhead + len("…"); maxBytes < full; maxBytes++ {
		kept, omitted := Tail(entries, t0, maxBytes)
		got := Render(kept, t0)
		rest, marked := strings.CutPrefix(kept[0].Text, "…")
		if len(kept) != 1 || omitted != 5 || !marked || !utf8.ValidString(got) || !strings.HasSuffix(newest[0].Text, rest) ||
			len(got) > maxBytes || len(got) < maxBytes-3 {
			t.Fatalf("oversized newest entry at %d bytes: %d bytes, omitted %d, %q", maxBytes, len(got), omitted, kept[0].Text)
		}
	}
	if kept, _ := Tail(entries, t0, 1); len(kept) != 1 || kept[0].Text != "…" {
		t.Errorf("no room for any text: %+v", kept)
	}
	if kept, omitted := Tail(nil, t0, 1); len(kept) != 0 || omitted != 0 {
		t.Errorf("no entries: %+v, %d", kept, omitted)
	}
}
