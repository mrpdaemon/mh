package frontmatter

import (
	"bytes"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

const aliasMessage = "aliases aren't allowed; quote text that starts with `*`"

func decode(block []byte) ([]*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(block))
	var docs []*yaml.Node
	for {
		doc := new(yaml.Node)
		err := dec.Decode(doc)
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
}

// syntaxProblem corrects the line in a YAML syntax error. The library's scanner
// errors have the right one, but its parser errors are one line short, and
// those about block structure give the line where the whole block starts.
func syntaxProblem(block []byte, err error) Problem {
	line, message := splitError(err)
	switch message {
	case "did not find expected ',' or ']'", "did not find expected ',' or '}'":
		return Problem{line + 1, "invalid YAML: " + message + " in the brackets that open here"}
	case "did not find expected node content",
		"did not find expected <document start>",
		"found undefined tag handle",
		"found duplicate %YAML directive",
		"found incompatible YAML document",
		"found duplicate %TAG directive":
		line++
	case "did not find expected key",
		"did not find expected '-' indicator",
		"found a tab character that violates indentation",
		"found a tab character where an indentation space is expected":
		line = firstLineWith(block, message)
	}
	if line == 0 {
		line = firstLineWith(block, message)
	}
	if strings.HasPrefix(message, "unknown anchor ") {
		return Problem{line, aliasMessage}
	}
	return Problem{line, "invalid YAML: " + message}
}

func splitError(err error) (line int, message string) {
	message = strings.TrimPrefix(err.Error(), "yaml: ")
	if rest, ok := strings.CutPrefix(message, "line "); ok {
		if number, text, ok := strings.Cut(rest, ": "); ok {
			if n, err := strconv.Atoi(number); err == nil {
				return n, text
			}
		}
	}
	return 0, message
}

// firstLineWith finds the line that causes an error: the block fails with the
// same message when cut after that line or any later one, but not before it.
func firstLineWith(block []byte, message string) int {
	lines := bytes.SplitAfter(block, []byte("\n"))
	return 1 + sort.Search(len(lines)-1, func(i int) bool {
		_, err := decode(bytes.Join(lines[:i+1], nil))
		if err == nil {
			return false
		}
		_, got := splitError(err)
		return got == message
	})
}
