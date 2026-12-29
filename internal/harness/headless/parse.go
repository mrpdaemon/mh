package headless

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
)

// Parse reads harness stdout per the adapter's output settings. Text output
// is the response as is. JSON output must be a single JSON value; fields are
// looked up by dotted path, and the first non-empty response or error path wins.
func Parse(o config.Output, stdout []byte) (*Output, error) {
	if o.Format == "text" {
		return &Output{Response: string(stdout), StatusOK: true, Text: true}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(stdout))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(stdout[dec.InputOffset():])) > 0 {
		return nil, errors.New("more output after the JSON value")
	}
	out := &Output{Response: first(doc, o.Response), Error: first(doc, o.Error)}
	if o.Session != "" {
		out.Session = str(Lookup(doc, o.Session))
	}
	out.StatusOK = true
	if o.Status != "" {
		out.Status = str(Lookup(doc, o.Status))
		if len(o.Success) > 0 {
			out.StatusOK = slices.Contains(o.Success, out.Status)
		}
	}
	if o.Usage != "" {
		if v := Lookup(doc, o.Usage); v != nil {
			out.Usage, _ = json.Marshal(v)
		}
	}
	return out, nil
}

// parseLimit returns the limit that a failed run ran into, or nil. The run ended
// at the given time. The config has checked both expressions.
func parseLimit(l config.Limit, out *Output, ended time.Time) *Limit {
	if l.Match == "" || out == nil {
		return nil
	}
	text := out.Error
	if out.Text {
		text = out.Response
	}
	if re, err := regexp.Compile(l.Match); err != nil || !re.MatchString(text) {
		return nil
	}
	limit := &Limit{}
	if l.ResetIn == "" {
		return limit
	}
	re, err := regexp.Compile(l.ResetIn)
	if err != nil {
		return limit
	}
	if m := re.FindStringSubmatch(text); len(m) > 1 {
		if d, ok := parseDuration(m[1]); ok {
			limit.Reset = ended.Add(d).UTC().Truncate(time.Second)
		}
	}
	return limit
}

// parseDuration reads durations such as 36m46s. Unlike time.ParseDuration, it
// knows days, and no units below a second.
func parseDuration(s string) (time.Duration, bool) {
	units := map[byte]time.Duration{'d': 24 * time.Hour, 'h': time.Hour, 'm': time.Minute, 's': time.Second}
	if s == "" {
		return 0, false
	}
	var total float64
	for s != "" {
		i := strings.IndexAny(s, "dhms")
		if i < 0 {
			return 0, false
		}
		n, err := strconv.ParseFloat(s[:i], 64)
		if err != nil || n < 0 {
			return 0, false
		}
		total += n * float64(units[s[i]])
		s = s[i+1:]
	}
	if !(total < math.MaxInt64) { // also true for NaN
		return 0, false
	}
	return time.Duration(total), true
}

// first returns the first non-empty value among paths.
func first(doc any, paths []string) string {
	for _, p := range paths {
		if s := str(Lookup(doc, p)); s != "" {
			return s
		}
	}
	return ""
}

// Lookup returns the value at a dotted path of a decoded JSON document, or nil.
func Lookup(doc any, path string) any {
	v := doc
	for _, k := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// str returns strings and numbers as text, and "" for anything else.
func str(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}
