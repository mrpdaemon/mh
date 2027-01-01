package github

import (
	"errors"
	"fmt"
)

// perPage is how many items of a list one request asks for, the most that GitHub allows.
const perPage = 100

// connection is a page of a list in GitHub's answer, asked for with pageFields.
type connection[T any] struct {
	PageInfo struct {
		HasNextPage bool
		EndCursor   string
	}
	Nodes []*T
}

const pageFields = "pageInfo { hasNextPage endCursor }"

// pages collects a list page by page. A list that's done mustn't be asked for again: the
// cursor of an empty page is null, which would start it again at its first page.
type pages[T any] struct {
	nodes  []*T
	nulls  int // how many items GitHub gave as null
	cursor string
	done   bool
}

// args are the arguments that ask for the next page.
func (p *pages[T]) args(q *query) string {
	args := fmt.Sprintf("first: %d", perPage)
	if p.cursor != "" {
		args += ", after: " + q.variable("String!", p.cursor)
	}
	return args
}

func (p *pages[T]) add(page *connection[T]) error {
	if page == nil {
		return errors.New("GitHub's answer lacks a list")
	}
	for _, n := range page.Nodes {
		if n == nil {
			p.nulls++
			continue
		}
		p.nodes = append(p.nodes, n)
	}
	next := page.PageInfo.EndCursor
	p.done = !page.PageInfo.HasNextPage
	if !p.done && (next == "" || next == p.cursor) {
		return errors.New("GitHub's answer has more pages, but doesn't say where the next one starts")
	}
	p.cursor = next
	return nil
}
