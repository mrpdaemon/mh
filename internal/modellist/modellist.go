// Package modellist reads which models a harness has, and which efforts each one
// takes, as the harness's models table says, looks up a role's model in them, and
// groups those that differ only in the effort. The harness may use the network for its
// list.
package modellist

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/harness/headless"
	"github.com/mrpdaemon/mh/internal/runner"
)

const (
	defaultTimeout = 30 * time.Second
	waitDelay      = 2 * time.Second // how long a child left behind may keep the output open
	maxDetail      = 200             // characters of the harness's own message in an error
)

// Model is one model of a harness.
type Model struct {
	ID      string
	Name    string   // for display; may be empty
	Efforts []string // empty if there's no effort to choose, or none is known
	Listed  []string // set by Split: the IDs as the harness printed them
}

// Options are for Read. The zero value looks on PATH, with a timeout of 30 seconds.
type Options struct {
	LookPath func(string) (string, error) // Read runs the path that it returns
	Timeout  time.Duration
}

// Read returns the models of h, which must have a models table. Having none to
// return is an error.
func Read(ctx context.Context, h *config.Harness, o Options) ([]Model, error) {
	if h == nil || h.Models == nil {
		return nil, errors.New("the harness has no models table")
	}
	m := h.Models
	var models []Model
	if len(m.Argv) == 0 {
		for _, id := range m.List {
			if strings.TrimSpace(id) != "" {
				models = append(models, Model{ID: id})
			}
		}
		if len(models) == 0 {
			return nil, errors.New("the harness's models table names no command and no models")
		}
	} else {
		stdout, stderr, err := run(ctx, h, o)
		command := strings.Join(m.Argv, " ")
		if err == nil {
			models, err = parse(m, stdout)
		}
		if err != nil {
			err = fmt.Errorf("%s %w", command, err)
			if d := detail(stdout, stderr); d != "" && ctx.Err() == nil {
				err = fmt.Errorf("%w: %s", err, d)
			}
			return nil, err
		}
	}
	for i := range models {
		if len(models[i].Efforts) == 0 {
			models[i].Efforts = slices.Clone(m.Efforts)
		}
	}
	return models, nil
}

// run runs the harness's list command. Its error, and parse's, completes a
// sentence that starts with the command.
func run(ctx context.Context, h *config.Harness, o Options) (stdout, stderr []byte, err error) {
	argv := h.Models.Argv
	lookPath := o.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	path, err := lookPath(argv[0])
	if err == nil {
		path, err = filepath.Abs(path) // the command runs in another folder
	}
	if err != nil {
		return nil, nil, fmt.Errorf("can't run: %w", err)
	}
	// An empty folder, since a project's own settings can change the list.
	dir, err := os.MkdirTemp("", "mh-models-")
	if err != nil {
		return nil, nil, fmt.Errorf("can't run: %w", err)
	}
	defer os.RemoveAll(dir)

	timeout := cmp.Or(o.Timeout, defaultTimeout)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if os.Getenv("MH_DEBUG") == "1" {
		fmt.Fprintln(gitx.DebugOut, "+ "+strings.Join(argv, " "))
	}
	cmd := exec.CommandContext(runCtx, path, argv[1:]...)
	cmd.Dir = dir
	cmd.Env = runner.Unset(os.Environ(), h.UnsetEnv)
	cmd.WaitDelay = waitDelay
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay): // it succeeded, but left a child behind
		err = nil
	case ctx.Err() != nil:
		err = fmt.Errorf("was stopped: %w", ctx.Err())
	case runCtx.Err() != nil:
		err = fmt.Errorf("didn't finish within %s", timeout)
	default:
		err = fmt.Errorf("failed: %w", err)
	}
	return out.Bytes(), errOut.Bytes(), err
}

// parse returns the models in the output of the list command.
func parse(m *config.ModelList, stdout []byte) (models []Model, err error) {
	switch m.Format {
	case config.FormatLines:
		models = parseLines(string(stdout))
	case config.FormatJSON:
		models, err = parseJSON(m, stdout)
	case config.FormatTable:
		models, err = parseTable(m.Columns, string(stdout))
	default:
		err = fmt.Errorf("has an unknown format %q", m.Format)
	}
	if err == nil && len(models) == 0 {
		err = errors.New("listed no models")
	}
	return models, err
}

// parseLines reads an ID per line, with a name after a tab. Other text with
// spaces is a message.
func parseLines(out string) []Model {
	var models []Model
	for line := range strings.Lines(out) {
		id, name, tab := strings.Cut(strings.TrimRight(line, "\r\n"), "\t")
		id = strings.TrimSpace(id)
		if id == "" || !tab && strings.Contains(id, " ") {
			continue
		}
		models = append(models, Model{ID: id, Name: strings.TrimSpace(name)})
	}
	return models
}

func parseJSON(m *config.ModelList, out []byte) ([]Model, error) {
	var doc any
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, errors.New("printed something other than JSON")
	}
	items, ok := headless.Lookup(doc, m.Items).([]any)
	if !ok {
		return nil, fmt.Errorf("printed JSON without an array at %q", m.Items)
	}
	var models []Model
	for _, item := range items {
		var model Model
		switch item := item.(type) {
		case string:
			model.ID = item
		case map[string]any:
			model.ID, _ = field(item, m.ID).(string)
			model.Name, _ = field(item, m.Name).(string)
			efforts, _ := field(item, m.ItemEfforts).([]any)
			for _, e := range efforts {
				if e, ok := e.(string); ok {
					model.Efforts = append(model.Efforts, e)
				}
			}
		}
		if model.ID != "" {
			models = append(models, model)
		}
	}
	if len(items) > 0 && len(models) == 0 {
		return nil, fmt.Errorf("printed JSON whose items have no ID at %q", m.ID)
	}
	return models, nil
}

// field returns the value at a path of an item, or nil if the config sets no path.
func field(item map[string]any, path string) any {
	if path == "" {
		return nil
	}
	return headless.Lookup(item, path)
}

// parseTable joins the cells below the named columns with "/". The first row that
// has all of these names is the header.
func parseTable(columns []string, out string) ([]Model, error) {
	var models []Model
	var at []int // where the columns are, once the header is found
	for line := range strings.Lines(out) {
		cells := strings.Fields(line)
		if at == nil {
			at = positions(cells, columns)
			continue
		}
		if len(cells) <= slices.Max(at) {
			continue
		}
		var id []string
		for _, i := range at {
			id = append(id, cells[i])
		}
		models = append(models, Model{ID: strings.Join(id, "/")})
	}
	if at == nil {
		return nil, fmt.Errorf("printed no table with the columns %s", strings.Join(columns, ", "))
	}
	return models, nil
}

// positions returns the index of each name in cells, or nil if one is missing.
func positions(cells, names []string) []int {
	var at []int
	for _, name := range names {
		i := slices.Index(cells, name)
		if i < 0 {
			return nil
		}
		at = append(at, i)
	}
	return at
}

// detail returns what the harness says about a failure: the error in a JSON
// result, or else the last line of stderr, which can start with progress, or else
// the first line of stdout.
func detail(stdout, stderr []byte) string {
	var result struct{ Error string }
	_ = json.Unmarshal(stdout, &result) // it's often not JSON
	errOut := strings.TrimSpace(string(stderr))
	first := func(s string) string {
		line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
		return strings.TrimSpace(line)
	}
	d := cmp.Or(first(result.Error), first(errOut[strings.LastIndex(errOut, "\n")+1:]), first(string(stdout)))
	if c := []rune(d); len(c) > maxDetail {
		d = string(c[:maxDetail-1]) + "…"
	}
	return d
}
