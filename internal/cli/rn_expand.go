package cli

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/lang/ts"
)

// rnMaxItems bounds the screens read from one loop.
const rnMaxItems = 1000

// expand resolves one registration to the screens it stands for: one, or each
// entry of the object it names, or each item of the loop it's in. What can't be
// read is added to x.unread.
func (x *rnIndex) expand(m *ts.Module, r ts.Route, hops int) []rnScreen {
	switch {
	case hops > rnMaxHops:
		return nil
	case r.Spread:
		return x.expandSpread(m, r, hops)
	case r.Config:
		v, ok := x.value(m, r.Component, 0)
		if !ok || v.Node == nil {
			x.cantRead(m, r)
			return nil
		}
		var out []rnScreen
		if v.Node.Kind() == "object" {
			for _, e := range ts.StaticScreens(v.Mod, v.Node, r.Via) {
				out = append(out, x.expand(v.Mod, e, hops+1)...)
			}
		}
		return out
	}
	one, ok := x.screen(m, r)
	loops := ts.Loops(r.Site, m.Src)
	if len(loops) > 0 && (!ok || one.Comp == nil || one.Name == "") {
		each := x.unroll(m, r, loops)
		if slices.ContainsFunc(each, func(s rnScreen) bool { return s.Comp != nil && (s.Name != "" || !ok || one.Comp == nil) }) {
			return each
		}
	}
	if !ok {
		if r.Props != nil {
			x.cantRead(m, r)
		}
		return nil
	}
	return []rnScreen{one}
}

func (x *rnIndex) expandSpread(m *ts.Module, r ts.Route, hops int) []rnScreen {
	v, ok := x.value(m, r.Component, 0)
	if !ok || v.Node == nil {
		x.cantRead(m, r)
		return nil
	}
	var out []rnScreen
	switch v.Node.Kind() {
	case "ternary_expression": // `...(TRUCKS ? { Trucks } : {})`
		for _, side := range []string{"consequence", "alternative"} {
			r.Component = v.Node.ChildByFieldName(side)
			out = append(out, x.expand(v.Mod, r, hops+1)...)
		}
	case "object":
		for _, e := range ts.EntryRoutes(v.Mod, v.Node, r.Via) {
			e.Guess = r.Guess
			out = append(out, x.expand(v.Mod, e, hops+1)...)
		}
	case "call_expression":
		x.cantRead(m, r)
	}
	return out
}

// screen resolves one registration's name and component. ok is false when it
// registers nothing: props without a component, or an explicit null.
func (x *rnIndex) screen(m *ts.Module, r ts.Route) (s rnScreen, ok bool) {
	s = rnScreen{Name: r.Name, File: m.File, Line: r.Line, Via: r.Via, Guess: r.Guess}
	if s.Name == "" && r.NameNode != nil {
		if v, ok := x.stringValue(m, r.NameNode, 0); ok {
			s.Name = v
		} else {
			s.NameExpr, s.Shown = m.Text(r.NameNode), shownSource(m, r.NameNode, namedBy(r.NameNode))
		}
	}
	if r.Props != nil {
		return s, x.fromProps(m, r, &s)
	}
	s.CompName = componentLabel(m, r.Component)
	n := r.Component
	if v, ok := x.value(m, n, 0); ok && v.Node != nil {
		switch {
		case v.Node.Kind() == "null":
			return s, false
		case r.Loader && ts.IsFunction(v.Node):
			m, n = v.Mod, ts.LazyValue(v.Node, v.Mod.Src)
		case v.Node.Kind() == "object": // `export const Boot = { screen: BootScreen }`
			if screen := ts.ScreenOf(v.Node, v.Mod.Src); screen != nil {
				m, n = v.Mod, screen
			}
		}
	}
	if c, ok := x.component(m, n, 0); ok {
		s.Comp = &c
	}
	return s, true
}

// fromProps fills s from the object r's props come from.
func (x *rnIndex) fromProps(m *ts.Module, r ts.Route, s *rnScreen) bool {
	props, ok := x.value(m, r.Props, 0)
	if !ok || props.Key != "" {
		return false
	}
	if s.Name == "" && s.NameExpr == "" {
		if v, ok := x.memberOf(props, "name", 0); ok && v.Node != nil {
			s.Name, _ = x.stringValue(v.Mod, v.Node, 0)
		} else if v.Key != "" {
			s.Name = v.Key
		}
	}
	comp, ok := x.memberOf(props, "component", 0)
	if !ok {
		if comp, ok = x.memberOf(props, "getComponent", 0); ok && comp.Node != nil && ts.IsFunction(comp.Node) {
			if c, found := x.component(comp.Mod, ts.LazyValue(comp.Node, comp.Mod.Src), 0); found {
				s.Comp, s.CompName = &c, c.Name
				return true
			}
		}
	}
	if !ok {
		return false
	}
	if c, found := x.componentOf(comp, 0); found {
		s.Comp, s.CompName = &c, c.Name
		return true
	}
	return false
}

// unroll reads r once for each combination of the items of the loops around it.
// A loop whose list isn't settled by the source is read as it stands.
func (x *rnIndex) unroll(m *ts.Module, r ts.Route, loops []ts.Loop) []rnScreen {
	if len(loops) == 0 {
		if s, ok := x.screen(m, r); ok {
			return []rnScreen{s}
		}
		return nil
	}
	loop := loops[0]
	items, ok := x.items(m, loop.List, 0)
	if !ok || len(items) > rnMaxItems {
		return x.unroll(m, r, loops[1:])
	}
	var out []rnScreen
	id := loop.Each.Id()
	for _, it := range items {
		x.bound[id] = x.bindParam(m, loop.Each, it)
		out = append(out, x.unroll(m, r, loops[1:])...)
	}
	delete(x.bound, id)
	return out
}

// rnItem is one item of a list: a value, or an entry of Object.entries.
type rnItem struct {
	rnValue
	key *rnValue
}

// bindParam gives the names of fn's first parameter their values for item. A
// value the source doesn't settle has no Mod.
func (x *rnIndex) bindParam(m *ts.Module, fn *sitter.Node, item rnItem) map[string]rnValue {
	params := ts.Params(fn)
	if len(params) == 0 {
		return map[string]rnValue{}
	}
	return x.bindPattern(m, params[0], item)
}

// bindPattern gives the names in pattern their values for item.
func (x *rnIndex) bindPattern(m *ts.Module, pattern *sitter.Node, item rnItem) map[string]rnValue {
	out := map[string]rnValue{}
	known, _ := ts.Bindings(pattern, m.Src)
	for _, b := range known {
		var v rnValue
		switch {
		case b.Pos == 0 && item.key != nil:
			v = *item.key
		case b.Pos == 1 && item.key != nil:
			v = item.rnValue
		case b.Pos >= 0:
			if item.Node != nil && item.Node.Kind() == "array" {
				if cells := ts.Children(item.Node); b.Pos < len(cells) {
					v, _ = x.value(item.Mod, cells[b.Pos], 0)
				}
			}
		case b.Prop != "":
			v, _ = x.memberOf(item.rnValue, b.Prop, 0)
		case item.key == nil:
			v = item.rnValue
		}
		out[b.Name] = v
	}
	return out
}

var rnObjectList = regexp.MustCompile(`(?i)(entries|keys|values)$`)

// items are the items of the list n, when the source settles them: an array,
// Object.keys, values or entries of an object or module, and lists filtered,
// sorted or joined from those. A filter is taken to keep everything.
func (x *rnIndex) items(m *ts.Module, n *sitter.Node, hops int) ([]rnItem, bool) {
	n = ts.Unwrap(n)
	if n == nil || hops > rnMaxHops {
		return nil, false
	}
	switch n.Kind() {
	case "binary_expression": // `flow.screens ?? []`
		if op := n.ChildByFieldName("operator"); op != nil && (m.Text(op) == "??" || m.Text(op) == "||") {
			if left, ok := x.items(m, n.ChildByFieldName("left"), hops+1); ok {
				return left, true
			}
			return x.items(m, n.ChildByFieldName("right"), hops+1)
		}
		return nil, false
	case "ternary_expression":
		a, okA := x.items(m, n.ChildByFieldName("consequence"), hops+1)
		b, okB := x.items(m, n.ChildByFieldName("alternative"), hops+1)
		return append(a, b...), okA && okB
	case "array":
		var out []rnItem
		for _, c := range ts.Children(n) {
			if c.Kind() == "spread_element" {
				more, ok := x.items(m, c.NamedChild(0), hops+1)
				if !ok {
					return nil, false
				}
				out = append(out, more...)
				continue
			}
			v, ok := x.value(m, c, hops+1)
			if !ok {
				v = rnValue{Mod: m, Node: c}
			}
			out = append(out, rnItem{rnValue: v})
		}
		return out, true
	case "call_expression":
		f, args := n.ChildByFieldName("function"), ts.CallArgs(n)
		if f == nil {
			return nil, false
		}
		name := m.Text(f)
		if f.Kind() == "member_expression" {
			name = m.Text(f.ChildByFieldName("property"))
		}
		switch {
		case len(args) == 1 && rnObjectList.MatchString(name):
			v, ok := x.value(m, args[0], hops+1)
			if !ok {
				return nil, false
			}
			return x.entries(v, strings.ToLower(rnObjectList.FindString(name)), hops+1)
		case f.Kind() != "member_expression":
			return nil, false
		case slices.Contains([]string{"filter", "slice", "sort", "toSorted", "reverse", "toReversed"}, name):
			return x.items(m, f.ChildByFieldName("object"), hops+1)
		case name == "concat":
			out, ok := x.items(m, f.ChildByFieldName("object"), hops+1)
			for _, a := range args {
				more, okMore := x.items(m, a, hops+1)
				out, ok = append(out, more...), ok && okMore
			}
			return out, ok
		}
		return nil, false
	case "identifier", "member_expression", "subscript_expression":
		v, ok := x.value(m, n, hops+1)
		if !ok || v.Node == nil || v.Node.Id() == n.Id() {
			return nil, false
		}
		return x.items(v.Mod, v.Node, hops+1)
	}
	return nil, false
}

// entries are v's keys, values or entries (what), v being an object or module.
func (x *rnIndex) entries(v rnValue, what string, hops int) ([]rnItem, bool) {
	if hops > rnMaxHops || v.Key != "" {
		return nil, false
	}
	item := func(key, val rnValue) rnItem {
		switch what {
		case "keys":
			return rnItem{rnValue: key}
		case "values":
			return rnItem{rnValue: val}
		}
		return rnItem{rnValue: val, key: &key}
	}
	var out []rnItem
	if v.Node == nil {
		for _, name := range x.exportedNames(v.Mod, 0) {
			val, _ := x.exported(v.Mod, name, hops+1)
			out = append(out, item(rnValue{Mod: v.Mod, Key: name}, val))
		}
		return out, true
	}
	if v.Node.Kind() != "object" {
		return nil, false
	}
	for _, e := range ts.ObjectEntries(v.Node, v.Mod.Src) {
		if e.Key == "" && e.KeyNode == nil {
			spread, ok := x.value(v.Mod, e.Value, hops+1)
			if !ok {
				return nil, false
			}
			more, ok := x.entries(spread, what, hops+1)
			if !ok {
				return nil, false
			}
			out = append(out, more...)
			continue
		}
		key := rnValue{Mod: v.Mod, Key: e.Key}
		if e.Key == "" {
			key.Key, _ = x.stringValue(v.Mod, e.KeyNode, hops+1)
			if key.Key == "" {
				key = rnValue{}
			}
		}
		val, ok := x.value(v.Mod, e.Value, hops+1)
		if !ok {
			val = rnValue{Mod: v.Mod, Node: e.Value}
		}
		out = append(out, item(key, val))
	}
	return out, true
}

// exportedNames are the names `import * as` gives m, its default left out.
func (x *rnIndex) exportedNames(m *ts.Module, hops int) []string {
	names := map[string]bool{}
	for n := range m.Exports {
		names[n] = n != "default"
	}
	if hops < rnMaxHops {
		for _, spec := range m.StarExports {
			if t := x.module(x.file(m.File, spec)); t != nil {
				for _, n := range x.exportedNames(t, hops+1) {
					names[n] = true
				}
			}
		}
	}
	var out []string
	for _, n := range slices.Sorted(maps.Keys(names)) {
		if names[n] {
			out = append(out, n)
		}
	}
	return out
}
