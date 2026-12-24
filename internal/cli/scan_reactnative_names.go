package cli

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// rnScanNeedles are texts at least one of which is in any file that has a call
// sm can match: the SDK's name or an alias of it, one of the app's declared
// helpers, or the appstorys= tag attribute.
func rnScanNeedles(sm *symbols.Map, cfg config.Config) []string {
	out := append([]string{"appstorys"}, sm.Receivers...)
	out = append(out, cfg.Receivers...)
	for _, w := range cfg.Wrappers {
		if w.Method != "" {
			out = append(out, w.Method)
		} else if parts := strings.Split(w.Name, "."); w.Name != "" {
			out = append(out, parts[len(parts)-1])
		}
	}
	for _, t := range cfg.Screens.Trackers {
		out = append(out, t.Widget)
	}
	return out
}

// resolveReactNativeNames settles, from source, the names of screen and event
// calls whose name argument isn't a literal: a constant, an enum member, or a
// property of a constant object or class instance, in this file, another of the
// app's, or another package of its workspace. A `cond ? 'a' : 'b'` name is two
// calls. A helper whose name_arg has a path (`0.action`) sends an object: the
// name is that property, of an object literal or of what a function called there
// returns, and its other properties are the event's.
//
// Anything else stays dynamic, with its source text in NameExpr.
func resolveReactNativeNames(root string, sites []extract.CallSite, cfg config.Config) ([]extract.CallSite, error) {
	paths := map[string]string{}
	for _, w := range cfg.Wrappers {
		if w.NameArg.Path == "" {
			continue
		}
		if w.Name != "" {
			paths[w.Name] = w.NameArg.Path
		}
		for _, r := range w.Receivers {
			paths[strings.TrimSpace(r)+"."+w.Method] = w.NameArg.Path
		}
	}
	var x *rnIndex
	out := make([]extract.CallSite, 0, len(sites))
	for _, s := range sites {
		if !s.Dynamic || s.NameExpr == "" || (s.Kind != "event" && s.Kind != "screen") {
			out = append(out, s)
			continue
		}
		if x == nil {
			var err error
			if x, err = newRNIndex(root); err != nil {
				return nil, err
			}
			defer x.close()
		}
		m := x.module(s.File)
		if m == nil {
			out = append(out, s)
			continue
		}
		expr := exprIn(callAt(m, s), m, s.NameExpr)
		var names []string
		if p := paths[s.Via]; p != "" && s.Kind == "event" {
			names, s.Properties = x.objectEvent(m, expr, p)
		} else if expr != nil {
			names = x.stringValues(m, expr, 0)
		}
		if len(names) == 0 {
			out = append(out, s)
			continue
		}
		for _, name := range names {
			r := s
			r.Name, r.Dynamic, r.ResolvedFrom = name, false, s.NameExpr
			if len(r.ResolvedFrom) > 80 || strings.Contains(r.ResolvedFrom, "\n") {
				r.ResolvedFrom = "the object passed to " + s.Via
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// exprIn is the argument of call written as text.
func exprIn(call *sitter.Node, m *ts.Module, text string) *sitter.Node {
	var found *sitter.Node
	ts.Walk(call, func(n *sitter.Node) bool {
		if found == nil && n.IsNamed() && n.Kind() != "arguments" && strings.TrimSpace(m.Text(n)) == text && n.Id() != call.Id() {
			found = n
		}
		return found == nil
	})
	return found
}

// objectEvent reads an event sent as an object: the name under key, and the
// other properties' types.
func (x *rnIndex) objectEvent(m *ts.Module, n *sitter.Node, key string) ([]string, map[string]extract.PropType) {
	if n == nil {
		return nil, nil
	}
	v, ok := x.value(m, n, 0)
	if !ok || v.Node == nil {
		return nil, nil
	}
	if v.Node.Kind() == "call_expression" { // trackEvent(tracks.tapped(id))
		f, ok := x.value(v.Mod, v.Node.ChildByFieldName("function"), 0)
		if !ok || f.Node == nil || !ts.IsFunction(f.Node) {
			return nil, nil
		}
		rets := ts.ReturnedExprs(f.Node, f.Mod.Src)
		if len(rets) != 1 {
			return nil, nil
		}
		if v, ok = x.value(f.Mod, rets[0], 0); !ok || v.Node == nil {
			return nil, nil
		}
	}
	name, ok := x.memberExpr(v, key)
	if !ok {
		return nil, nil
	}
	names := x.stringValues(name.Mod, name.Node, 0)
	if names == nil {
		return nil, nil
	}
	props := map[string]extract.PropType{}
	for _, e := range ts.ObjectEntries(v.Node, v.Mod.Src) {
		if e.Key != "" && e.Key != key {
			props[e.Key] = ts.LiteralReader{}.PropType(ts.Unwrap(e.Value))
		}
	}
	return names, props
}

// memberExpr is the unresolved expression of obj's own property key.
func (x *rnIndex) memberExpr(obj rnValue, key string) (rnValue, bool) {
	if e, ok := ts.Property(obj.Node, obj.Mod.Src, key); ok {
		return rnValue{Mod: obj.Mod, Node: e}, true
	}
	return x.memberOf(obj, key, 0)
}
