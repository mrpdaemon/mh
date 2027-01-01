package fakegh

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// This file reads as much of GraphQL as the queries of internal/github use, and picks the
// fields that they ask for from objects. What it doesn't know is an error, and never an
// answer that GitHub wouldn't give.

// object is a GraphQL object: its fields by name, and its type as "__typename" if a query
// can ask by type. A field that takes arguments is a resolver.
type object map[string]any

type resolver func(args map[string]any) (any, error)

// notFound is a resolver's error for what doesn't exist: the field is null, and the
// message is among the answer's errors.
type notFound string

func (e notFound) Error() string { return string(e) }

// selection is a field, an inline fragment, which has only on and fields, or a spread.
type selection struct {
	alias, name string
	args        map[string]any
	on          string
	spread      string
	fields      []selection
}

// document is a query whose variables have been filled in.
type document struct {
	fields    []selection
	fragments []selection // each with its name, type and fields
}

var token = regexp.MustCompile(`^[\s,]*(\.\.\.|\$?\w+|[(){}:!])`)

func parse(query string, vars map[string]any) (*document, error) {
	p := &parser{vars: vars, declared: map[string]any{}, used: map[string]bool{}}
	for rest := strings.TrimSpace(query); rest != ""; {
		m := token.FindStringSubmatch(rest)
		if m == nil {
			return nil, fmt.Errorf("unexpected %q", rest)
		}
		p.tokens = append(p.tokens, m[1])
		rest = rest[len(m[0]):]
	}
	p.expect("query")
	if p.skip("(") {
		for p.until(")") {
			p.parameter()
		}
	}
	d := &document{fields: p.selections()}
	for p.err == nil && len(p.tokens) > 0 {
		p.expect("fragment")
		f := selection{name: p.next()}
		p.expect("on")
		f.on, f.fields = p.next(), p.selections()
		d.fragments = append(d.fragments, f)
	}
	for name := range vars {
		if !p.used[name] {
			p.fail("variable $%s isn't declared or isn't used", name)
		}
	}
	return d, p.err
}

// parser consumes tokens. After an error there are none left.
type parser struct {
	tokens         []string
	vars, declared map[string]any
	used           map[string]bool
	err            error
}

func (p *parser) fail(format string, a ...any) {
	p.err = cmp.Or(p.err, fmt.Errorf(format, a...))
	p.tokens = nil
}

func (p *parser) next() string {
	if len(p.tokens) == 0 {
		p.fail("it ends too early")
		return ""
	}
	t := p.tokens[0]
	p.tokens = p.tokens[1:]
	return t
}

func (p *parser) skip(t string) bool {
	if len(p.tokens) == 0 || p.tokens[0] != t {
		return false
	}
	p.tokens = p.tokens[1:]
	return true
}

func (p *parser) expect(want string) {
	if got := p.next(); got != want {
		p.fail("unexpected %q instead of %q", got, want)
	}
}

// until consumes end, and returns false then and after an error.
func (p *parser) until(end string) bool {
	if len(p.tokens) == 0 {
		p.fail("it has no %q", end)
	}
	return p.err == nil && !p.skip(end)
}

func (p *parser) parameter() {
	name := strings.TrimPrefix(p.next(), "$")
	p.expect(":")
	kind := p.next()
	p.expect("!")
	switch v := p.vars[name].(type) {
	case string:
		if kind == "String" || kind == "ID" {
			p.declared[name] = v
		}
	case float64:
		if kind == "Int" && v == float64(int32(v)) {
			p.declared[name] = int(v)
		}
	}
	if p.declared[name] == nil {
		p.fail("variable $%s of type %s! was given %v", name, kind, p.vars[name])
	}
}

func (p *parser) selections() []selection {
	var all []selection
	p.expect("{")
	for p.until("}") {
		var s selection
		switch t := p.next(); {
		case t != "...":
			s.alias, s.name = t, t
			if p.skip(":") {
				s.name = p.next()
			}
			if p.skip("(") {
				s.args = p.values(")")
			}
			if len(p.tokens) > 0 && p.tokens[0] == "{" {
				s.fields = p.selections()
			}
		case p.skip("on"):
			s.on = p.next()
			s.fields = p.selections()
		default:
			s.spread = p.next()
		}
		all = append(all, s)
	}
	if len(all) == 0 {
		p.fail("it selects nothing")
	}
	return all
}

// values reads the arguments of a field, or the fields of an object in one.
func (p *parser) values(end string) map[string]any {
	values := map[string]any{}
	for p.until(end) {
		name := p.next()
		p.expect(":")
		if p.skip("{") {
			values[name] = p.values("}")
			continue
		}
		t := p.next()
		if v, ok := strings.CutPrefix(t, "$"); ok {
			if p.declared[v] == nil {
				p.fail("variable $%s isn't declared", v)
			}
			values[name], p.used[v] = p.declared[v], true
		} else if n, err := strconv.Atoi(t); err == nil {
			values[name] = n
		} else {
			values[name] = t
		}
	}
	return values
}

// refusal returns the errors with which GitHub refuses a whole query, if any. A field in
// missing is one that it doesn't have.
func (d *document) refusal(missing ...string) (errs []map[string]any) {
	spread := map[string]bool{}
	var visit func(fields []selection, path ...any)
	visit = func(fields []selection, path ...any) {
		for _, f := range fields {
			spread[f.spread] = true
			if slices.Contains(missing, f.name) {
				errs = append(errs, map[string]any{
					"path":       append(slices.Clone(path), f.name),
					"extensions": map[string]any{"code": "undefinedField", "typeName": "PullRequest", "fieldName": f.name},
					"message":    fmt.Sprintf("Field '%s' doesn't exist on type 'PullRequest'", f.name),
				})
			}
			visit(f.fields, path...)
		}
	}
	visit(d.fields, "query")
	for _, f := range d.fragments {
		visit(f.fields, "fragment "+f.name)
	}
	for _, f := range d.fragments {
		if !spread[f.name] {
			errs = append(errs, map[string]any{
				"path":       []any{"fragment " + f.name},
				"extensions": map[string]any{"code": "useAndDefineFragment", "fragmentName": f.name},
				"message":    fmt.Sprintf("Fragment %s was defined, but not used", f.name),
			})
		}
	}
	return errs
}

// answer picks what the query asks for from root.
func (d *document) answer(root object) (*response, error) {
	a := &response{}
	data, err := d.pick(a, root, d.fields, nil)
	if err != nil {
		return nil, err
	}
	a.Data = data.(map[string]any)
	return a, nil
}

func (d *document) pick(a *response, value any, fields []selection, path []any) (any, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case []any:
		list := []any{}
		for i, item := range v {
			picked, err := d.pick(a, item, fields, append(slices.Clone(path), i))
			if err != nil {
				return nil, err
			}
			list = append(list, picked)
		}
		return list, nil
	case object:
		if fields == nil {
			return nil, fmt.Errorf("it selects nothing of %v", path)
		}
		picked := map[string]any{}
		return picked, d.pickFields(a, picked, v, fields, path)
	}
	if fields != nil {
		return nil, fmt.Errorf("%v has no fields", path)
	}
	return value, nil
}

func (d *document) pickFields(a *response, to map[string]any, from object, fields []selection, path []any) error {
	for _, f := range fields {
		if f.spread != "" {
			i := slices.IndexFunc(d.fragments, func(other selection) bool { return other.name == f.spread })
			if i < 0 {
				return fmt.Errorf("it has no fragment %s", f.spread)
			}
			f = selection{on: d.fragments[i].on, fields: d.fragments[i].fields}
		}
		if f.on != "" {
			if from["__typename"] == nil {
				return fmt.Errorf("%v has no type", path)
			}
			if is(from["__typename"], f.on) {
				if err := d.pickFields(a, to, from, f.fields, path); err != nil {
					return err
				}
			}
			continue
		}
		at := append(slices.Clone(path), f.alias)
		value, ok := from[f.name]
		if !ok {
			return fmt.Errorf("there's no %s for %v", f.name, at)
		}
		if resolve, ok := value.(resolver); ok {
			var err error
			value, err = resolve(maps.Clone(f.args))
			if missing := notFound(""); errors.As(err, &missing) {
				a.Errors = append(a.Errors, map[string]any{"type": "NOT_FOUND", "path": at, "message": missing.Error()})
			} else if err != nil {
				return fmt.Errorf("%v: %w", at, err)
			}
		} else if f.args != nil {
			return fmt.Errorf("%v takes no arguments", at)
		}
		picked, err := d.pick(a, value, f.fields, at)
		if err != nil {
			return err
		}
		to[f.alias] = picked
	}
	return nil
}

func is(typename any, on string) bool {
	return typename == on || on == "IssueOrPullRequest" && (typename == "Issue" || typename == "PullRequest")
}

// take removes the argument name from args and returns it. It's the zero value if it's
// missing or has another type, which GitHub refuses for those that it needs.
func take[T any](args map[string]any, name string) T {
	v, _ := args[name].(T)
	delete(args, name)
	return v
}

// connection is a list of nodes that's read in pages, and kind tells its cursors from
// those of other lists. As on GitHub, a page after the last one is empty and has no cursor.
func connection(kind string, nodes []any) resolver {
	return func(args map[string]any) (any, error) {
		first, last, after := take[int](args, "first"), take[int](args, "last"), take[string](args, "after")
		size := first + last
		if len(args) > 0 || first != 0 && last != 0 || last != 0 && after != "" || size < 1 || size > 100 {
			return nil, fmt.Errorf("it can't be asked for %d or the last %d after %q, with %v", first, last, after, args)
		}
		start := 0
		if after != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(after, kind+":"))
			if err != nil {
				return nil, fmt.Errorf("%q isn't a cursor of its", after)
			}
			start = n
		}
		if last != 0 {
			start = max(0, len(nodes)-last)
		}
		end := min(len(nodes), start+size)
		page := object{"hasNextPage": end < len(nodes), "endCursor": nil}
		if start < end {
			page["endCursor"] = fmt.Sprintf("%s:%d", kind, end)
		}
		return object{"totalCount": len(nodes), "pageInfo": page, "nodes": nodes[min(start, end):end]}, nil
	}
}
