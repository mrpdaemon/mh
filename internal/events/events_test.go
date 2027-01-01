package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func taskDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, metaDir), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func logPath(dir string) string { return filepath.Join(dir, metaDir, FileName) }

func mustNew(t *testing.T, typ string, data any) Event {
	t.Helper()
	ev, err := New("fix-foo", typ, data)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func mustAppend(t *testing.T, dir string, evs ...Event) {
	t.Helper()
	if err := Append(dir, evs...); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, dir string, after int64) *Log {
	t.Helper()
	l, err := Read(dir, after)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func seqs(evs []Event) []int64 {
	var s []int64
	for _, ev := range evs {
		s = append(s, ev.Seq)
	}
	return s
}

func writeRaw(t *testing.T, dir, s string) {
	t.Helper()
	f, err := os.OpenFile(logPath(dir), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestEnvelopeRoundTrip(t *testing.T) {
	dir := taskDir(t)
	ev := mustNew(t, WorktreeAdded, WorktreeAddedData{Dir: "mh", Repo: "mh", Branch: "fix-foo", Base: "origin/main", BaseSHA: "abc", Outcome: OutcomeReady})
	ev.Session = "s-1"
	ev.TS = Time{time.Date(2026, 12, 20, 19, 4, 5, 123456789, time.FixedZone("x", 3600))}
	mustAppend(t, dir, ev)

	b, err := os.ReadFile(logPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"v":1,"seq":1,"ts":"2026-12-20T18:04:05.123Z","type":"worktree.added","task":"fix-foo","session":"s-1",` +
		`"data":{"dir":"mh","repo":"mh","branch":"fix-foo","base":"origin/main","base_sha":"abc","outcome":"ready"}}` + "\n"
	if string(b) != want {
		t.Errorf("stored\n%s\nwant\n%s", b, want)
	}

	l := mustRead(t, dir, 0)
	if len(l.Events) != 1 || l.Malformed != 0 {
		t.Fatalf("read %+v", l)
	}
	got := l.Events[0]
	if !got.TS.Equal(ev.TS.Truncate(time.Millisecond)) || got.TS.Location() != time.UTC {
		t.Errorf("ts %v", got.TS)
	}
	if got.V != 1 || got.Seq != 1 || got.Type != WorktreeAdded || got.Task != "fix-foo" || got.Session != "s-1" {
		t.Errorf("envelope %+v", got)
	}
	var d WorktreeAddedData
	if err := json.Unmarshal(got.Data, &d); err != nil || d.BaseSHA != "abc" || d.Outcome != OutcomeReady {
		t.Errorf("data %+v, %v", d, err)
	}
}

func TestNewData(t *testing.T) {
	for _, tc := range []struct {
		data any
		want string
	}{
		{nil, `{}`},
		{(*ArchivedData)(nil), `{}`},
		{struct{}{}, `{}`},
		{TaskCreatedData{Source: "a <b> & c"}, `{"source":"a <b> & c","issues":[],"playbook":""}`},
		{TaskCreatedData{Type: "development", Playbook: "coordinated"}, `{"type":"development","source":"","issues":[],"playbook":"coordinated"}`},
		{TaskCreatedData{Tracker: "github"}, `{"source":"","issues":[],"playbook":"","tracker":"github"}`},
		{TrackerChangedData{To: "github"}, `{"from":"","to":"github"}`},
		{IssuesAddedData{}, `{"ids":[]}`},
		{&IssuesAddedData{IDs: []string{"ABC-1"}}, `{"ids":["ABC-1"]}`},
		{WorktreeAddedData{Dir: "mh", Repo: "mh", Branch: "b", Outcome: OutcomeAdopted}, `{"dir":"mh","repo":"mh","branch":"b","outcome":"adopted"}`},
		{WorktreeAddedData{Dir: "mh-pr-12", Repo: "mh", PR: 12, Head: "4f2c", Outcome: OutcomeReady}, `{"dir":"mh-pr-12","repo":"mh","branch":"","pr":12,"head":"4f2c","outcome":"ready"}`},
		{WorktreeRemovedData{Dir: "mh-x", Repo: "mh", Branch: "b-x"}, `{"dir":"mh-x","repo":"mh","branch":"b-x","branches":[],"forced":false}`},
		{WorktreeRemovedData{Dir: "mh-x", Repo: "mh", Branch: "b-x", Branches: []DeletedBranch{{Name: "b-x", SHA: "3f2a"}}, DetachedHead: "4f2c", Autostash: "5f2c", Forced: true},
			`{"dir":"mh-x","repo":"mh","branch":"b-x","branches":[{"name":"b-x","sha":"3f2a"}],"detached_head":"4f2c","autostash":"5f2c","forced":true}`},
		{BranchAddedData{Repo: "mh", Dir: "mh", Branch: "b-x", Base: "b", BaseSHA: "3f2a"}, `{"repo":"mh","dir":"mh","branch":"b-x","base":"b","base_sha":"3f2a"}`},
		{BranchMovedData{Repo: "mh", Branch: "b-x", From: "3f2a", To: "4f2c", Number: 7}, `{"repo":"mh","branch":"b-x","from":"3f2a","to":"4f2c","number":7}`},
		{RunStartedData{Role: "builder", RunAs: "process", Worktree: "app", Step: 2, PID: 7},
			`{"role":"builder","run_as":"process","harness":"","model":"","brief":"","out":"","resume":false,"worktree":"app","step":2,"pid":7}`},
		{RunStartedData{Role: "explorer", RunAs: "process"},
			`{"role":"explorer","run_as":"process","harness":"","model":"","brief":"","out":"","resume":false,"pid":0}`},
		{RunFinishedData{Out: "o", DurationS: 3}, `{"out":"o","session":"","duration_s":3}`},
		{RunFinishedData{Out: "o", Commits: new(int)}, `{"out":"o","session":"","duration_s":0,"commits":0}`},
		{RunFinishedData{Findings: &Findings{1, 2, 3}, Usage: json.RawMessage(`{"input_tokens":5}`)},
			`{"out":"","session":"","duration_s":0,"findings":{"high":1,"medium":2,"low":3},"usage":{"input_tokens":5}}`},
		{RunFailedData{Harness: "agy", Model: "m", Out: "o", Reason: "r"}, `{"harness":"agy","model":"m","out":"o","reason":"r","session":""}`},
		{RunFailedData{Limit: &Limit{}}, `{"harness":"","model":"","out":"","reason":"","session":"","limit":{}}`},
		{RunFailedData{Limit: &Limit{Reset: time.Date(2026, 1, 15, 23, 9, 46, 0, time.UTC)}},
			`{"harness":"","model":"","out":"","reason":"","session":"","limit":{"reset":"2026-01-15T23:09:46Z"}}`},
		{LandedData{Repo: "api", Worktree: "api-x", Branch: "b", DefaultBranch: "main", SHA: "3f2a", Approved: "3f2a"},
			`{"repo":"api","worktree":"api-x","branch":"b","default_branch":"main","before":"","sha":"3f2a","commits":0,"approved":"3f2a","reviewed":""}`},
		{SessionStartedData{Harness: "claude-code", Role: "coordinator", Source: "startup", Transcript: "/t", PID: 7, Pane: "%1"},
			`{"harness":"claude-code","role":"coordinator","source":"startup","transcript":"/t","pid":7,"pane":"%1"}`},
		{SessionEndedData{Reason: "gone"}, `{"reason":"gone"}`},
		{PermissionRequestedData{Message: "May I?"}, `{"message":"May I?"}`},
		{PermissionRequestedData{Message: "m", Tool: "Bash", AgentType: "builder"}, `{"message":"m","tool":"Bash","agent_type":"builder"}`},
		{DocsEditedData{}, `{"files":[]}`},
		{DocsEditedData{Files: []string{"task.md", "design.md"}}, `{"files":["task.md","design.md"]}`},
		{FrontmatterInvalidData{}, `{"errors":[]}`},
		{FrontmatterInvalidData{Errors: []string{"line 2: `x` & y"}}, "{\"errors\":[\"line 2: `x` & y\"]}"},
		{PRChangedData{Repo: "app", Branch: "b", Number: 12, URL: "u"}, `{"repo":"app","branch":"b","number":12,"url":"u","changes":[],"reviews":[]}`},
		{PRChangedData{Changes: []PRChange{{Field: "state", To: "open"}}}, `{"repo":"","branch":"","number":0,"url":"","changes":[{"field":"state","from":"","to":"open"}],"reviews":[]}`},
		{PRChangedData{Reviews: []PRReview{{Kind: "review", URL: "r", Author: "octocat", State: "commented", Commit: "3f2a", Comments: 3, At: time.Date(2026, 1, 15, 23, 9, 46, 0, time.UTC)}}},
			`{"repo":"","branch":"","number":0,"url":"","changes":[],"reviews":[{"kind":"review","url":"r","author":"octocat","own":false,"state":"commented","commit":"3f2a","comments":3,"at":"2026-01-15T23:09:46Z"}]}`},
		{ArchivedData{OriginalPath: "/t/a", Dest: "/t/b"}, `{"original_path":"/t/a","dest":"/t/b"}`},
		{ArchivedData{OriginalPath: "/t/a", Dest: "/t/b", AbsorbedBy: "big-one"}, `{"original_path":"/t/a","dest":"/t/b","absorbed_by":"big-one"}`},
		{PhaseChangedData{To: "design"}, `{"from":"","to":"design"}`},
		{ApprovalRecordedData{Date: "2026-01-15"}, `{"date":"2026-01-15"}`},
		{StepChangedData{ID: 2, Worktree: "mh", From: "todo"}, `{"id":2,"worktree":"mh","from":"todo","to":""}`},
		{WaitingSetData{Kind: "decision", Summary: "a & b"}, `{"kind":"decision","summary":"a & b"}`},
	} {
		ev, err := New("t", TaskCreated, tc.data)
		if err != nil || string(ev.Data) != tc.want {
			t.Errorf("New(%#v) data %s, %v; want %s", tc.data, ev.Data, err, tc.want)
		}
	}
	for _, bad := range []any{"text", []int{1}, 3, func() {}} {
		if _, err := New("t", TurnEnded, bad); err == nil {
			t.Errorf("New(%T) succeeded", bad)
		}
	}
}

func TestAppendSeq(t *testing.T) {
	dir := taskDir(t)
	if _, err := os.Stat(logPath(dir)); err == nil {
		t.Fatal("log exists before the first append")
	}
	mustAppend(t, dir, mustNew(t, TaskCreated, nil))
	evs := []Event{mustNew(t, IssuesAdded, IssuesAddedData{IDs: []string{"ABC-1"}}), mustNew(t, TurnEnded, nil), mustNew(t, Archived, nil)}
	mustAppend(t, dir, evs...)
	if evs[0].Seq != 0 || evs[0].V != 0 || !evs[0].TS.IsZero() {
		t.Errorf("Append modified its argument: %+v", evs[0])
	}
	mustAppend(t, dir)
	mustAppend(t, dir, Event{Type: TurnEnded, Task: "fix-foo"})

	l := mustRead(t, dir, 0)
	if got := seqs(l.Events); !slices.Equal(got, []int64{1, 2, 3, 4, 5}) || l.Malformed != 0 {
		t.Fatalf("seqs %v, malformed %d", got, l.Malformed)
	}
	if !l.Events[1].TS.Equal(l.Events[3].TS.Time) {
		t.Error("one Append's events got different timestamps")
	}
	if string(l.Events[4].Data) != "{}" {
		t.Errorf("empty data stored as %s", l.Events[4].Data)
	}
	if err := Append(dir, Event{Task: "fix-foo"}); err == nil {
		t.Error("an event without a type was appended")
	}
	if err := Append(dir, mustNew(t, TurnEnded, nil), Event{Type: TurnEnded, Data: json.RawMessage(`[1]`)}); err == nil {
		t.Error("non-object data was appended")
	}
	if got := seqs(mustRead(t, dir, 0).Events); len(got) != 5 {
		t.Errorf("a failed Append wrote events: %v", got)
	}
}

func TestConcurrentAppend(t *testing.T) {
	dir := taskDir(t)
	const workers, each = 16, 50
	var wg sync.WaitGroup
	errs := make(chan error, workers*each)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				ev, err := New("fix-foo", IssuesAdded, IssuesAddedData{IDs: []string{fmt.Sprintf("W%d-%d", w, i)}})
				if err == nil {
					err = Append(dir, ev)
				}
				if err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	l := mustRead(t, dir, 0)
	if l.Malformed != 0 || len(l.Events) != workers*each {
		t.Fatalf("%d events, %d malformed", len(l.Events), l.Malformed)
	}
	got := seqs(l.Events)
	slices.Sort(got)
	for i, s := range got {
		if s != int64(i+1) {
			t.Fatalf("seqs aren't 1..%d: position %d holds %d", workers*each, i, s)
		}
	}
}

func TestTornLine(t *testing.T) {
	dir := taskDir(t)
	mustAppend(t, dir, mustNew(t, TaskCreated, nil), mustNew(t, TurnEnded, nil))
	writeRaw(t, dir, `{"v":1,"seq":3,"ts":"2026-12-20T18:0`)

	l := mustRead(t, dir, 0)
	if !slices.Equal(seqs(l.Events), []int64{1, 2}) || l.Malformed != 1 {
		t.Fatalf("seqs %v, malformed %d", seqs(l.Events), l.Malformed)
	}
	if tl, err := Tail(dir, 1); err != nil || !slices.Equal(seqs(tl.Events), []int64{2}) || tl.Malformed != 1 {
		t.Fatalf("tail %+v, %v", tl, err)
	}

	mustAppend(t, dir, mustNew(t, Archived, nil))
	b, _ := os.ReadFile(logPath(dir))
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[2], `{"v":1,"seq":3,"ts":"2026-12-20T18:0`) || !strings.HasPrefix(lines[3], `{"v":1,"seq":3,`) {
		t.Fatalf("log after append:\n%s", b)
	}
	l = mustRead(t, dir, 0)
	if !slices.Equal(seqs(l.Events), []int64{1, 2, 3}) || l.Malformed != 1 {
		t.Errorf("seqs %v, malformed %d", seqs(l.Events), l.Malformed)
	}
}

func TestCompleteLastLineWithoutNewline(t *testing.T) {
	dir := taskDir(t)
	writeRaw(t, dir, `{"v":1,"seq":7,"ts":"2026-12-20T18:04:05.000Z","type":"turn.ended","task":"t","data":{}}`)
	mustAppend(t, dir, mustNew(t, TurnEnded, nil))
	l := mustRead(t, dir, 0)
	if !slices.Equal(seqs(l.Events), []int64{7, 8}) || l.Malformed != 0 {
		t.Errorf("seqs %v, malformed %d", seqs(l.Events), l.Malformed)
	}
}

func TestSeqRecoveryAcrossChunks(t *testing.T) {
	dir := taskDir(t)
	pad := strings.Repeat("x", 1000)
	for range 40 {
		mustAppend(t, dir, mustNew(t, PermissionRequested, map[string]string{"message": pad}))
	}
	// Malformed lines longer than a read-back chunk, then a torn one.
	writeRaw(t, dir, strings.Repeat("y", readChunk+100)+"\n"+"not json\n"+strings.Repeat("z", readChunk*2)+"\n{\"v\":1,")
	mustAppend(t, dir, mustNew(t, TurnEnded, nil))

	l := mustRead(t, dir, 39)
	if !slices.Equal(seqs(l.Events), []int64{40, 41}) || l.Malformed != 4 {
		t.Errorf("seqs %v, malformed %d", seqs(l.Events), l.Malformed)
	}
	tl, err := Tail(dir, 3)
	if err != nil || !slices.Equal(seqs(tl.Events), []int64{39, 40, 41}) || tl.Malformed != 4 {
		t.Errorf("tail seqs %v, malformed %d, %v", seqs(tl.Events), tl.Malformed, err)
	}
}

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly", 7, "exactly"},
		{"abcdefghij", 6, "abc…"},
		{"aé€b", 5, "a…"}, // cutting at 2 would split é
		{"aé€b", 6, "aé…"},
		{"abcdef", 3, "…"},
		{"abcdef", 2, "ab"},
		{"€€", 2, ""},
		{"abc", 0, ""},
		{"abc", -1, ""},
	} {
		got := Truncate(tc.s, tc.n)
		if got != tc.want || len(got) > max(tc.n, 0) {
			t.Errorf("Truncate(%q, %d) = %q, want %q", tc.s, tc.n, got, tc.want)
		}
	}
}

func TestLineCap(t *testing.T) {
	dir := taskDir(t)
	long := strings.Repeat("é", MaxLine)
	mustAppend(t, dir,
		mustNew(t, RunFailed, RunFailedData{Out: "notes/r.md", Reason: Truncate(long, 1024)}),
		mustNew(t, PermissionRequested, map[string]string{"message": long}),
	)
	b, _ := os.ReadFile(logPath(dir))
	for i, line := range strings.SplitAfter(string(b), "\n")[:2] {
		if len(line) > MaxLine {
			t.Errorf("line %d is %d bytes", i+1, len(line))
		}
	}
	l := mustRead(t, dir, 0)
	if len(l.Events) != 2 {
		t.Fatalf("read %+v", l)
	}
	var failed RunFailedData
	if err := json.Unmarshal(l.Events[0].Data, &failed); err != nil || !strings.HasSuffix(failed.Reason, "é…") || len(failed.Reason) > 1024 {
		t.Errorf("reason %q, %v", failed.Reason, err)
	}
	if got := l.Events[1]; string(got.Data) != `{"truncated":true}` || got.Type != PermissionRequested || got.Seq != 2 {
		t.Errorf("oversized event stored as %+v", got)
	}

	huge := mustNew(t, TurnEnded, nil)
	huge.Session = strings.Repeat("s", MaxLine)
	if err := Append(dir, huge); err == nil {
		t.Error("an event over the cap without its data was appended")
	}
	if l := mustRead(t, dir, 0); len(l.Events) != 2 {
		t.Errorf("%d events after a refused append", len(l.Events))
	}
}

func TestFits(t *testing.T) {
	message := func(n int) Event {
		return mustNew(t, PermissionRequested, map[string]string{"message": strings.Repeat("x", n)})
	}
	n := 0
	for Fits(message(n + 1)) {
		n++
	}
	dir := taskDir(t)
	writeRaw(t, dir, `{"v":1,"seq":9223372036854775805,"ts":"2026-12-20T18:04:05.123Z","type":"turn.ended","task":"t","data":{}}`+"\n")
	mustAppend(t, dir, message(n), message(n+1))
	l := mustRead(t, dir, 0)
	if len(l.Events) != 3 || len(l.Events[1].Data) != n+len(`{"message":""}`) || string(l.Events[2].Data) != `{"truncated":true}` {
		t.Errorf("with %d bytes that fit: %+v", n, l.Events)
	}
}

func TestMissingMeta(t *testing.T) {
	dir := t.TempDir()
	if err := Append(dir, mustNew(t, TurnEnded, nil)); !errors.Is(err, errNoMeta) {
		t.Errorf("Append without .mh: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("Append created %v", entries)
	}
	if err := os.WriteFile(filepath.Join(dir, metaDir), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Append(dir, mustNew(t, TurnEnded, nil)); !errors.Is(err, errNoMeta) {
		t.Errorf("Append with .mh as a file: %v", err)
	}
	// Any other stat error is returned as is.
	err := Append(filepath.Join(dir, metaDir), mustNew(t, TurnEnded, nil))
	if !errors.Is(err, syscall.ENOTDIR) || errors.Is(err, errNoMeta) {
		t.Errorf("Append under a file: %v", err)
	}

	empty := taskDir(t)
	for name, read := range map[string]func() (*Log, error){
		"Read": func() (*Log, error) { return Read(empty, 0) },
		"Tail": func() (*Log, error) { return Tail(empty, 5) },
	} {
		if l, err := read(); err != nil || len(l.Events) != 0 || l.Malformed != 0 {
			t.Errorf("%s of a missing log: %+v, %v", name, l, err)
		}
	}
}

func TestReadAndTail(t *testing.T) {
	dir := taskDir(t)
	for range 5 {
		mustAppend(t, dir, mustNew(t, TurnEnded, nil))
	}
	writeRaw(t, dir, "\n   \n"+`{"v":1,"seq":0,"type":"turn.ended"}`+"\n")
	writeRaw(t, dir, `{"v":1,"seq":6,"ts":"2026-12-20T18:04:05.000Z","type":"made.up","task":"t","extra":1,"data":{"state":"open","new":{"a":[1,2]}}}`+"\n")

	l := mustRead(t, dir, 3)
	if !slices.Equal(seqs(l.Events), []int64{4, 5, 6}) || l.Malformed != 1 {
		t.Fatalf("Read(3) seqs %v, malformed %d", seqs(l.Events), l.Malformed)
	}
	unknown := l.Events[2]
	if unknown.Type != "made.up" || string(unknown.Data) != `{"state":"open","new":{"a":[1,2]}}` {
		t.Errorf("unknown event read as %+v", unknown)
	}
	if l := mustRead(t, dir, 6); len(l.Events) != 0 {
		t.Errorf("Read(6) gave %v", seqs(l.Events))
	}

	for _, tc := range []struct {
		n         int
		want      []int64
		malformed int
	}{
		{0, nil, 0},
		{1, []int64{6}, 0},
		{2, []int64{5, 6}, 1},
		{10, []int64{1, 2, 3, 4, 5, 6}, 1},
	} {
		tl, err := Tail(dir, tc.n)
		if err != nil || !slices.Equal(seqs(tl.Events), tc.want) || tl.Malformed != tc.malformed {
			t.Errorf("Tail(%d) seqs %v, malformed %d, %v", tc.n, seqs(tl.Events), tl.Malformed, err)
		}
	}
}

func TestTimeJSON(t *testing.T) {
	var ts Time
	if err := json.Unmarshal([]byte(`"2026-12-20T19:04:05.5+01:00"`), &ts); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ts)
	if string(b) != `"2026-12-20T18:04:05.500Z"` {
		t.Errorf("marshaled %s", b)
	}
	if err := json.Unmarshal([]byte(`"yesterday"`), &ts); err == nil {
		t.Error("parsed a bad timestamp")
	}
}
