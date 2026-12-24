package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/dart"
	"github.com/appversal/appstorys-cli/internal/parse"
)

// resolveFlutterNames determines, from source, the names of screen and event
// calls whose name argument isn't a literal, where the source settles them:
//
//   - A constant: `event: ShopEvents.checkout` where `static const checkout =
//     'checkout_started'`, or a top-level `const kLogin = 'login'`.
//   - A one-hop helper: a function or static method whose parameter is passed
//     straight to `event:` (`Analytics.log(name, props)` calling
//     `trackEvents(event: name, metadata: props)`). Each call of the helper
//     becomes an event call site at the caller, with the name and
//     properties read there; the helper's own call is dropped once it has
//     callers. Instance methods (`analytics.log(...)`) aren't followed: the
//     receiver's class isn't known from the call.
//
// Anything else stays dynamic, with its source text in NameExpr.
func resolveFlutterNames(root string, files []string, sites []extract.CallSite, cfg config.Config) ([]extract.CallSite, error) {
	needed := len(cfg.Events.Classes) > 0
	for _, s := range sites {
		if s.Dynamic && (s.Kind == "event" || s.Kind == "screen") {
			needed = true
			break
		}
	}
	if !needed {
		return sites, nil
	}

	type parsed struct {
		rel   string
		src   []byte
		tree  *sitter.Tree
		calls []extract.CallExpr
	}
	pool, err := parse.NewPool(dart.Language(), 0)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	var all []parsed
	defer func() {
		for _, p := range all {
			p.tree.Close()
		}
	}()
	consts := map[string]string{}
	ambiguous := map[string]bool{}
	params := map[string]map[string][]dart.Param{} // file → enclosing → params
	var superCalls []fileSuperCall
	for _, rel := range files {
		if filepath.Ext(rel) != ".dart" {
			continue
		}
		src, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		tree, err := pool.Parse(context.Background(), src)
		if err != nil {
			return nil, fmt.Errorf("parsing %s: %w", rel, err)
		}
		all = append(all, parsed{rel: rel, src: src, tree: tree, calls: dart.Extract(tree, src)})
		for k, v := range dart.StringConstants(tree, src) {
			if old, ok := consts[k]; ok && old != v {
				ambiguous[k] = true // two files declare it differently
			}
			consts[k] = v
		}
		params[rel] = dart.FunctionParams(tree, src)
		for _, sc := range dart.SuperCalls(tree, src) {
			superCalls = append(superCalls, fileSuperCall{rel, src, sc})
		}
	}
	lookup := func(expr, enclosing string) (string, bool) {
		if expr == "" {
			return "", false
		}
		keys := []string{expr}
		if cls, _, ok := strings.Cut(enclosing, "."); ok && !strings.Contains(expr, ".") {
			keys = append(keys, cls+"."+expr) // a bare name inside its own class
		}
		for _, k := range keys {
			if v, ok := consts[k]; ok && !ambiguous[k] {
				return v, true
			}
		}
		return "", false
	}

	// Constants.
	for i := range sites {
		s := &sites[i]
		if !s.Dynamic || (s.Kind != "event" && s.Kind != "screen") {
			continue
		}
		if v, ok := lookup(s.NameExpr, s.Enclosing); ok {
			s.Name, s.Dynamic, s.ResolvedFrom = v, false, s.NameExpr
		}
	}

	lr := dart.LiteralReader{}

	// Event classes: subclasses of a declared base pass the event name to its
	// constructor.
	sites = append(sites, eventClassSites(cfg.Events.Classes, superCalls, lookup, lr)...)

	// One-hop helpers.
	var out []extract.CallSite
	for _, s := range sites {
		if s.Kind != "event" || !s.Dynamic || s.Enclosing == "" || strings.ContainsAny(s.NameExpr, ".( ") {
			out = append(out, s)
			continue
		}
		ps := params[s.File][s.Enclosing]
		nameAt := paramIndex(ps, s.NameExpr)
		if nameAt < 0 {
			out = append(out, s)
			continue
		}
		propsAt := paramIndex(ps, s.PropsExpr)
		cls, method, isMethod := strings.Cut(s.Enclosing, ".")
		var forwarded []extract.CallSite
		for _, p := range all {
			for _, c := range p.calls {
				// A static call Class.method(...), or a top-level fn(...).
				if isMethod && !(len(c.Parts) == 2 && c.Parts[0] == cls && c.Parts[1] == method) {
					continue
				}
				if !isMethod && !(len(c.Parts) == 1 && c.Parts[0] == s.Enclosing) {
					continue
				}
				site := extract.CallSite{
					Kind: "event", File: p.rel, Enclosing: c.Enclosing, Via: s.Enclosing,
					Platform: s.Platform, ResolvedFrom: s.Enclosing,
				}
				if c.Node != nil {
					pos := c.Node.StartPosition()
					site.Line, site.Col = int(pos.Row)+1, int(pos.Column)+1
				}
				if arg, ok := argFor(c.Args, ps, nameAt); ok {
					if text, lit := lr.StringLiteral(arg.Node, p.src); lit {
						site.Name = text
					} else if v, ok := lookup(arg.Text, c.Enclosing); ok {
						site.Name = v
						site.ResolvedFrom = arg.Text + " via " + s.Enclosing
					} else {
						site.Dynamic, site.NameExpr, site.ResolvedFrom = true, arg.Text, ""
					}
				} else {
					site.Dynamic, site.ResolvedFrom = true, ""
				}
				if propsAt >= 0 {
					if arg, ok := argFor(c.Args, ps, propsAt); ok {
						if entries := lr.MapEntries(arg.Node, p.src); entries != nil {
							site.Properties = make(map[string]extract.PropType, len(entries))
							for _, e := range entries {
								site.Properties[e.Key] = lr.PropType(e.Value)
							}
						}
					}
				}
				forwarded = append(forwarded, site)
			}
		}
		if len(forwarded) == 0 {
			out = append(out, s) // no callers found: the helper's call stays as it is
			continue
		}
		out = append(out, forwarded...)
	}
	return out, nil
}

// paramIndex is the position of the parameter named name, or -1.
func paramIndex(ps []dart.Param, name string) int {
	for i, p := range ps {
		if p.Name == name {
			return i
		}
	}
	return -1
}

// argFor finds the argument a call passes for parameter ps[i]: by name for a
// named parameter, else by position among the call's positional arguments.
func argFor(args []extract.Arg, ps []dart.Param, i int) (extract.Arg, bool) {
	if ps[i].Named {
		for _, a := range args {
			if a.Name == ps[i].Name {
				return a, true
			}
		}
		return extract.Arg{}, false
	}
	pos := 0
	for j := 0; j < i; j++ {
		if !ps[j].Named {
			pos++
		}
	}
	n := 0
	for _, a := range args {
		if a.Name != "" {
			continue
		}
		if n == pos {
			return a, true
		}
		n++
	}
	return extract.Arg{}, false
}

type fileSuperCall struct {
	file string
	src  []byte
	dart.SuperCall
}

// classArg is where a class's constructor takes the event name (or
// properties): a position among positional arguments, or a parameter name.
type classArg struct {
	pos   int
	named string
	set   bool
}

func classArgFrom(a config.ArgSpec) classArg {
	if a.Position != nil {
		return classArg{pos: *a.Position, set: true}
	}
	return classArg{named: a.Named, set: a.Named != ""}
}

func (c classArg) find(args []extract.Arg) (extract.Arg, bool) {
	if !c.set {
		return extract.Arg{}, false
	}
	n := 0
	for _, a := range args {
		if c.named != "" {
			if a.Name == c.named {
				return a, true
			}
			continue
		}
		if a.Name != "" {
			continue
		}
		if n == c.pos {
			return a, true
		}
		n++
	}
	return extract.Arg{}, false
}

// forParam is where the constructor takes parameter p.
func forParam(params []dart.Param, p string) classArg {
	pos := 0
	for _, q := range params {
		if q.Name == p {
			if q.Named {
				return classArg{named: p, set: true}
			}
			return classArg{pos: pos, set: true}
		}
		if !q.Named {
			pos++
		}
	}
	return classArg{}
}

// eventClassSites finds the events declared as classes. For each declared
// base, a subclass constructor that passes a literal (or constant) name to
// super is an event, at that constructor. A subclass that passes one of its
// own parameters through (`NTGEvent({required String name}) : super(name)`)
// becomes a base itself, for its own subclasses, to any depth.
func eventClassSites(bases []config.EventClassConfig, calls []fileSuperCall, lookup func(expr, enclosing string) (string, bool), lr dart.LiteralReader) []extract.CallSite {
	type spec struct {
		name, props classArg
		root        string
	}
	specs := map[string]spec{}
	for _, b := range bases {
		sp := spec{name: classArgFrom(b.NameArg), root: b.Base}
		if b.PropsArg != nil {
			sp.props = classArgFrom(*b.PropsArg)
		}
		specs[b.Base] = sp
	}
	var out []extract.CallSite
	done := map[int]bool{}
	for changed := true; changed; {
		changed = false
		for i, c := range calls {
			sp, ok := specs[c.Superclass]
			if !ok || done[i] {
				continue
			}
			arg, ok := sp.name.find(c.Args)
			if !ok {
				continue
			}
			name, isName := lr.StringLiteral(arg.Node, c.src)
			if !isName {
				name, isName = lookup(arg.Text, c.Class+".")
			}
			if isName {
				done[i] = true
				site := extract.CallSite{
					Kind: "event", Name: name, File: c.file, Line: c.Line, Col: 1,
					Enclosing: c.Class, Via: sp.root, Platform: "flutter",
					ResolvedFrom: c.Class + " (" + sp.root + ")",
				}
				if parg, ok := sp.props.find(c.Args); ok {
					if entries := lr.MapEntries(parg.Node, c.src); entries != nil {
						site.Properties = make(map[string]extract.PropType, len(entries))
						for _, e := range entries {
							site.Properties[e.Key] = lr.PropType(e.Value)
						}
					}
				}
				out = append(out, site)
				continue
			}
			// The name is one of this constructor's parameters: the class
			// passes it through, so its subclasses name the events.
			if fp := forParam(c.Params, strings.TrimPrefix(arg.Text, "this.")); fp.set {
				if _, known := specs[c.Class]; !known {
					next := spec{name: fp, root: sp.root}
					if parg, ok := sp.props.find(c.Args); ok {
						next.props = forParam(c.Params, parg.Text)
					}
					specs[c.Class] = next
					changed = true
				}
				done[i] = true
			}
		}
	}
	return out
}
