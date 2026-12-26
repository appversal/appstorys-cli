package cli

import (
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
)

// This file is what the index follows only while events are read: calls into the
// app's own functions, their arguments, and everything one expression can stand
// for. Screens don't use it: a function called with a component is a
// higher-order component there, not something to look inside.

// rnArgs is what a function was called with: a call's arguments, or a
// component's JSX element, whose attributes are its props.
type rnArgs struct {
	Mod   *ts.Module
	Nodes []*sitter.Node
	JSX   *sitter.Node
	From  int // the first of Nodes that counts, for `...rest`
}

// rnFree is a function's parameter (or a class's props) whose value depends on
// who calls it.
type rnFree struct {
	Mod  *ts.Module
	Fn   *sitter.Node
	Name string
}

const (
	rnMaxSteps   = 20000 // expressions followed for one name
	rnMaxChoices = 200   // names one expression can stand for
	rnMaxMap     = 30    // entries of a map read whole for a key that isn't known
)

// fresh runs f, then forgets the arguments of the calls it looked into.
func (r *rnEventReader) fresh(f func()) {
	saved := make(map[uintptr]rnArgs, len(r.args))
	for k, v := range r.args {
		saved[k] = v
	}
	r.free, r.steps, r.missing, r.spread = nil, 0, "", false
	f()
	r.args = saved
}

// remember keeps value's answer for n, unless it depends on the arguments a
// function was given or on the item of a loop.
func (r *rnEventReader) remember(n *sitter.Node, value func() (rnValue, bool)) (rnValue, bool) {
	id := n.Id()
	if v, ok := r.values[id]; ok {
		return v, true
	}
	before := r.depends
	v, ok := value()
	if ok && r.depends == before && v.Rest == nil {
		r.values[id] = v
	}
	return v, ok
}

// notInstalled notes that spec's package is a dependency of the app that isn't
// in node_modules, so what it exports can't be read.
func (r *rnEventReader) notInstalled(spec string) {
	if r == nil || strings.HasPrefix(spec, ".") {
		return
	}
	name, _ := splitPackage(spec)
	if _, ok := r.deps[name]; !ok {
		return
	}
	absent, known := r.absent[name]
	if !known {
		absent = r.x.nodeModule(name) == ""
		r.absent[name] = absent
	}
	if absent {
		r.missing = name
	}
}

// sdkMember is obj's property prop, obj being the SDK's module or one of its
// objects.
func sdkMember(obj rnValue, prop string) rnValue {
	switch {
	case obj.SDK != "*":
		obj.SDK += "." + prop
	case prop == "*":
	case prop == "default" || prop == "AppStorys":
		obj.SDK = "AppStorys"
	default: // import { Screen }
		obj.SDK = "AppStorys." + prop
	}
	obj.Name = prop
	return obj
}

// eventValue is value's part for events. done is false for what value reads.
func (x *rnIndex) eventValue(m *ts.Module, n *sitter.Node, hops int) (v rnValue, ok, done bool) {
	r := x.events
	if r.steps++; r.steps > rnMaxSteps {
		return rnValue{}, false, true
	}
	if len(caseLabels(m, n)) > 0 {
		return rnValue{Mod: m, Node: n}, true, true // each reads the labels
	}
	switch n.Kind() {
	case "subscript_expression":
		obj, index := n.ChildByFieldName("object"), n.ChildByFieldName("index")
		if keys, settled := x.names(m, index, hops+1); settled && len(keys) == 1 {
			v, ok = x.member(m, obj, keys[0], hops+1)
			return v, ok, true
		}
		return rnValue{Mod: m, Node: n}, true, true // each reads the entries
	case "undefined":
		return rnValue{Mod: m, Undef: true}, true, true
	case "identifier":
		if m.Text(n) == "undefined" {
			return rnValue{Mod: m, Undef: true}, true, true
		}
	case "this":
		for p := n.Parent(); p != nil; p = p.Parent() {
			if ts.IsClass(p) || p.Kind() == "object" && p.Id() != n.Id() {
				return rnValue{Mod: m, Node: p}, true, true
			}
		}
		return rnValue{}, false, true
	case "call_expression":
		if spec := ts.RequireSpec(n, m.Src) + ts.DynamicImportSpec(n, m.Src); spec != "" {
			v, ok = x.imported(m, ts.ImportRef{Spec: spec, Name: "*"}, hops+1)
			return v, ok, true
		}
		v, ok = x.callResult(m, n, hops)
		return v, ok, true
	}
	return rnValue{}, false, false
}

// eventScope looks for name in p, a node around its use: an argument passed to
// a function being followed, or a variable set more than once.
func (x *rnIndex) eventScope(p *sitter.Node, m *ts.Module, name string, site *sitter.Node, hops int) (v rnValue, ok, done bool) {
	r := x.events
	switch {
	case ts.IsFunction(p):
		if !slices.Contains(r.paramNames(m, p), name) {
			return rnValue{}, false, false
		}
		r.depends++
		if _, loop := x.bound[p.Id()][name]; loop {
			return rnValue{}, false, false
		}
		if a, known := r.args[p.Id()]; known {
			v, ok = x.param(m, p, name, a, hops+1)
			return v, ok, true
		}
		if v, ok = x.typed(m, paramNode(p, m, name)); ok {
			return v, true, true
		}
		r.free = append(r.free, rnFree{m, p, name})
		return rnValue{}, false, true
	case p.Kind() == "for_in_statement":
		left := p.ChildByFieldName("left")
		known, _ := ts.Bindings(left, m.Src)
		if !slices.ContainsFunc(known, func(b ts.Binding) bool { return b.Name == name }) {
			return rnValue{}, false, false
		}
		r.depends++
		if v, ok := x.bound[p.Id()][name]; ok {
			return v, v.Mod != nil, true
		}
		r.free = append(r.free, rnFree{m, p, name})
		return rnValue{}, false, true
	case p.Kind() == "statement_block":
		if !slices.Contains(r.blockNames(m, p), name) {
			return rnValue{}, false, false
		}
		if d := declarator(p, m, name); d != nil && len(r.reassigned(m, d, p, name)) > 0 {
			return rnValue{Mod: m, Node: d, Name: name}, true, true
		}
	}
	return rnValue{}, false, false
}

// paramNames are the names fn's parameters bind.
func (r *rnEventReader) paramNames(m *ts.Module, fn *sitter.Node) []string {
	names, known := r.scopes[fn.Id()]
	if !known {
		for _, p := range ts.Params(fn) {
			known, unknown := ts.Bindings(p, m.Src)
			for _, b := range known {
				names = append(names, b.Name)
			}
			names = append(names, unknown...)
		}
		r.scopes[fn.Id()] = names
	}
	return names
}

// blockNames are the variables and functions block itself declares.
func (r *rnEventReader) blockNames(m *ts.Module, block *sitter.Node) []string {
	names, known := r.scopes[block.Id()]
	if !known {
		for _, c := range ts.Children(block) {
			switch c.Kind() {
			case "function_declaration":
				names = append(names, m.Text(c.ChildByFieldName("name")))
			case "lexical_declaration", "variable_declaration":
				for _, d := range ts.Children(c) {
					known, unknown := ts.Bindings(d.ChildByFieldName("name"), m.Src)
					for _, b := range known {
						names = append(names, b.Name)
					}
					names = append(names, unknown...)
				}
			}
		}
		r.scopes[block.Id()] = names
	}
	return names
}

// declarator is block's own declaration of the variable name.
func declarator(block *sitter.Node, m *ts.Module, name string) *sitter.Node {
	for i := range block.NamedChildCount() {
		c := block.NamedChild(i)
		if c.Kind() != "lexical_declaration" && c.Kind() != "variable_declaration" {
			continue
		}
		for j := range c.NamedChildCount() {
			d := c.NamedChild(j)
			if id := d.ChildByFieldName("name"); id != nil && id.Kind() == "identifier" && m.Text(id) == name {
				return d
			}
		}
	}
	return nil
}

// reassigned is the function of that name, asked once for each declaration.
func (r *rnEventReader) reassigned(m *ts.Module, d, scope *sitter.Node, name string) []*sitter.Node {
	out, known := r.assigned[d.Id()]
	if !known {
		out = reassigned(m, d, scope, name)
		r.assigned[d.Id()] = out
	}
	return out
}

// reassigned are the values scope assigns to name, a `let` or `var` declared by d.
func reassigned(m *ts.Module, d, scope *sitter.Node, name string) []*sitter.Node {
	if d.Kind() != "variable_declarator" || d.Parent() == nil || d.Parent().ChildCount() == 0 || m.Text(d.Parent().Child(0)) == "const" {
		return nil
	}
	var out []*sitter.Node
	ts.Walk(scope, func(n *sitter.Node) bool {
		if n.Kind() == "assignment_expression" || n.Kind() == "augmented_assignment_expression" {
			if left := n.ChildByFieldName("left"); left != nil && left.Kind() == "identifier" && m.Text(left) == name {
				if n.Kind() == "assignment_expression" {
					out = append(out, n.ChildByFieldName("right"))
				} else {
					out = append(out, n) // `name += x`: a value no part of the source spells out
				}
			}
		}
		return true
	})
	return out
}

// rawParams are fn's parameters as written, with their types and defaults.
func rawParams(fn *sitter.Node) []*sitter.Node {
	if p := fn.ChildByFieldName("parameter"); p != nil {
		return []*sitter.Node{p}
	}
	ps := fn.ChildByFieldName("parameters")
	if ps == nil {
		return nil
	}
	return ts.Children(ps)
}

func paramNode(fn *sitter.Node, m *ts.Module, name string) *sitter.Node {
	for i, p := range ts.Params(fn) {
		if p.Kind() == "identifier" && m.Text(p) == name {
			return rawParams(fn)[i]
		}
	}
	return nil
}

// typed is the class n, a parameter, field or function, is declared to be.
func (x *rnIndex) typed(m *ts.Module, n *sitter.Node) (rnValue, bool) {
	if n == nil {
		return rnValue{}, false
	}
	t := n.ChildByFieldName("type")
	if t == nil {
		t = n.ChildByFieldName("return_type")
	}
	if t == nil {
		return rnValue{}, false
	}
	var name *sitter.Node
	ts.Walk(t, func(c *sitter.Node) bool {
		if c.Kind() == "type_identifier" && name == nil {
			name = c
		}
		return name == nil
	})
	if name == nil {
		return rnValue{}, false
	}
	free, missing := x.events.free, x.events.missing
	v, ok := x.local(m, m.Text(name), nil, 0)
	x.events.free, x.events.missing = free, missing
	return v, ok && v.Node != nil && ts.IsClass(v.Node)
}

// param is what fn's parameter name holds when fn is called with args.
func (x *rnIndex) param(m *ts.Module, fn *sitter.Node, name string, args rnArgs, hops int) (rnValue, bool) {
	for i, p := range rawParams(fn) {
		pattern, def := p, (*sitter.Node)(nil)
		if q := p.ChildByFieldName("pattern"); q != nil {
			pattern, def = q, p.ChildByFieldName("value")
		}
		src := func() (rnValue, bool) { return x.arg(args, i, hops+1) }
		if pattern.Kind() == "rest_pattern" {
			src = func() (rnValue, bool) {
				rest := args
				rest.From += i
				return rnValue{Mod: args.Mod, Node: pattern, Rest: &rest}, true
			}
			if inner := ts.Children(pattern); len(inner) == 1 {
				pattern = inner[0]
			}
		}
		if def != nil {
			src = x.orDefault(m, src, def, hops)
		}
		if v, ok, found := x.destructure(m, pattern, name, src, hops+1); found {
			return v, ok
		}
	}
	return rnValue{}, false
}

func (x *rnIndex) orDefault(m *ts.Module, src func() (rnValue, bool), def *sitter.Node, hops int) func() (rnValue, bool) {
	return func() (rnValue, bool) {
		if v, ok := src(); !ok || !v.Undef {
			return v, ok
		}
		return x.value(m, def, hops+1)
	}
}

// destructure is what name gets when pattern takes src apart.
func (x *rnIndex) destructure(m *ts.Module, pattern *sitter.Node, name string, src func() (rnValue, bool), hops int) (v rnValue, ok, found bool) {
	if pattern == nil || hops > rnMaxHops {
		return rnValue{}, false, false
	}
	prop := func(key string) func() (rnValue, bool) {
		return func() (rnValue, bool) {
			obj, ok := src()
			if !ok {
				return rnValue{}, false
			}
			return x.memberOf(obj, key, hops+1)
		}
	}
	switch pattern.Kind() {
	case "identifier", "shorthand_property_identifier_pattern":
		if m.Text(pattern) == name {
			v, ok = src()
			return v, ok, true
		}
	case "assignment_pattern", "object_assignment_pattern":
		left := pattern.ChildByFieldName("left")
		return x.destructure(m, left, name, x.orDefault(m, src, pattern.ChildByFieldName("right"), hops), hops+1)
	case "object_pattern":
		var taken []string
		for _, c := range ts.Children(pattern) {
			key, target := c, c
			switch c.Kind() {
			case "object_assignment_pattern":
				key = c.ChildByFieldName("left")
			case "pair_pattern":
				key, target = c.ChildByFieldName("key"), c.ChildByFieldName("value")
			case "rest_pattern":
				inner := ts.Children(c)
				if len(inner) != 1 {
					continue
				}
				rest := func() (rnValue, bool) {
					v, ok := src()
					v.Omit = append(slices.Clone(v.Omit), taken...)
					return v, ok
				}
				if v, ok, found = x.destructure(m, inner[0], name, rest, hops+1); found {
					return v, ok, true
				}
				continue
			}
			if key == nil || target == nil {
				continue
			}
			k := strings.Trim(m.Text(key), `'"`)
			taken = append(taken, k)
			if v, ok, found = x.destructure(m, target, name, prop(k), hops+1); found {
				return v, ok, true
			}
		}
	case "array_pattern":
		for i, c := range ts.Children(pattern) {
			cell := func() (rnValue, bool) {
				v, ok := src()
				if !ok || v.Node == nil || v.Node.Kind() != "array" {
					return rnValue{}, false
				}
				if cells := ts.Children(v.Node); i < len(cells) {
					return x.value(v.Mod, cells[i], hops+1)
				}
				return rnValue{Mod: v.Mod, Undef: true}, true
			}
			if v, ok, found = x.destructure(m, c, name, cell, hops+1); found {
				return v, ok, true
			}
		}
	}
	return rnValue{}, false, false
}

// arg is the i-th argument of a call.
func (x *rnIndex) arg(a rnArgs, i, hops int) (rnValue, bool) {
	if hops > rnMaxHops {
		return rnValue{}, false
	}
	if a.JSX != nil {
		if i == 0 {
			return rnValue{Mod: a.Mod, Node: a.JSX}, true
		}
		return rnValue{Mod: a.Mod, Undef: true}, true
	}
	i += a.From
	for j, n := range a.Nodes {
		if n.Kind() == "spread_element" {
			v, ok := x.value(a.Mod, n.NamedChild(0), hops+1)
			if ok && v.Rest != nil {
				return x.arg(*v.Rest, i-j, hops+1)
			}
			return rnValue{}, false
		}
		if j == i {
			return x.value(a.Mod, n, hops+1)
		}
	}
	return rnValue{Mod: a.Mod, Undef: true}, true
}

// callee is the app's function n calls. The function is given n's arguments
// until the name being read is settled.
func (x *rnIndex) callee(m *ts.Module, n *sitter.Node, hops int) (rnValue, bool) {
	f, ok := x.value(m, n.ChildByFieldName("function"), hops+1)
	if !ok || f.Node == nil || !ts.IsFunction(f.Node) {
		return f, false
	}
	if len(ts.Params(f.Node)) > 0 {
		x.events.depends++
	}
	x.events.args[f.Node.Id()] = rnArgs{Mod: m, Nodes: ts.CallArgs(n)}
	return f, true
}

func calleeName(m *ts.Module, n *sitter.Node) string {
	f := ts.Unwrap(n.ChildByFieldName("function"))
	if f == nil {
		return ""
	}
	if f.Kind() == "member_expression" {
		f = f.ChildByFieldName("property")
	}
	return m.Text(f)
}

// passThrough are calls that give back the function they're given.
var passThrough = []string{"useCallback", "useEvent", "useEffectEvent", "debounce", "throttle", "once", "memoize", "freeze"}

// callResult is what calling n gives: what the app's function returns, when it
// returns in one place. Otherwise it's n itself.
func (x *rnIndex) callResult(m *ts.Module, n *sitter.Node, hops int) (rnValue, bool) {
	args, self := ts.CallArgs(n), rnValue{Mod: m, Node: n}
	name := calleeName(m, n)
	switch {
	case len(args) > 0 && slices.Contains(passThrough, name):
		return x.value(m, args[0], hops+1)
	case name == "useMemo" && len(args) > 0 && ts.IsFunction(args[0]):
		if rets := ts.ReturnedExprs(args[0], m.Src); len(rets) == 1 {
			return x.value(m, rets[0], hops+1)
		}
		return self, true
	case name == "bind" && len(args) <= 1:
		if f := ts.Unwrap(n.ChildByFieldName("function")); f.Kind() == "member_expression" {
			return x.value(m, f.ChildByFieldName("object"), hops+1)
		}
	}
	free, missing := x.events.free, x.events.missing
	f, ok := x.callee(m, n, hops)
	if !ok {
		x.events.missing = missing // a library's function wouldn't be read anyway
		if len(x.events.free) > len(free) {
			return rnValue{}, false // a function passed in: its caller knows it
		}
		return self, true
	}
	rets := ts.ReturnedExprs(f.Node, f.Mod.Src)
	if len(rets) != 1 {
		return self, true
	}
	if v, ok := x.value(f.Mod, rets[0], hops+1); ok {
		return v, true
	}
	if v, ok := x.typed(f.Mod, f.Node); ok {
		x.events.free = free
		return v, true
	}
	return rnValue{}, false
}

// eventMember is memberOf's part for events.
func (x *rnIndex) eventMember(obj rnValue, prop string, hops int) (v rnValue, ok, done bool) {
	undef := rnValue{Mod: obj.Mod, Undef: true}
	switch {
	case obj.Undef, slices.Contains(obj.Omit, prop):
		return undef, true, true
	case obj.SDK != "":
		return sdkMember(obj, prop), true, true
	case obj.Node == nil:
		return rnValue{}, false, false
	}
	m, n := obj.Mod, obj.Node
	switch n.Kind() {
	case "jsx_opening_element", "jsx_self_closing_element":
		v, ok = x.attribute(m, n, prop, hops)
		return v, ok, true
	case "object":
		entries := ts.ObjectEntries(n, m.Src)
		unknown := false
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			if e.Key == prop {
				if e.Value.Kind() == "method_definition" {
					return rnValue{Mod: m, Node: e.Value, Name: prop}, true, true
				}
				v, ok = x.value(m, e.Value, hops+1)
				return v, ok, true
			}
			if e.Key == "" && e.KeyNode == nil {
				found := false
				all := x.each(m, e.Value, hops+1, func(s rnValue) {
					if found || s.Undef {
						return
					}
					if w, okW := x.memberOf(s, prop, hops+1); !okW {
						unknown = true
					} else if !w.Undef {
						v, found = w, true
					}
				})
				if found {
					return v, true, true
				}
				unknown = unknown || !all
			} else if e.Key == "" {
				unknown = true
			}
		}
		if unknown {
			return rnValue{}, false, true
		}
		return undef, true, true
	case "ternary_expression", "binary_expression", "variable_declarator", "call_expression", "subscript_expression":
		found := false
		x.each(m, n, hops+1, func(o rnValue) {
			if found || o.Undef || o.Node != nil && o.Node.Id() == n.Id() {
				return
			}
			if w, okW := x.memberOf(o, prop, hops+1); okW && !w.Undef {
				v, found = w, true
			}
		})
		return v, found, true
	}
	if !ts.IsClass(n) {
		return rnValue{}, false, false
	}
	if prop == "props" {
		x.events.depends++
		if a, known := x.events.args[n.Id()]; known && a.JSX != nil {
			return rnValue{Mod: a.Mod, Node: a.JSX}, true, true
		}
		x.events.free = append(x.events.free, rnFree{m, n, prop})
		return rnValue{}, false, true
	}
	if value := ts.ClassMember(n, m.Src, prop); value != nil {
		if value.Kind() == "method_definition" && value.ChildCount() > 0 && strings.Contains(m.Text(value)[:int(value.ChildByFieldName("name").StartByte()-value.StartByte())], "get ") {
			if rets := ts.ReturnedExprs(value, m.Src); len(rets) == 1 {
				v, ok = x.value(m, rets[0], hops+1)
				return v, ok, true
			}
		}
		if value.Kind() != "null" {
			return rnValue{}, false, false
		}
	}
	for _, c := range ts.Children(n.ChildByFieldName("body")) {
		if id := c.ChildByFieldName("name"); id != nil && m.Text(id) == prop {
			v, ok = x.typed(m, c)
			return v, ok, true
		}
	}
	for _, c := range ts.Children(n) { // class A extends B
		if c.Kind() != "class_heritage" {
			continue
		}
		var parent *sitter.Node
		ts.Walk(c, func(h *sitter.Node) bool {
			if h.Kind() == "extends_clause" {
				parent = h.ChildByFieldName("value")
			}
			return parent == nil
		})
		if base, okB := x.value(m, parent, hops+1); okB && base.Node != nil && ts.IsClass(base.Node) && base.Node.Id() != n.Id() {
			v, ok = x.memberOf(base, prop, hops+1)
			return v, ok, true
		}
	}
	return rnValue{}, false, true
}

// attribute is what el passes as the prop name.
func (x *rnIndex) attribute(m *ts.Module, el *sitter.Node, name string, hops int) (rnValue, bool) {
	attrs := ts.Children(el)
	for i := len(attrs) - 1; i >= 0; i-- { // a later one wins
		a := attrs[i]
		switch a.Kind() {
		case "jsx_attribute":
			parts := ts.Children(a)
			if len(parts) == 0 || m.Text(parts[0]) != name {
				continue
			}
			if len(parts) < 2 {
				return rnValue{Mod: m, Node: a}, true // <X event />
			}
			return x.value(m, parts[1], hops+1)
		case "jsx_expression": // {...props}
			inner := ts.Children(a)
			if len(inner) != 1 || inner[0].Kind() != "spread_element" {
				continue
			}
			free := len(x.events.free)
			v, ok := x.value(m, inner[0].NamedChild(0), hops+1)
			if ok && !v.Undef {
				v, ok = x.memberOf(v, name, hops+1)
			}
			if ok && !v.Undef {
				return v, true
			}
			if !ok && len(x.events.free) > free {
				x.events.spread = true
				return rnValue{}, false
			}
		}
	}
	return rnValue{Mod: m, Undef: true}, true
}

// each visits what n can stand for: both sides of a choice, every value a
// variable is given, whatever a function returns. It reports whether the source
// settles all of them. A value has to be read inside visit: the arguments of the
// calls it came through are replaced by the next one's.
func (x *rnIndex) each(m *ts.Module, n *sitter.Node, hops int, visit func(rnValue)) bool {
	n = ts.Unwrap(n)
	if n == nil || hops > rnMaxHops {
		return false
	}
	if x.events.steps++; x.events.steps > rnMaxSteps {
		return false
	}
	switch n.Kind() {
	case "ternary_expression":
		if cond := ts.Unwrap(n.ChildByFieldName("condition")); cond != nil && m.Text(cond) == m.Text(n.ChildByFieldName("consequence")) {
			return x.either(m, cond, n.ChildByFieldName("alternative"), hops, visit) // `id ? id : 'box'`
		}
		if yes, no := x.truth(m, n.ChildByFieldName("condition"), hops); yes || no {
			side := "consequence"
			if no {
				side = "alternative"
			}
			return x.each(m, n.ChildByFieldName(side), hops+1, visit)
		}
		a := x.each(m, n.ChildByFieldName("consequence"), hops+1, visit)
		b := x.each(m, n.ChildByFieldName("alternative"), hops+1, visit)
		return a && b
	case "binary_expression":
		switch op := n.ChildByFieldName("operator"); m.Text(op) {
		case "&&":
			return x.each(m, n.ChildByFieldName("right"), hops+1, visit)
		case "||", "??":
			return x.either(m, n.ChildByFieldName("left"), n.ChildByFieldName("right"), hops, visit)
		}
	case "variable_declarator":
		all := true
		if init := n.ChildByFieldName("value"); init != nil {
			all = x.each(m, init, hops+1, visit)
		}
		scope := n.Parent().Parent()
		if scope.Kind() == "export_statement" {
			scope = scope.Parent()
		}
		for _, v := range x.events.reassigned(m, n, scope, m.Text(n.ChildByFieldName("name"))) {
			if v == nil || v.Kind() == "augmented_assignment_expression" {
				all = false
				continue
			}
			all = x.each(m, v, hops+1, visit) && all
		}
		return all
	case "call_expression":
		missing := x.events.missing
		f, ok := x.callee(m, n, hops+1)
		if !ok {
			x.events.missing = missing
		}
		if ok {
			rets := ts.ReturnedExprs(f.Node, f.Mod.Src)
			if len(rets) == 0 {
				visit(rnValue{Mod: f.Mod, Undef: true})
			}
			all := true
			for _, r := range rets {
				x.events.args[f.Node.Id()] = rnArgs{Mod: m, Nodes: ts.CallArgs(n)}
				all = x.each(f.Mod, r, hops+1, visit) && all
			}
			return all
		}
		if calleeName(m, n) == "useMemo" {
			if args := ts.CallArgs(n); len(args) > 0 && ts.IsFunction(args[0]) {
				all := true
				for _, r := range ts.ReturnedExprs(args[0], m.Src) {
					all = x.each(m, r, hops+1, visit) && all
				}
				return all
			}
		}
	case "subscript_expression":
		return x.eachEntry(m, n, hops, visit)
	}
	if labels := caseLabels(m, n); len(labels) > 0 {
		all := true
		for _, l := range labels {
			all = x.each(m, l, hops+1, visit) && all
		}
		return all
	}
	v, ok := x.value(m, n, hops+1)
	if !ok {
		return false
	}
	if v.Node != nil && v.Node.Id() != n.Id() {
		switch v.Node.Kind() {
		case "ternary_expression", "binary_expression", "variable_declarator", "call_expression", "subscript_expression", "member_expression", "identifier":
			return x.each(v.Mod, v.Node, hops+1, visit)
		}
	}
	visit(v)
	return true
}

// truth is whether a condition that is just a name always holds, or never does:
// whether the caller passed it.
func (x *rnIndex) truth(m *ts.Module, n *sitter.Node, hops int) (yes, no bool) {
	n = ts.Unwrap(n)
	if n == nil || n.Kind() != "identifier" && n.Kind() != "member_expression" {
		return false, false
	}
	free, missing, spread := x.events.free, x.events.missing, x.events.spread
	yes, no = true, true
	all := x.each(m, n, hops+1, func(v rnValue) {
		switch {
		case v.Undef || v.Node != nil && (v.Node.Kind() == "null" || v.Node.Kind() == "false"):
			yes = false
		case v.Node != nil && (ts.IsFunction(v.Node) || v.Node.Kind() == "true" || v.Node.Kind() == "object" || v.Node.Kind() == "string" && unescaped(v.Mod, v.Node) != ""):
			no = false
		default:
			yes, no = false, false
		}
	})
	x.events.free, x.events.missing, x.events.spread = free, missing, spread
	return all && yes && !no, all && no && !yes
}

// either visits left's values, and right's when left can be nothing.
func (x *rnIndex) either(m *ts.Module, left, right *sitter.Node, hops int, visit func(rnValue)) bool {
	nothing, some := false, false
	settled := x.each(m, left, hops+1, func(v rnValue) {
		if v.Undef || v.Node != nil && v.Node.Kind() == "null" {
			nothing = true
			return
		}
		some = true
		visit(v)
	})
	if settled && some && !nothing {
		return true
	}
	return x.each(m, right, hops+1, visit) && settled
}

// eachEntry visits what M[key] can be: the entries of the keys key can be, or,
// when only a part of it is known, those that fit.
func (x *rnIndex) eachEntry(m *ts.Module, n *sitter.Node, hops int, visit func(rnValue)) bool {
	obj, index := n.ChildByFieldName("object"), n.ChildByFieldName("index")
	free := len(x.events.free)
	keys, settled := x.names(m, index, hops+1)
	if settled {
		all := true
		for _, k := range keys {
			v, ok := x.member(m, obj, k, hops+1)
			if ok {
				visit(v)
			}
			all = all && ok
		}
		return all && len(keys) > 0
	}
	if len(x.events.free) > free && !x.events.last {
		return false // its callers know the key
	}
	o, ok := x.value(m, obj, hops+1)
	if !ok || o.Key != "" || o.Undef || o.SDK != "" {
		return false
	}
	entries, ok := x.entries(o, "entries", hops+1)
	if !ok {
		return false
	}
	pattern := x.keyPattern(m, index, hops)
	if pattern != nil {
		entries = slices.DeleteFunc(entries, func(e rnItem) bool { return e.key != nil && !pattern.MatchString(e.key.Key) })
	}
	if len(entries) > rnMaxMap {
		return false
	}
	some := false
	for _, e := range entries {
		if e.Mod == nil {
			return false
		}
		some = true
		visit(e.rnValue)
	}
	return some
}

// keyPattern matches the keys a template with runtime parts can make, when
// enough of it is known to tell them from the others.
func (x *rnIndex) keyPattern(m *ts.Module, n *sitter.Node, hops int) *regexp.Regexp {
	n = ts.Unwrap(n)
	if n == nil || n.Kind() != "template_string" {
		return nil
	}
	pattern, known := "", 0
	for _, c := range ts.Children(n) {
		if c.Kind() != "template_substitution" {
			known += len(m.Text(c))
			pattern += regexp.QuoteMeta(m.Text(c))
			continue
		}
		var parts []string
		vals, ok := x.names(m, c.NamedChild(0), hops+1)
		for _, v := range vals {
			parts = append(parts, regexp.QuoteMeta(v))
		}
		if !ok || len(parts) == 0 {
			parts = []string{".*"}
		}
		pattern += "(?:" + strings.Join(parts, "|") + ")"
	}
	if known < 3 {
		return nil
	}
	return regexp.MustCompile("^" + pattern + "$")
}

// caseLabels are what n equals where it's used, inside `switch (n) { case ... }`.
func caseLabels(m *ts.Module, n *sitter.Node) []*sitter.Node {
	if n.Kind() != "member_expression" && n.Kind() != "identifier" {
		return nil
	}
	text := m.Text(n)
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Kind() != "switch_case" {
			continue
		}
		sw := p.Parent().Parent()
		if value := p.ChildByFieldName("value"); value != nil && value.StartByte() <= n.StartByte() && n.EndByte() <= value.EndByte() {
			continue
		}
		if v := ts.Unwrap(sw.ChildByFieldName("value")); v == nil || m.Text(v) != text {
			continue
		}
		out := []*sitter.Node{p.ChildByFieldName("value")}
		for q := p.PrevNamedSibling(); q != nil; q = q.PrevNamedSibling() { // case a: case b:
			if q.Kind() == "comment" {
				continue
			}
			if q.Kind() != "switch_case" || q.ChildByFieldName("body") != nil {
				break
			}
			out = append(out, q.ChildByFieldName("value"))
		}
		return out
	}
	return nil
}

// names are the strings n can stand for, and whether that's all of them. A
// value that is undefined, null or false is no name.
func (x *rnIndex) names(m *ts.Module, n *sitter.Node, hops int) ([]string, bool) {
	var out []string
	settled := true
	add := func(vals []string, ok bool) {
		settled = settled && ok
		for _, v := range vals {
			if !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	all := x.each(m, n, hops+1, func(v rnValue) { add(x.text(v, hops+1)) })
	if len(out) > rnMaxChoices {
		return nil, false
	}
	return out, all && settled
}

// text is names for a value already followed.
func (x *rnIndex) text(v rnValue, hops int) ([]string, bool) {
	switch {
	case v.Key != "":
		return []string{v.Key}, true
	case v.Undef:
		return nil, true
	case v.Node == nil || v.SDK != "" || v.Rest != nil || hops > rnMaxHops:
		return nil, false
	}
	m, n := v.Mod, v.Node
	switch n.Kind() {
	case "null", "false":
		return nil, true
	case "string":
		return []string{unescaped(m, n)}, true
	case "template_string":
		out := []string{""}
		for _, c := range ts.Children(n) {
			part, ok := []string{unescape(m.Text(c))}, true
			if c.Kind() == "template_substitution" {
				if part, ok = x.names(m, c.NamedChild(0), hops+1); !ok {
					return nil, false
				}
			}
			if out = product(out, part); out == nil {
				return nil, false
			}
		}
		return out, true
	case "binary_expression":
		if m.Text(n.ChildByFieldName("operator")) != "+" {
			return nil, false
		}
		a, okA := x.names(m, n.ChildByFieldName("left"), hops+1)
		b, okB := x.names(m, n.ChildByFieldName("right"), hops+1)
		if out := product(a, b); okA && okB && out != nil {
			return out, true
		}
	case "call_expression":
		return x.callText(m, n, hops)
	case "member_expression":
		if t := x.actionType(m, n.ChildByFieldName("object"), hops); t != nil && m.Text(n.ChildByFieldName("property")) == "type" {
			return x.names(t.Mod, t.Node, hops+1)
		}
	}
	return nil, false
}

// callText is the string a call outside the app's own source gives, for those
// whose result its arguments settle.
func (x *rnIndex) callText(m *ts.Module, n *sitter.Node, hops int) ([]string, bool) {
	name, args := calleeName(m, n), ts.CallArgs(n)
	f := ts.Unwrap(n.ChildByFieldName("function"))
	switch {
	case name == "String" && len(args) == 1:
		return x.names(m, args[0], hops+1)
	case name == "getType" && len(args) == 1: // typesafe-actions
		if t := x.actionType(m, args[0], hops); t != nil {
			return x.names(t.Mod, t.Node, hops+1)
		}
	case f.Kind() == "member_expression":
		var change func(string) string
		switch name {
		case "toLowerCase":
			change = strings.ToLower
		case "toUpperCase":
			change = strings.ToUpper
		case "trim":
			change = strings.TrimSpace
		case "toString":
			change = func(s string) string { return s }
		case "replace", "replaceAll":
			if len(args) != 2 || args[0].Kind() != "string" || args[1].Kind() != "string" {
				return nil, false
			}
			n := 1
			if name == "replaceAll" {
				n = -1
			}
			change = func(s string) string { return strings.Replace(s, unescaped(m, args[0]), unescaped(m, args[1]), n) }
		default:
			return nil, false
		}
		vals, ok := x.names(m, f.ChildByFieldName("object"), hops+1)
		for i := range vals {
			vals[i] = change(vals[i])
		}
		return vals, ok
	}
	return nil, false
}

var asyncActions = []string{"request", "success", "failure", "cancel"}

// actionType is the type a Redux action creator n makes: createAction('T'), or
// createAsyncAction('T', 'U', 'V').request and its other parts.
func (x *rnIndex) actionType(m *ts.Module, n *sitter.Node, hops int) *rnValue {
	part := -1
	creator := func(v rnValue) *rnValue {
		c := v.Node
		for c != nil && c.Kind() == "call_expression" && ts.Unwrap(c.ChildByFieldName("function")).Kind() == "call_expression" {
			c = ts.Unwrap(c.ChildByFieldName("function")) // createStandardAction('T')<P>()
		}
		if c == nil || c.Kind() != "call_expression" {
			return nil
		}
		args, i := ts.CallArgs(c), 0
		switch calleeName(v.Mod, c) {
		case "createAsyncAction":
			i = part
		case "createAction", "createStandardAction", "createCustomAction":
		default:
			return nil
		}
		if i < 0 || i >= len(args) {
			return nil
		}
		return &rnValue{Mod: v.Mod, Node: args[i]}
	}
	n = ts.Unwrap(n)
	if n == nil {
		return nil
	}
	free := x.events.free
	defer func() { x.events.free = free }()
	if n.Kind() == "member_expression" {
		if part = slices.Index(asyncActions, m.Text(n.ChildByFieldName("property"))); part >= 0 {
			if v, ok := x.value(m, n.ChildByFieldName("object"), hops+1); ok {
				if t := creator(v); t != nil {
					return t
				}
			}
		}
	}
	if v, ok := x.value(m, n, hops+1); ok {
		return creator(v)
	}
	return nil
}

func product(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 || len(a)*len(b) > rnMaxChoices {
		return nil
	}
	out := make([]string, 0, len(a)*len(b))
	for _, p := range a {
		for _, q := range b {
			out = append(out, p+q)
		}
	}
	return out
}

func unescaped(m *ts.Module, n *sitter.Node) string {
	s := m.Text(n)
	return unescape(s[1 : len(s)-1])
}

var escape = regexp.MustCompile(`\\(u\{[0-9a-fA-F]+\}|u[0-9a-fA-F]{4}|x[0-9a-fA-F]{2}|[\s\S])`)

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	return escape.ReplaceAllStringFunc(s, func(e string) string {
		switch c := e[1]; {
		case (c == 'u' || c == 'x') && len(e) > 2:
			code := 0
			for _, h := range strings.ToLower(strings.Trim(e[2:], "{}")) {
				code = code*16 + strings.IndexRune("0123456789abcdef", h)
			}
			return string(rune(code))
		case c == 'n':
			return "\n"
		case c == 't':
			return "\t"
		case c == 'r':
			return "\r"
		case c == '\n':
			return ""
		}
		return e[1:]
	})
}

// properties reads the properties n can hold into out, without those in omit.
// It reports whether the source settles all their keys.
func (x *rnIndex) properties(m *ts.Module, n *sitter.Node, omit []string, out map[string]extract.PropType, hops int) bool {
	settled := true
	all := x.each(m, n, hops+1, func(v rnValue) {
		if v.Undef || v.Node != nil && (v.Node.Kind() == "null" || v.Node.Kind() == "false") {
			return
		}
		if v.Node == nil || v.Node.Kind() != "object" {
			settled = false
			return
		}
		skip := append(slices.Clone(omit), v.Omit...)
		for _, e := range ts.ObjectEntries(v.Node, v.Mod.Src) {
			if e.KeyNode != nil { // [Props.ID]: id
				if key, ok := x.names(v.Mod, e.KeyNode, hops+1); ok && len(key) == 1 {
					e.Key = key[0]
				} else {
					e.Key, settled = "["+shownSource(v.Mod, e.KeyNode, nil)+"]", false
				}
			}
			switch {
			case e.Key != "":
				if slices.Contains(skip, e.Key) {
					continue
				}
				t := x.propType(v.Mod, e.Value, hops+1)
				if prev, ok := out[e.Key]; ok && prev != t {
					t = extract.PropDynamic
				}
				out[e.Key] = t
			default:
				settled = x.properties(v.Mod, e.Value, skip, out, hops+1) && settled
			}
		}
	})
	return all && settled
}

// propType is the one type n always has, or dynamic.
func (x *rnIndex) propType(m *ts.Module, n *sitter.Node, hops int) extract.PropType {
	var types []extract.PropType
	free := x.events.free
	all := x.each(m, n, hops+1, func(v rnValue) {
		t := extract.PropDynamic
		if v.Key != "" {
			t = extract.PropString
		} else if v.Node != nil && v.SDK == "" {
			t = nodeType(v.Mod, v.Node)
		}
		if !slices.Contains(types, t) {
			types = append(types, t)
		}
	})
	x.events.free = free
	if !all || len(types) != 1 {
		return extract.PropDynamic
	}
	return types[0]
}

func nodeType(m *ts.Module, n *sitter.Node) extract.PropType {
	switch n.Kind() {
	case "template_string":
		return extract.PropString
	case "unary_expression":
		switch m.Text(n.ChildByFieldName("operator")) {
		case "!":
			return extract.PropBool
		case "-", "+":
			return extract.PropNumber
		}
	case "binary_expression":
		switch m.Text(n.ChildByFieldName("operator")) {
		case "===", "!==", "==", "!=", "<", ">", "<=", ">=", "in", "instanceof":
			return extract.PropBool
		}
	}
	return ts.LiteralReader{}.PropType(n)
}
