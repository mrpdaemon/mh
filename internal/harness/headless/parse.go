package headless

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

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
		out.Session = str(lookup(doc, o.Session))
	}
	out.StatusOK = true
	if o.Status != "" {
		out.Status = str(lookup(doc, o.Status))
		if len(o.Success) > 0 {
			out.StatusOK = slices.Contains(o.Success, out.Status)
		}
	}
	if o.Usage != "" {
		if v := lookup(doc, o.Usage); v != nil {
			out.Usage, _ = json.Marshal(v)
		}
	}
	return out, nil
}

// first returns the first non-empty value among paths.
func first(doc any, paths []string) string {
	for _, p := range paths {
		if s := str(lookup(doc, p)); s != "" {
			return s
		}
	}
	return ""
}

func lookup(doc any, path string) any {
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
