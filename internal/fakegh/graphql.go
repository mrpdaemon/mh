package fakegh

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// This file reads as much of GraphQL as the queries of internal/github use, and picks the
// fields that they ask for from objects. A query is checked against the schema before that, so
// that a field, a type or an argument that it lacks is an error whatever there is to answer.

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
	args        map[string]argument
	on          string
	spread      string
	fields      []selection
}

// argument is a value with the type of its variable or literal: String, Int or ID, or "" for
// an enum's value or an object.
type argument struct {
	value any
	kind  string
}

// document is a query whose variables have been filled in.
type document struct {
	fields    []selection
	fragments []selection // each with its name, type and fields
}

var token = regexp.MustCompile(`^[\s,]*(\.\.\.|\$?\w+|"[^"\\]*"|[(){}:!])`)

func tokenize(text string) (tokens []string, err error) {
	for rest := strings.TrimSpace(text); rest != ""; {
		m := token.FindStringSubmatch(rest)
		if m == nil {
			return nil, fmt.Errorf("unexpected %q", rest)
		}
		tokens = append(tokens, m[1])
		rest = rest[len(m[0]):]
	}
	return tokens, nil
}

func parse(query string, vars map[string]any) (*document, error) {
	tokens, err := tokenize(query)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens, vars: vars, declared: map[string]argument{}, used: map[string]bool{}}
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
	tokens   []string
	vars     map[string]any
	declared map[string]argument
	used     map[string]bool
	err      error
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
			p.declared[name] = argument{v, kind}
		}
	case float64:
		if kind == "Int" && v == float64(int32(v)) {
			p.declared[name] = argument{int(v), kind}
		}
	}
	if p.declared[name].value == nil {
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

// values reads the arguments of a field, or the fields of an object in one, where variables
// aren't supported.
func (p *parser) values(end string) map[string]argument {
	values := map[string]argument{}
	for p.until(end) {
		name := p.next()
		p.expect(":")
		if p.skip("{") {
			fields := map[string]any{}
			for field, v := range p.values("}") {
				fields[field] = v.value
			}
			values[name] = argument{fields, ""}
			continue
		}
		t := p.next()
		if v, ok := strings.CutPrefix(t, "$"); ok {
			if p.declared[v].value == nil || end != ")" {
				p.fail("variable $%s isn't declared, or can't be used there", v)
			}
			values[name], p.used[v] = p.declared[v], true
		} else if s, ok := strings.CutPrefix(t, `"`); ok {
			values[name] = argument{strings.TrimSuffix(s, `"`), "String"}
		} else if n, err := strconv.Atoi(t); err == nil {
			values[name] = argument{n, "Int"}
		} else {
			values[name] = argument{t, ""}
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
		picked := map[string]any{}
		return picked, d.pickFields(a, picked, v, fields, path)
	}
	return value, nil
}

func (d *document) pickFields(a *response, to map[string]any, from object, fields []selection, path []any) error {
	for _, f := range fields {
		if f.spread != "" {
			f = d.fragment(f.spread)
		}
		if f.on != "" {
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
			args := map[string]any{}
			for name, arg := range f.args {
				args[name] = arg.value
			}
			value, err = resolve(args)
			if missing := notFound(""); errors.As(err, &missing) {
				a.Errors = append(a.Errors, map[string]any{"type": "NOT_FOUND", "path": at, "message": missing.Error()})
			} else if err != nil {
				return fmt.Errorf("%v: %w", at, err)
			}
		}
		picked, err := d.pick(a, value, f.fields, at)
		if err != nil {
			return err
		}
		to[f.alias] = picked
	}
	return nil
}

func (d *document) fragment(name string) selection {
	for _, f := range d.fragments {
		if f.name == name {
			return selection{on: f.on, fields: f.fields}
		}
	}
	return selection{}
}

// take returns an argument, or the zero value without it. The schema has its type.
func take[T any](args map[string]any, name string) T {
	v, _ := args[name].(T)
	return v
}

// connection is a list of nodes that's read in pages, and kind tells its cursors from
// those of other lists. As on GitHub, a page after the last one is empty and has no cursor.
func connection(kind string, nodes []any) resolver {
	return func(args map[string]any) (any, error) {
		first, last, after := take[int](args, "first"), take[int](args, "last"), take[string](args, "after")
		start := max(0, len(nodes)-last)
		if last == 0 {
			start = 0
		}
		if after != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(after, kind+":"))
			if err != nil {
				return nil, fmt.Errorf("%q isn't a cursor of its", after)
			}
			start = n
		}
		end := min(len(nodes), start+first+last)
		page := object{"hasNextPage": end < len(nodes), "endCursor": nil}
		if start < end {
			page["endCursor"] = fmt.Sprintf("%s:%d", kind, end)
		}
		return object{"totalCount": len(nodes), "pageInfo": page, "nodes": nodes[min(start, end):end]}, nil
	}
}
