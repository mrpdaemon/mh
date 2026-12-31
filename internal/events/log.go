package events

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mrpdaemon/mh/internal/fsx"
)

// readChunk is how much Append and Tail read back from the end at a time.
const readChunk = 16 << 10

var truncatedData = []byte(`{"truncated":true}`)

// Append adds evs to the log of the task in taskDir, numbering them on from
// the last valid line, in one write. It never creates .mh/: a folder that has
// one counts as a managed task. evs is not modified.
func Append(taskDir string, evs ...Event) error {
	if len(evs) == 0 {
		return nil
	}
	meta := filepath.Join(taskDir, metaDir)
	if fi, err := os.Stat(meta); errors.Is(err, fs.ErrNotExist) || err == nil && !fi.IsDir() {
		return fmt.Errorf("%w in %s", errNoMeta, taskDir)
	} else if err != nil {
		return err
	}
	return fsx.WithLock(filepath.Join(meta, LockName), func() error {
		f, err := os.OpenFile(filepath.Join(meta, FileName), os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		var buf []byte
		last, torn := int64(0), false
		if size := fi.Size(); size > 0 {
			var end [1]byte
			if _, err := f.ReadAt(end[:], size-1); err != nil {
				return err
			}
			torn = end[0] != '\n'
			err := scanBack(f, size, func(line []byte) bool {
				if ev, ok := parseLine(line); ok {
					last = ev.Seq
					return true
				}
				return false
			})
			if err != nil {
				return err
			}
		}
		if torn {
			buf = append(buf, '\n')
		}
		now := Time{time.Now().UTC()}
		for i, ev := range evs {
			ev.V, ev.Seq = Version, last+int64(i)+1
			if ev.TS.IsZero() {
				ev.TS = now
			}
			line, err := encode(ev)
			if err != nil {
				return err
			}
			buf = append(append(buf, line...), '\n')
		}
		_, err = f.Write(buf)
		return err
	})
}

// Fits reports whether Append would store ev with its data, whatever seq it gets.
func Fits(ev Event) bool {
	ev.V, ev.Seq = Version, math.MaxInt64
	line, err := marshal(ev)
	return err == nil && len(line)+1 <= MaxLine
}

// encode marshals one event, replacing its data with {"truncated":true} when
// the line would exceed MaxLine (D5). Callers truncate free text beforehand.
func encode(ev Event) ([]byte, error) {
	if ev.Type == "" {
		return nil, errors.New("event has no type")
	}
	if len(ev.Data) == 0 {
		ev.Data = emptyObject
	} else if !isObject(ev.Data) {
		return nil, fmt.Errorf("%s data isn't a JSON object", ev.Type)
	}
	line, err := marshal(ev)
	if err != nil {
		return nil, err
	}
	if len(line)+1 <= MaxLine {
		return line, nil
	}
	ev.Data = truncatedData
	if line, err = marshal(ev); err != nil {
		return nil, err
	}
	if len(line)+1 > MaxLine {
		return nil, fmt.Errorf("%s event is over %d bytes even without its data", ev.Type, MaxLine)
	}
	return line, nil
}

// Log is what Read and Tail found: the valid events in file order, and how
// many malformed lines they skipped.
type Log struct {
	Events    []Event
	Malformed int
}

// Read returns the events with seq > afterSeq, in file order. A missing log
// is empty. Unknown types and data fields pass through untouched.
func Read(taskDir string, afterSeq int64) (*Log, error) {
	l := &Log{}
	f, err := os.Open(filepath.Join(taskDir, metaDir, FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			l.add(line, func(ev Event) {
				if ev.Seq > afterSeq {
					l.Events = append(l.Events, ev)
				}
			})
		}
		if err == io.EOF {
			return l, nil
		} else if err != nil {
			return nil, err
		}
	}
}

// Tail returns the last n valid events, in file order. Malformed counts only
// the lines it read past to find them.
func Tail(taskDir string, n int) (*Log, error) {
	l := &Log{}
	if n <= 0 {
		return l, nil
	}
	f, err := os.Open(filepath.Join(taskDir, metaDir, FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	err = scanBack(f, fi.Size(), func(line []byte) bool {
		l.add(line, func(ev Event) { l.Events = append(l.Events, ev) })
		return len(l.Events) == n
	})
	if err != nil {
		return nil, err
	}
	slices.Reverse(l.Events)
	return l, nil
}

// add parses one line and passes a valid event to keep. Blank lines are
// ignored; anything else that doesn't parse counts as malformed.
func (l *Log) add(line []byte, keep func(Event)) {
	line = bytes.TrimSuffix(line, []byte("\n"))
	if len(bytes.TrimSpace(line)) == 0 {
		return
	}
	if ev, ok := parseLine(line); ok {
		keep(ev)
	} else {
		l.Malformed++
	}
}

// scanBack calls fn with each line of the file's first size bytes, last line
// first and without its newline, until fn returns true. It reads back from the
// end in readChunk pieces, so the cost depends on how far back it goes.
func scanBack(f *os.File, size int64, fn func(line []byte) bool) error {
	var buf []byte // unexamined bytes, ending where the examined ones start
	pos := size
	if pos > 0 {
		var end [1]byte
		if _, err := f.ReadAt(end[:], pos-1); err != nil {
			return err
		}
		if end[0] == '\n' {
			pos--
		}
	}
	for pos > 0 {
		n := min(readChunk, pos)
		pos -= n
		b := make([]byte, int(n)+len(buf))
		if _, err := f.ReadAt(b[:n], pos); err != nil {
			return err
		}
		copy(b[n:], buf)
		buf = b
		for {
			i := bytes.LastIndexByte(buf, '\n')
			if i < 0 && pos > 0 {
				break // the line starts in an earlier chunk
			}
			if fn(buf[i+1:]) {
				return nil
			}
			if i < 0 {
				return nil
			}
			buf = buf[:i]
		}
	}
	return nil
}
