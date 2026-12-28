package procx

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// tick is the unit of /proc's start times: USER_HZ is 100 wherever Go runs.
const tick = 10 * time.Millisecond

func get(pid int) (Proc, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return Proc{}, gone(pid)
	} else if err != nil {
		return Proc{}, err
	}
	s, err := parseStat(string(b))
	if err != nil {
		return Proc{}, fmt.Errorf("process %d: %w", pid, err)
	}
	if strings.Contains("ZXx", s.state) {
		return Proc{}, gone(pid)
	}
	boot, err := bootTime()
	if err != nil {
		return Proc{}, err
	}
	return Proc{PID: pid, PPID: s.ppid, Start: boot.Add(s.sinceBoot), Name: s.name, detached: s.session == pid && s.tty == 0}, nil
}

// sameExe reports whether two processes run the same executable. These links
// lead to the file itself, even if an update has replaced it on disk.
func sameExe(a, b int) bool {
	fa, errA := os.Stat(fmt.Sprintf("/proc/%d/exe", a))
	fb, errB := os.Stat(fmt.Sprintf("/proc/%d/exe", b))
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

type stat struct {
	name, state        string
	ppid, session, tty int
	sinceBoot          time.Duration
}

// parseStat parses /proc/<pid>/stat. The name can itself contain spaces and
// parentheses, so it ends at the last ")".
func parseStat(line string) (stat, error) {
	open, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if open < 0 || end < open {
		return stat{}, errors.New("malformed stat")
	}
	f := strings.Fields(line[end+1:]) // from field 3, the state
	if len(f) < 20 {
		return stat{}, errors.New("malformed stat: too few fields")
	}
	var ids [4]int // the parent, the process group, the session and the terminal
	for i := range ids {
		n, err := strconv.Atoi(f[1+i])
		if err != nil {
			return stat{}, fmt.Errorf("malformed stat: %w", err)
		}
		ids[i] = n
	}
	ticks, err := strconv.ParseInt(f[19], 10, 64)
	if err != nil {
		return stat{}, fmt.Errorf("malformed stat: %w", err)
	}
	return stat{line[open+1 : end], f[0], ids[0], ids[2], ids[3], time.Duration(ticks) * tick}, nil
}

// bootTime is read once, since /proc/stat is slow on machines with many cores.
var bootTime = sync.OnceValues(func() (time.Time, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			sec, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return time.Time{}, fmt.Errorf("/proc/stat: %w", err)
			}
			return time.Unix(sec, 0).UTC(), nil
		}
	}
	return time.Time{}, errors.New("/proc/stat has no btime")
})
