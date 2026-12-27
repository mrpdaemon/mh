package config

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// node is one key of the effective config, in schema order.
type node struct {
	path     []string
	value    any    // set for leaves
	children []node // set for tables
	table    bool
}

func tree(v reflect.Value, path []string) node {
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	n := node{path: path}
	if m, ok := v.Interface().(Model); ok && !m.table {
		n.value = m.ID
		return n
	}
	switch v.Kind() {
	case reflect.Struct:
		n.table = true
		for i := range v.NumField() {
			if f := v.Type().Field(i); tomlName(f) != "" && tomlName(f) != "-" {
				fv := v.Field(i)
				if omit := fv.Kind() == reflect.Pointer || strings.HasSuffix(f.Tag.Get("toml"), ",omitempty"); !omit || !fv.IsZero() {
					n.children = append(n.children, tree(fv, append(slices.Clone(path), tomlName(f))))
				}
			}
		}
	case reflect.Map:
		n.table = true
		keys := make([]string, 0, v.Len())
		for _, k := range v.MapKeys() {
			keys = append(keys, k.String())
		}
		slices.Sort(keys)
		for _, k := range keys {
			n.children = append(n.children, tree(v.MapIndex(reflect.ValueOf(k)), append(slices.Clone(path), k)))
		}
	default:
		n.value = v.Interface()
	}
	return n
}

// Value is one key of the effective config and where its value came from.
type Value struct {
	Path   []string
	Value  any
	Source string // as in Loaded.Sources
}

// Key returns the dotted key.
func (v Value) Key() string { return KeyPath(v.Path...) }

// TOML returns the value as TOML, on one line.
func (v Value) TOML() string { return tomlValue(v.Value) }

// Raw returns a string as is, and any other value as TOML.
func (v Value) Raw() string {
	if s, ok := v.Value.(string); ok {
		return s
	}
	return v.TOML()
}

// Values returns the keys WriteTOML shows, in schema order.
func (l *Loaded) Values() []Value {
	var values []Value
	var walk func(n node)
	walk = func(n node) {
		if !n.table && l.shown(n) {
			values = append(values, l.value(n))
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(l.tree())
	return values
}

// Get returns the value of one key, also when WriteTOML leaves it out.
func (l *Loaded) Get(path []string) (Value, error) {
	if r := Renamed(path); r != nil {
		return Value{}, r
	}
	key := KeyPath(path...)
	if _, known, err := schemaType(path); err != nil {
		return Value{}, fmt.Errorf("unknown key %s: %w", key, err)
	} else if !known {
		return Value{}, fmt.Errorf("unknown key %s", key)
	}
	n := l.tree()
	for i, seg := range path {
		j := slices.IndexFunc(n.children, func(c node) bool { return c.path[i] == seg })
		if j < 0 {
			return Value{}, fmt.Errorf("%s is not set", key)
		}
		n = n.children[j]
	}
	if n.table {
		return Value{}, fmt.Errorf("%s is a table; see mh config list %s", key, key)
	}
	return l.value(n), nil
}

func (l *Loaded) value(n node) Value {
	return Value{Path: n.path, Value: n.value, Source: l.source(n.path)}
}

// WriteTOML prints the effective config as TOML, with each key's source as a comment.
func (l *Loaded) WriteTOML(w io.Writer) error {
	var b strings.Builder
	l.writeTable(&b, l.tree())
	_, err := io.WriteString(w, strings.TrimPrefix(b.String(), "\n"))
	return err
}

func (l *Loaded) writeTable(b *strings.Builder, n node) {
	var tables []node
	header := false
	for _, c := range n.children {
		if c.table {
			tables = append(tables, c)
			continue
		}
		if !l.shown(c) {
			continue
		}
		if !header && len(n.path) > 0 {
			fmt.Fprintf(b, "\n[%s]\n", KeyPath(n.path...))
			header = true
		}
		fmt.Fprintf(b, "%s = %s  # %s\n", quoteKey(c.path[len(c.path)-1]), tomlValue(c.value), l.source(c.path))
	}
	for _, t := range tables {
		l.writeTable(b, t)
	}
}

// shown hides zero values no layer set, such as keys that don't apply to a harness.
func (l *Loaded) shown(n node) bool {
	_, set := l.Sources[KeyPath(n.path...)]
	return set || !reflect.ValueOf(n.value).IsZero()
}

func (l *Loaded) source(path []string) string {
	if s := l.Sources[KeyPath(path...)]; s != "" {
		return s
	}
	return SourceDefault
}

func tomlValue(v any) string {
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice {
		items := make([]string, rv.Len())
		for i := range items {
			items[i] = tomlValue(rv.Index(i).Interface())
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	if n := tree(reflect.ValueOf(v), nil); n.table {
		fields := make([]string, len(n.children))
		for i, c := range n.children {
			fields[i] = quoteKey(c.path[0]) + " = " + tomlValue(c.value)
		}
		return "{" + strings.Join(fields, ", ") + "}"
	}
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(map[string]any{"v": v}); err != nil {
		return fmt.Sprintf("%q", fmt.Sprint(v))
	}
	return strings.TrimSpace(strings.TrimPrefix(b.String(), "v = "))
}

// WriteJSON prints {"config": …, "sources": {"dotted.key": source}}.
func (l *Loaded) WriteJSON(w io.Writer) error {
	sources := map[string]string{}
	var walk func(n node) any
	walk = func(n node) any {
		if !n.table {
			sources[KeyPath(n.path...)] = l.source(n.path)
			if rv := reflect.ValueOf(n.value); rv.Kind() == reflect.Slice && rv.IsNil() {
				return []any{}
			}
			return n.value
		}
		m := map[string]any{}
		for _, c := range n.children {
			if c.table || l.shown(c) {
				m[c.path[len(c.path)-1]] = walk(c)
			}
		}
		return m
	}
	cfg := walk(l.tree())
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(map[string]any{"config": cfg, "sources": sources})
}

func (l *Loaded) tree() node { return tree(reflect.ValueOf(l.Config), nil) }
