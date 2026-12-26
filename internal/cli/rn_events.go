package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// rnMaxHelpers bounds the helpers an event's name is followed out through.
const rnMaxHelpers = 8

// rnEventReader finds a React Native app's SDK calls, whatever name the SDK goes
// by in a file, and the events sent through the app's own helpers: a call whose
// name is a parameter is read once for each call of the function around it.
type rnEventReader struct {
	x        *rnIndex
	cfg      config.Config
	files    []string
	deps     map[string]string          // package.json's, with their versions
	absent   map[string]bool            // those not in node_modules, of the ones looked up
	assigned map[uintptr][]*sitter.Node // reassigned's answers, by declaration
	scopes   map[uintptr][]string       // the names a function's parameters or a block declare
	values   map[uintptr]rnValue        // see remember
	depends  int                        // grows whenever a value turns out to depend on a caller or a loop
	helpers  map[string]bool            // functions and methods declared under wrappers
	contents map[string]string

	// State of the name being read; see fresh.
	args    map[uintptr]rnArgs
	free    []rnFree
	steps   int
	missing string // a dependency its value is in that isn't installed
	spread  bool   // it came through {...props} that didn't settle it
	last    bool   // no caller can settle it: take what the source allows

	callers map[uintptr][]rnCall // the calls read so far, by the function called
	loose   map[string][]rnCall  // calls of something the source doesn't settle, by name
	others  map[string][]rnCall  // calls of the app's own functions and workspace packages, by name
	indexed map[string]bool      // files in callers and loose

	unread        map[string]*rnUnreadHelper // the helpers explain found calls of, by what stands for their Fix
	declaredCalls map[uintptr]bool           // the calls that wrappers declares
	unnamed       map[uintptr]bool           // the helpers with an event that no entry can name
}

// rnUnreadHelper is a helper whose calls the source doesn't settle, and all it sends.
// Its events are read one by one, so its Fix waits until they all are.
type rnUnreadHelper struct {
	name  argPlace
	calls rnHelperCalls
	mixed bool                                  // its events' names are in different arguments
	fix   func(args string, note string) string // the entry for name and props
}

type rnCall struct {
	Mod      *ts.Module
	Node     *sitter.Node
	Receiver string
}

// rnEvent is one event call, or the call of a helper that leads to one.
type rnEvent struct {
	Site        extract.CallSite
	Mod         *ts.Module
	Name, Props *sitter.Node
	Path        []string // where the name is in Name, when that's an object
	PropsPath   []string // and the properties in Props
	Spread      bool     // some of its arguments are a list's: f(...args)
	Depth       int
	Element     bool     // Site is a component's element
	Through     []rnFree // the functions between it and Site
	Given       rnCall   // the source of Site.NameExpr, once that is what a caller gives
}

func newRNEventReader(app *App, x *rnIndex, files []string) *rnEventReader {
	r := &rnEventReader{
		x: x, cfg: *app.Config, deps: packageDeps(app.Root), absent: map[string]bool{}, scopes: map[uintptr][]string{}, values: map[uintptr]rnValue{}, assigned: map[uintptr][]*sitter.Node{}, helpers: map[string]bool{}, contents: map[string]string{},
		args: map[uintptr]rnArgs{}, callers: map[uintptr][]rnCall{}, loose: map[string][]rnCall{}, others: map[string][]rnCall{}, indexed: map[string]bool{}, declaredCalls: map[uintptr]bool{}, unnamed: map[uintptr]bool{}, unread: map[string]*rnUnreadHelper{},
	}
	for _, w := range app.Config.Wrappers {
		name := w.Method
		if name == "" {
			name = w.Name[strings.LastIndex(w.Name, ".")+1:]
		}
		r.helpers[name] = true
	}
	for _, f := range files {
		if rnSourceExt.MatchString(f) {
			r.files = append(r.files, f)
		}
	}
	return r
}

func scanReactNative(app *App, files []string, sm *symbols.Map, opts extract.Options) ([]extract.CallSite, error) {
	x, err := newRNIndex(app.Root)
	if err != nil {
		return nil, err
	}
	defer x.close()
	r := newRNEventReader(app, x, files)
	x.events = r

	var sites []extract.CallSite
	var events []rnEvent
	for _, m := range x.modulesWith(r.files, rnScanNeedles(sm, *app.Config)) {
		for _, call := range ts.Extract(m.Tree, m.Src) {
			call = r.canonical(m, call)
			if s, ok := misuse(m, call); ok {
				sites = append(sites, s)
			}
			read := map[string]bool{}
			for _, s := range extract.Match([]extract.CallExpr{call}, m.File, m.Src, project.ReactNative, sm, ts.LiteralReader{}, opts) {
				if s.Dynamic && isConfigHelperBody(*app.Config, s) {
					continue
				}
				if s.Kind != "event" {
					sites = append(sites, s)
					continue
				}
				if !read[s.Via] { // event reads every symbol of that name
					read[s.Via] = true
					if !strings.HasPrefix(s.Via, "AppStorys.") {
						r.declaredCalls[call.Node.Id()] = true
					}
					events = append(events, r.event(m, call, s, sm)...)
				}
			}
		}
		sites = append(sites, ts.ScanTags(m.Tree, m.Src, m.File)...)
	}
	// A declared helper's calls come first, to be listed under its name.
	slices.SortStableFunc(events, func(a, b rnEvent) int {
		return cmp.Compare(b2i(strings.HasPrefix(a.Site.Via, "AppStorys.")), b2i(strings.HasPrefix(b.Site.Via, "AppStorys.")))
	})
	var found []extract.CallSite
	for _, e := range events {
		found = append(found, r.follow(e)...)
	}
	sites = append(sites, r.withFixes(distinctEvents(found))...)
	slices.SortStableFunc(sites, func(a, b extract.CallSite) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col))
	})
	return sites, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// distinctEvents drops what two ways of reading the same call found twice, and a
// call's unknown name when another way names it.
func distinctEvents(sites []extract.CallSite) []extract.CallSite {
	at := func(s extract.CallSite) string { return fmt.Sprintf("%s\x00%d\x00%d", s.File, s.Line, s.Col) }
	named := map[string]string{} // place → the Via that names it
	for _, s := range sites {
		if _, ok := named[at(s)]; !ok && !s.Dynamic {
			named[at(s)] = s.Via
		}
	}
	seen := map[string]int{}
	var out []extract.CallSite
	for _, s := range sites {
		if _, ok := named[at(s)]; ok && s.Dynamic && !s.Partial {
			continue
		}
		key := at(s) + "\x00" + s.Name + "\x00" + fmt.Sprint(s.Dynamic)
		if i, ok := seen[key]; ok {
			for k, t := range s.Properties {
				if out[i].Properties == nil {
					out[i].Properties = map[string]extract.PropType{}
				}
				if _, ok := out[i].Properties[k]; !ok {
					out[i].Properties[k] = t
				}
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, s)
	}
	return out
}

func packageDeps(root string) map[string]string {
	out := map[string]string{}
	var p struct{ Dependencies, DevDependencies, PeerDependencies map[string]string }
	if data, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil && json.Unmarshal(data, &p) == nil {
		for _, deps := range []map[string]string{p.Dependencies, p.DevDependencies, p.PeerDependencies} {
			for name, version := range deps {
				out[name] = version
			}
		}
	}
	return out
}

// otherPlatformMethods are what the SDK's trackEvent is called elsewhere.
var otherPlatformMethods = []string{"trackEvents", "triggerEvent", "triggerEventAsync"}

func misuse(m *ts.Module, call extract.CallExpr) (extract.CallSite, bool) {
	if len(call.Parts) != 2 || call.Parts[0] != "AppStorys" || !slices.Contains(otherPlatformMethods, call.Parts[1]) {
		return extract.CallSite{}, false
	}
	p := call.Node.StartPosition()
	return extract.CallSite{
		Kind: "misuse", File: m.File, Line: int(p.Row) + 1, Col: int(p.Column) + 1, Enclosing: call.Enclosing,
		Via: strings.Join(call.Parts, "."), Platform: project.ReactNative, Fix: "AppStorys.trackEvent(name, campaignId, properties)",
	}, true
}

// canonical gives a call the name the symbol map knows it by: the SDK's, when
// what is called turns out to be the SDK, or a declared helper's when it was
// imported under another one.
func (r *rnEventReader) canonical(m *ts.Module, call extract.CallExpr) extract.CallExpr {
	callee := call.Node.ChildByFieldName("function")
	if callee == nil {
		callee = call.Node.ChildByFieldName("name")
	}
	callee = ts.Unwrap(callee)
	if callee == nil {
		return call
	}
	var v rnValue
	var ok bool
	r.fresh(func() { v, ok = r.x.value(m, callee, 0) })
	if ok && v.SDK != "" {
		call.Parts = strings.Split(v.SDK, ".")
	}
	if how := call.Method(); len(call.Parts) == 3 && call.Parts[0] == "AppStorys" && (how == "call" || how == "bind") && len(call.Args) > 1 {
		call.Parts, call.Args = call.Parts[:2], call.Args[1:] // AppStorys.trackEvent.call(AppStorys, 'x')
	}
	if ok && v.SDK != "" {
		return call
	}
	if len(call.Parts) > 1 && call.Parts[0] == "AppStorys" {
		root := callee
		for root.Kind() == "member_expression" || root.Kind() == "subscript_expression" {
			root = ts.Unwrap(root.ChildByFieldName("object"))
		}
		r.fresh(func() { v, ok = r.x.value(m, root, 0) })
		if ok && v.SDK == "" && root.Kind() == "identifier" {
			call.Parts = nil // the app's own object of that name
		}
		return call
	}
	switch len(call.Parts) {
	case 1:
		if ref, ok := m.Imports[call.Parts[0]]; ok && r.helpers[ref.Name] {
			call.Parts = []string{ref.Name}
		}
	case 2:
		if ref, ok := m.Imports[call.Parts[0]]; ok && ref.Name == "*" && r.helpers[call.Parts[1]] {
			for _, w := range r.cfg.Wrappers {
				if w.Name == call.Parts[1] {
					call.Parts = call.Parts[1:]
					break
				}
			}
		}
	}
	return call
}

// event is what s, matched at call, sends its name and properties in: one for
// each symbol of that name.
func (r *rnEventReader) event(m *ts.Module, call extract.CallExpr, s extract.CallSite, sm *symbols.Map) []rnEvent {
	e := rnEvent{Site: s, Mod: m}
	e.Site.Properties, e.Site.PropsExpr = nil, ""
	e.Spread = slices.ContainsFunc(call.Args, func(a extract.Arg) bool { return a.Node != nil && a.Node.Kind() == "spread_element" })
	var out []rnEvent
	for _, sym := range sm.Symbols {
		if sym.Concept != "event" || sym.Call != s.Via {
			continue
		}
		e := e
		if a, ok := extract.FindArg(call.Args, sym.NameArg); ok {
			e.Name = a.Node
		}
		if a, ok := extract.FindArg(call.Args, sym.PropsArg); ok {
			e.Props = a.Node
		}
		if sym.NameArg != nil && sym.NameArg.Path != "" {
			e.Path = strings.Split(sym.NameArg.Path, ".")
		}
		if sym.PropsArg != nil && sym.PropsArg.Path != "" {
			e.PropsPath = strings.Split(sym.PropsArg.Path, ".")
		}
		if e.Props == nil && s.Via == "AppStorys.trackEvent" && len(call.Args) == 2 {
			r.fresh(func() {
				if v, ok := r.x.value(m, call.Args[1].Node, 0); ok && v.Node != nil && v.Node.Kind() == "object" {
					e.Site.PropsMisplaced, e.Props = true, call.Args[1].Node
				}
			})
		}
		out = append(out, e)
	}
	return out
}

// eventNames are the names e can have.
func (r *rnEventReader) eventNames(e rnEvent) ([]string, bool) {
	if len(e.Path) == 0 {
		return r.x.names(e.Mod, e.Name, 0)
	}
	var out []string
	settled := true
	all := r.x.each(e.Mod, e.Name, 0, func(v rnValue) {
		for _, p := range e.Path[:len(e.Path)-1] {
			var ok bool
			if v, ok = r.x.memberOf(v, p, 0); !ok {
				settled = false
				return
			}
		}
		vals, ok := r.x.memberNames(v, e.Path[len(e.Path)-1])
		settled = settled && ok
		for _, s := range vals {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	})
	return out, all && settled
}

// memberNames are the names obj's property key can be, before its choice is
// followed: `{ action: on ? 'a' : 'b' }`.
func (x *rnIndex) memberNames(obj rnValue, key string) ([]string, bool) {
	if obj.Node != nil && obj.Node.Kind() == "object" && !slices.Contains(obj.Omit, key) {
		if e, ok := ts.Property(obj.Node, obj.Mod.Src, key); ok {
			return x.names(obj.Mod, e, 0)
		}
	}
	v, ok := x.memberOf(obj, key, 0)
	if !ok {
		return nil, false
	}
	if v.Node != nil && v.Key == "" && v.SDK == "" {
		return x.names(v.Mod, v.Node, 0)
	}
	return x.text(v, 0)
}

// follow reads e's names. When they depend on who calls the function e is in, it
// reads them again for each of its calls, which are then the events.
func (r *rnEventReader) follow(e rnEvent) []extract.CallSite {
	if e.Name == nil {
		e.Site.Dynamic = true
		return []extract.CallSite{e.Site}
	}
	var names []string
	var settled bool
	var free []rnFree
	var missing string
	var spread bool
	read := func() {
		r.fresh(func() {
			names, settled = r.eventNames(e)
			free, missing, spread = r.free, r.missing, r.spread
		})
	}
	read()
	if !settled && e.Depth < rnMaxHelpers {
		for _, f := range free {
			if out, ok := r.climb(e, f); ok {
				return out
			}
		}
	}
	if !settled {
		r.last = true
		read()
		r.last = false
		if !settled && len(free) > 0 {
			if u := unionNames(free[0]); u != nil {
				names, settled = u, true
			}
		}
	}
	site := e.Site
	site.NameExpr = e.nameExpr(names)
	r.fresh(func() { site.Properties, site.PropsExpr = r.eventProperties(e) })
	var out []extract.CallSite
	for _, n := range names {
		if n == "" && e.Element {
			continue // <Button event="">
		}
		s := site
		s.Properties = maps.Clone(site.Properties)
		s.Name, s.Dynamic = n, false
		if s.ResolvedFrom == "" && s.NameExpr != "" {
			s.ResolvedFrom = s.NameExpr
			if len(e.Site.NameExpr) > 80 || strings.Contains(e.Site.NameExpr, "\n") {
				s.ResolvedFrom = "the object passed to " + s.Via
			}
		}
		if ts.Unwrap(e.Name).Kind() == "string" && e.Depth == 0 {
			s.NameExpr, s.ResolvedFrom = "", ""
		}
		out = append(out, s)
	}
	if settled && (len(names) > 0 || e.Depth > 0) || spread && e.Depth > 0 {
		return out // a helper called without a name sends nothing
	}
	site.Name, site.Dynamic, site.ResolvedFrom = "", true, ""
	site.Partial = len(names) > 0
	if missing != "" {
		site.Unread = "it comes from " + missing + ", which isn't installed"
		site.Fix = "install the app's dependencies and run this again"
	} else if len(free) > 0 && !site.Partial && r.explain(&site, free[0], &e) {
		return out
	}
	return append(out, site)
}

func (r *rnEventReader) eventProperties(e rnEvent) (map[string]extract.PropType, string) {
	props := map[string]extract.PropType{}
	expr := ""
	switch {
	case e.Props != nil:
		if !r.sentProperties(e, props) {
			if expr = shownSource(e.Mod, e.Props, nil); len(expr) > 80 {
				expr = expr[:80]
			}
		}
	case len(e.Path) > 0:
		r.x.properties(e.Mod, e.Name, e.Path[:1], props, 0)
	}
	if len(props) == 0 {
		return nil, expr
	}
	return props, expr
}

// sentProperties adds the properties in e.Props to out: those at its path, or for
// an object without it, the object's own. It reports whether the source settles
// them.
func (r *rnEventReader) sentProperties(e rnEvent, out map[string]extract.PropType) bool {
	if len(e.PropsPath) == 0 {
		return r.x.properties(e.Mod, e.Props, nil, out, 0)
	}
	settled := true
	all := r.x.each(e.Mod, e.Props, 0, func(on rnValue) {
		v, there := on, true
		for _, p := range e.PropsPath {
			next, ok := r.x.memberOf(v, p, 0)
			if !ok {
				settled = false
				if there = hasKey(v, p); there {
					return // what it is isn't known
				}
				break
			}
			if there = r.something(next); !there {
				break
			}
			v = next
		}
		if !there {
			v = on
		}
		switch {
		case v.Undef:
		case v.Node == nil:
			settled = false
		default:
			settled = r.x.properties(v.Mod, v.Node, v.Omit, out, 0) && settled
		}
	})
	return all && settled
}

// hasKey reports whether v is an object written with the property key.
func hasKey(v rnValue, key string) bool {
	return v.Node != nil && v.Node.Kind() == "object" &&
		slices.ContainsFunc(ts.ObjectEntries(v.Node, v.Mod.Src), func(e ts.ObjectEntry) bool { return e.Key == key })
}

// something reports whether v can be more than null or undefined.
func (r *rnEventReader) something(v rnValue) bool {
	if v.Undef || v.Node == nil {
		return !v.Undef
	}
	some := false
	all := r.x.each(v.Mod, v.Node, 0, func(v rnValue) {
		some = some || !v.Undef && (v.Node == nil || v.Node.Kind() != "null")
	})
	return some || !all
}

// climb reads e for each value of the parameter f: the items of the loop it's
// from, or the calls of its function. ok is false when there are none to read.
func (r *rnEventReader) climb(e rnEvent, f rnFree) (out []extract.CallSite, ok bool) {
	x, id := r.x, f.Fn.Id()
	if pattern, list := loopOver(f); list != nil {
		var items []rnItem
		r.fresh(func() { items, ok = x.items(f.Mod, list, 0) })
		if !ok || len(items) > rnMaxItems {
			return nil, false
		}
		e.Depth++
		for _, it := range items {
			r.fresh(func() { x.bound[id] = x.bindPattern(f.Mod, pattern, it) })
			out = append(out, r.follow(e)...)
		}
		delete(x.bound, id)
		return out, true
	}
	names := r.labels(f.Mod, f.Fn)
	if e.Depth == 0 && slices.ContainsFunc(names, func(n string) bool { return r.helpers[n] }) {
		return nil, true // a declared helper: its calls are read by its name
	}
	r.indexCalls(names)
	label := "its function"
	if len(names) > 0 {
		label = names[0]
	}
	for _, c := range r.callers[id] {
		if within(c.Node, f.Fn) && c.Mod == f.Mod {
			continue // it calls itself
		}
		p := c.Node.StartPosition()
		next := e
		next.Depth++
		next.Through = append(slices.Clone(e.Through), f)
		next.Element = c.Node.Kind() != "call_expression"
		next.Site.File, next.Site.Line, next.Site.Col = c.Mod.File, int(p.Row)+1, int(p.Column)+1
		next.Site.Enclosing = ts.EnclosingName(c.Node, c.Mod.Src)
		next.Site.ResolvedFrom = label
		next.Given = given(c)
		a := rnArgs{Mod: c.Mod}
		if c.Node.Kind() == "call_expression" {
			a.Nodes = ts.CallArgs(c.Node)
		} else {
			a.JSX = c.Node
		}
		r.args[id] = a
		out = append(out, r.follow(next)...)
		delete(r.args, id)
		ok = true
	}
	return out, ok
}

func within(n, outer *sitter.Node) bool {
	return n.StartByte() >= outer.StartByte() && n.EndByte() <= outer.EndByte()
}

// given is what a helper is given, for an event it doesn't settle.
func given(c rnCall) rnCall {
	if c.Node.Kind() == "call_expression" {
		if args := ts.CallArgs(c.Node); len(args) > 0 {
			c.Node = args[0]
		}
	}
	return c
}

// nameExpr is the source of e's name as reports show it. names are those read
// from it.
func (e rnEvent) nameExpr(names []string) string {
	if e.Given.Node != nil {
		return oneLine(shownSource(e.Given.Mod, e.Given.Node, valued(e.Given.Mod, names)))
	}
	if e.Site.NameExpr == "" {
		return ""
	}
	return shownSource(e.Mod, e.Name, valued(e.Mod, names))
}

// loopOver is the list f's function goes over, and the pattern its items get.
func loopOver(f rnFree) (pattern, list *sitter.Node) {
	if f.Fn.Kind() == "for_in_statement" {
		if op := f.Fn.ChildByFieldName("operator"); op != nil && f.Mod.Text(op) == "of" {
			return f.Fn.ChildByFieldName("left"), f.Fn.ChildByFieldName("right")
		}
		return nil, nil
	}
	loops, params := ts.Loops(f.Fn, f.Mod.Src), ts.Params(f.Fn)
	if n := len(loops); n > 0 && loops[n-1].Each.Id() == f.Fn.Id() && len(params) > 0 {
		return params[0], loops[n-1].List
	}
	return nil, nil
}

// unionNames are the strings a parameter's type allows: `name: 'a' | 'b'`.
func unionNames(f rnFree) []string {
	if !ts.IsFunction(f.Fn) {
		return nil
	}
	p := paramNode(f.Fn, f.Mod, f.Name)
	if p == nil || p.ChildByFieldName("type") == nil {
		return nil
	}
	var out []string
	only := true
	ts.Walk(p.ChildByFieldName("type"), func(n *sitter.Node) bool {
		switch n.Kind() {
		case "string":
			out = append(out, unescaped(f.Mod, n))
			return false
		case "type_annotation", "union_type", "literal_type", "parenthesized_type", "|", ":", "(", ")":
			return true
		}
		only = false
		return false
	})
	if !only {
		return nil
	}
	return out
}

// labels are the names fn can be called by, its own first, then the names of
// what it's in, whose file its callers have to mention: the hook that returns
// it, or the module it's the default export of.
func (r *rnEventReader) labels(m *ts.Module, fn *sitter.Node) []string {
	var out []string
	add := func(n *sitter.Node) {
		if n != nil {
			if s := strings.Trim(m.Text(n), `'"`); s != "" && s != "constructor" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	add(fn.ChildByFieldName("name"))
	for p := fn.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case "variable_declarator", "public_field_definition":
			if id := p.ChildByFieldName("name"); id != nil && id.Kind() != "object_pattern" && id.Kind() != "array_pattern" {
				add(id)
			}
		case "pair":
			if len(out) == 0 {
				add(p.ChildByFieldName("key"))
			}
		case "assignment_expression":
			left := p.ChildByFieldName("left")
			if left != nil && left.Kind() == "member_expression" {
				left = left.ChildByFieldName("property")
			}
			add(left)
		case "function_declaration", "method_definition":
			add(p.ChildByFieldName("name"))
		}
	}
	if d, ok := m.Exports["default"]; ok && (d.Local == "" && d.From == nil || slices.Contains(out, d.Local)) {
		base := path.Base(rnSourceExt.ReplaceAllString(m.File, ""))
		base, _, _ = strings.Cut(base, ".") // x.native
		if base == "index" {
			base = path.Base(path.Dir(m.File))
		}
		if !slices.Contains(out, base) {
			out = append(out, base)
		}
	}
	return out
}

// indexCalls reads every call and element of the files that mention one of names.
func (r *rnEventReader) indexCalls(names []string) {
	if len(r.contents) == 0 {
		for _, f := range r.files {
			if data, err := os.ReadFile(filepath.Join(r.x.root, filepath.FromSlash(f))); err == nil {
				r.contents[f] = string(data)
			}
		}
	}
	saved := r.args
	free, steps, missing, spread := r.free, r.steps, r.missing, r.spread
	for _, f := range r.files {
		if r.indexed[f] || !containsAny(r.contents[f], names) {
			continue
		}
		r.indexed[f] = true
		if m := r.x.module(f); m != nil {
			r.args = map[uintptr]rnArgs{}
			ts.Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
				switch n.Kind() {
				case "call_expression":
					r.indexCall(m, n)
				case "jsx_opening_element", "jsx_self_closing_element":
					r.indexElement(m, n)
				}
				return true
			})
		}
	}
	r.args, r.free, r.steps, r.missing, r.spread = saved, free, steps, missing, spread
}

func (r *rnEventReader) indexElement(m *ts.Module, n *sitter.Node) {
	if name := n.ChildByFieldName("name"); name == nil || name.Kind() == "identifier" && strings.ToLower(m.Text(name)[:1]) == m.Text(name)[:1] {
		return
	}
	r.x.events = nil // a component is found the way screens are
	c, ok := r.x.element(m, n, 0)
	r.x.events = r
	if ok {
		r.callers[c.Node.Id()] = append(r.callers[c.Node.Id()], rnCall{Mod: m, Node: n})
	}
}

func (r *rnEventReader) indexCall(m *ts.Module, n *sitter.Node) {
	callee := ts.Unwrap(n.ChildByFieldName("function"))
	if callee == nil {
		return
	}
	call := rnCall{Mod: m, Node: n}
	switch callee.Kind() {
	case "member_expression":
		call.Receiver = m.Text(callee.ChildByFieldName("object"))
	case "identifier":
	default:
		return
	}
	var v rnValue
	var ok bool
	var free []rnFree
	r.fresh(func() { v, ok = r.x.value(m, callee, 0); free = r.free })
	add := func(v rnValue) bool {
		if v.Node == nil || !ts.IsFunction(v.Node) {
			return false
		}
		id := v.Node.Id()
		if have := r.callers[id]; len(have) == 0 || have[len(have)-1].Node.Id() != n.Id() {
			r.callers[id] = append(have, call)
			r.others[calleeName(m, n)] = append(r.others[calleeName(m, n)], call)
		}
		return true
	}
	if ok {
		if add(v) || v.SDK != "" {
			return
		}
	}
	if len(free) > 0 { // providers.forEach((p) => p.track(e))
		if pattern, list := loopOver(free[0]); list != nil {
			var items []rnItem
			r.fresh(func() { items, ok = r.x.items(free[0].Mod, list, 0) })
			some := false
			for _, it := range items[:min(len(items), rnMaxMap)] {
				id := free[0].Fn.Id()
				r.fresh(func() {
					r.x.bound[id] = r.x.bindPattern(free[0].Mod, pattern, it)
					if v, ok := r.x.value(m, callee, 0); ok {
						some = add(v) || some
					}
				})
				delete(r.x.bound, id)
			}
			if some {
				return
			}
		}
	}
	root := callee
	for root.Kind() == "member_expression" {
		root = ts.Unwrap(root.ChildByFieldName("object"))
	}
	for root.Kind() == "call_expression" {
		root = ts.Unwrap(root.ChildByFieldName("function"))
	}
	if root.Kind() == "this" || root.Kind() == "identifier" && r.declared(m, root) {
		name := calleeName(m, n)
		r.loose[name] = append(r.loose[name], call)
	} else if ref, ok := m.Imports[m.Text(root)]; ok && r.workspace(ref.Spec) {
		name := calleeName(m, n)
		r.others[name] = append(r.others[name], call)
	}
}

// workspace reports whether spec is a package of the app's own repository.
func (r *rnEventReader) workspace(spec string) bool {
	name, _ := splitPackage(spec)
	version := r.deps[name]
	return version == "*" || strings.HasPrefix(version, "workspace:") || strings.HasPrefix(version, "file:") ||
		strings.HasPrefix(version, "link:") || strings.HasPrefix(version, "portal:")
}

// declared reports whether the app itself gives id a meaning: it isn't a global
// or something of a library.
func (r *rnEventReader) declared(m *ts.Module, id *sitter.Node) bool {
	name := m.Text(id)
	for p := id.Parent(); p != nil; p = p.Parent() {
		if ts.IsFunction(p) && declaresParam(p, m, name) {
			return true
		}
		if p.Kind() == "statement_block" {
			if d, _ := blockDecl(p, m, name); d != nil {
				return true
			}
		}
	}
	if ref, ok := m.Imports[name]; ok {
		return r.x.file(m.File, ref.Spec) != "" && !strings.Contains(r.x.file(m.File, ref.Spec), "node_modules/")
	}
	_, decl := m.Decls[name]
	_, taken := m.Destructured[name]
	return decl || taken
}

var plainReceiver = regexp.MustCompile(`^(this\.)?[A-Za-z_$][\w$]*(\.[A-Za-z_$][\w$]*)*$`)

// explain says why a helper's names aren't known, and what to declare when calls
// that look like the helper's were seen. e is what the helper sends, or nil.
// declared is true when wrappers declares all of those, so scan lists them.
func (r *rnEventReader) explain(s *extract.CallSite, f rnFree, e *rnEvent) (declared bool) {
	if !ts.IsFunction(f.Fn) {
		return false
	}
	names := r.labels(f.Mod, f.Fn)
	if len(names) == 0 {
		return false
	}
	pos, prop := paramPlace(f)
	if pos < 0 {
		return false
	}
	if e != nil && len(e.Path) > 0 {
		prop = strings.Join(e.Path, ".")
	}
	name := names[0]
	alike := func(calls []rnCall) []rnCall {
		return slices.DeleteFunc(slices.Clone(calls), func(c rnCall) bool {
			return len(ts.CallArgs(c.Node)) <= pos || c.Receiver != "" && !plainReceiver.MatchString(c.Receiver)
		})
	}
	loose := alike(r.loose[name])
	if len(loose) == 0 { // it's handed on, and another function of its name calls it
		loose = alike(r.others[name])
	}
	if len(loose) == 0 {
		s.Unread = name + " takes it from its caller, and no call of " + name + " was found"
		return false
	}
	loose = slices.DeleteFunc(loose, func(c rnCall) bool { return r.declaredCalls[c.Node.Id()] })
	if len(loose) == 0 {
		return true
	}
	place := argPlace{pos, prop}
	var receivers []string
	bare := false
	for _, c := range loose {
		if c.Receiver == "" {
			bare = true
		} else if !slices.Contains(receivers, c.Receiver) {
			receivers = append(receivers, c.Receiver)
		}
	}
	slices.Sort(receivers)
	c := loose[0]
	s.Unread = fmt.Sprintf("%s takes it from its caller, and the CLI can't tell whether %d call(s) of a %s are calls of this one (the first is %s:%d)", name, len(loose), name, c.Mod.File, int(c.Node.StartPosition().Row)+1)
	if e == nil {
		return false // only that was asked
	}
	way := rnWay{e: *e, args: maps.Clone(r.args), bound: maps.Clone(r.x.bound), through: e.Through}
	place, lost, ok := r.entryPlace(f, way, loose, place)
	if !ok {
		s.Fix = noEntry
		r.unnamed[f.Fn.Id()] = true
		return false
	}
	s.Fix = fmt.Sprintf("\x00%d", f.Fn.Id())
	u := r.unread[s.Fix]
	if u == nil {
		u = &rnUnreadHelper{name: place, calls: rnHelperCalls{f: f, calls: loose}, fix: func(args, note string) string {
			return wrappersFix(name, receivers, bare, args, lost+note)
		}}
		r.unread[s.Fix] = u
	}
	u.mixed = u.mixed || u.name != place
	u.calls.ways = append(u.calls.ways, way)
	return false
}

// withFixes is sites with the Fix of each helper that explain left for later.
func (r *rnEventReader) withFixes(sites []extract.CallSite) []extract.CallSite {
	fixes := map[string]string{}
	for i, s := range sites {
		u := r.unread[s.Fix]
		if u == nil {
			continue
		}
		if fixes[s.Fix] == "" {
			props, hidden := r.propsArg(u.name, []rnHelperCalls{u.calls})
			note := ""
			if u.mixed {
				note = otherEvent
				props, hidden = "", hidden || props != ""
			}
			if r.unnamed[u.calls.f.Fn.Id()] {
				note += unnamedEvent
			}
			if hidden {
				note += hiddenProps
			}
			fixes[s.Fix] = u.fix("name_arg: "+u.name.String()+props, note)
		}
		sites[i].Fix = fixes[s.Fix]
	}
	return sites
}

// wrappersFix is the Fix that declares the helper called name: on receivers, and
// if bare, on its own.
func wrappersFix(name string, receivers []string, bare bool, args, note string) string {
	var entries []string
	if len(receivers) > 0 {
		entries = append(entries, fmt.Sprintf("{method: %s, receivers: [%s], concept: event, %s}", name, strings.Join(receivers, ", "), args))
	}
	if bare {
		entries = append(entries, fmt.Sprintf("{name: %s, concept: event, %s}", name, args))
	}
	return "if they are, add to .appstorys-cli.yaml under wrappers: " + entryList(entries) + note
}

// paramPlace is where f is among its function's arguments: a position, and the
// property of the object there when the parameter is taken apart.
func paramPlace(f rnFree) (pos int, prop string) {
	for i, p := range ts.Params(f.Fn) {
		known, _ := ts.Bindings(p, f.Mod.Src)
		for _, b := range known {
			if b.Name == f.Name && b.Pos < 0 {
				return i, b.Prop
			}
		}
	}
	return -1, ""
}

// eventsUnreadCheck is status's check for events that are sent but missing from
// the CLI's list for a reason the developer can do something about.
func eventsUnreadCheck(sites []extract.CallSite) StatusCheck {
	c := StatusCheck{ID: "events.unread", Title: "Every event helper and event name in the source could be read", Status: CheckPass}
	var problems, fixes []string
	for _, s := range sites {
		if s.Kind != "event" || s.Fix == "" {
			continue
		}
		if c.File == "" {
			c.File, c.Line = s.File, s.Line
		}
		problems = append(problems, fmt.Sprintf("%s:%d: the event's name isn't known: %s", s.File, s.Line, s.Unread))
		if !slices.Contains(fixes, s.Fix) {
			fixes = append(fixes, s.Fix)
		}
	}
	if len(problems) == 0 {
		return c
	}
	c.Status = CheckWarn
	c.Reason = "some events are missing from events list: " + strings.Join(problems[:min(5, len(problems))], "; ")
	if n := len(problems) - 5; n > 0 {
		c.Reason += fmt.Sprintf("; and %d more (lint lists them)", n)
	}
	c.Manual = strings.Join(fixes[:min(5, len(fixes))], "; ")
	return c
}

// argPlace is an argument as wrappers gives it: its position, and the property
// of the object there.
type argPlace struct {
	pos  int
	path string
}

func (p argPlace) String() string {
	if p.path == "" {
		return fmt.Sprint(p.pos)
	}
	return fmt.Sprintf("%d.%s", p.pos, p.path)
}

// of is the property name of the object at p.
func (p argPlace) of(name string) argPlace {
	return argPlace{p.pos, strings.TrimPrefix(p.path+"."+name, ".")}
}

// entryList is entries as wrappers takes them, one included.
func entryList(entries []string) string {
	return "[" + strings.Join(entries, ", ") + "]"
}

// hiddenProps ends the Fix that prints a wrappers entry without props_arg for a
// helper that sends properties.
const hiddenProps = "; the entry doesn't show the events' properties, so personal data in them isn't checked"

// otherEvent ends it for a helper whose events' names are in different arguments:
// an entry has one name_arg, and nothing mentions the others once it's added.
const otherEvent = "; the helper also sends an event named by another argument, which the entry doesn't list"

// unnamedEvent ends it for a helper that changes the name of another event.
const unnamedEvent = "; the helper also sends an event whose name the entry can't give, so events list leaves that one out"

// noEntry is the Fix for a helper whose events an entry would lose.
const noEntry = "no entry under wrappers can name these events: name_arg takes an argument or a plain property of one, such as 0.event, and can't give the one this helper reads; pass it the name as an argument of its own, then run this again"

// rnWay is an event that a helper sends, and what the functions between the two
// are called with.
type rnWay struct {
	e       rnEvent
	args    map[uintptr]rnArgs
	bound   map[uintptr]map[string]rnValue // the items of the loops it's in
	through []rnFree                       // those functions
	cut     bool                           // it goes further than the CLI follows
}

// rnHelperCalls are a helper, by the parameter its events' names come from, what
// it sends, and calls of it.
type rnHelperCalls struct {
	f     rnFree
	ways  []rnWay
	calls []rnCall
}

// propsArg is the rest of the entry that declares helpers, after name: the
// argument their events' properties are. It's empty, and hidden is true, when
// they may send properties that it can't show are one argument in every call.
func (r *rnEventReader) propsArg(name argPlace, helpers []rnHelperCalls) (arg string, hidden bool) {
	helpers = slices.DeleteFunc(slices.Clone(helpers), func(h rnHelperCalls) bool {
		return len(h.ways) > 0 && !slices.ContainsFunc(h.ways, func(w rnWay) bool { return w.cut || !w.e.bare() })
	})
	var place *argPlace
	for _, h := range helpers {
		at := r.propsPlace(h.f, h.ways)
		if at == nil || place != nil && *at != *place {
			return "", true
		}
		place = at
		for _, c := range h.calls {
			if c.Node.Kind() != "call_expression" {
				continue
			}
			sent, settled := r.sentBy(h.ways, h.f.Fn, rnArgs{Mod: c.Mod, Nodes: ts.CallArgs(c.Node)})
			got, read := r.passedIn(c, name, at)
			if settled != read || !maps.Equal(sent, got) {
				return "", true
			}
		}
	}
	if place == nil {
		return "", false
	}
	return ", props_arg: " + place.String(), false
}

// bare reports whether e is sent without properties, whatever its helper is
// given: it has no such argument, or null, undefined or {} there.
func (e rnEvent) bare() bool {
	if e.Props == nil {
		return len(e.Path) == 0 && !e.Spread
	}
	n := ts.Unwrap(e.Props)
	return n.Kind() == "null" || n.Kind() == "undefined" || e.Mod.Text(n) == "undefined" || n.Kind() == "object" && len(ts.Children(n)) == 0
}

// sentBy are the properties of ways when fn is called with args.
func (r *rnEventReader) sentBy(ways []rnWay, fn *sitter.Node, args rnArgs) (map[string]extract.PropType, bool) {
	out, settled := map[string]extract.PropType{}, true
	for _, w := range ways {
		r.calledWith(w, fn, args, func() {
			props, expr := r.eventProperties(w.e)
			maps.Copy(out, props)
			settled = settled && expr == ""
		})
	}
	return out, settled
}

// calledWith runs read with what w is sent with when fn is called with args.
func (r *rnEventReader) calledWith(w rnWay, fn *sitter.Node, args rnArgs, read func()) {
	saved, bound := r.args, r.x.bound
	defer func() { r.args, r.x.bound = saved, bound }()
	r.args = maps.Clone(saved)
	maps.Copy(r.args, w.args)
	r.args[fn.Id()] = args
	r.x.bound = maps.Clone(bound)
	maps.Copy(r.x.bound, w.bound)
	r.fresh(read)
}

var rnEntryProp = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

// entryPlace is the argument of f's function that is the name in way: at, or a
// property of the object there. It calls the function with a made-up name in each,
// and takes the one that names most of calls. lost says which it doesn't name. ok
// is false when an entry can't give the name the app sends.
func (r *rnEventReader) entryPlace(f rnFree, way rnWay, calls []rnCall, at argPlace) (place argPlace, lost string, ok bool) {
	pos, prop := paramPlace(f)
	if way.cut {
		return at, "", false
	}
	rest := slices.IndexFunc(ts.Params(f.Fn), func(p *sitter.Node) bool { return p.Kind() == "rest_pattern" })
	sends := func(p argPlace) bool {
		if pos < 0 && rest >= 0 && len(way.through) == 0 && p.path == "" && way.e.Mod.Text(ts.Unwrap(way.e.Name)) == fmt.Sprintf("%s[%d]", f.Name, p.pos-rest) {
			return true
		}
		const mark = "@Name a-b_c.d/e:f" // what changes a name changes this one
		arg := strconv.Quote(mark)
		if p.path != "" {
			for _, n := range slices.Backward(strings.Split(p.path, ".")) {
				arg = fmt.Sprintf("{%q: %s}", n, arg)
			}
		}
		given := r.madeUp(strings.Repeat("undefined, ", p.pos) + arg)
		if given.Mod == nil {
			return false
		}
		found := false
		r.calledWith(way, f.Fn, given, func() {
			names, _ := r.eventNames(way.e)
			found = slices.Contains(names, mark)
			for _, n := range names {
				found = found && (n == mark || !strings.Contains(strings.ToLower(n), "name a"))
			}
		})
		return found
	}
	read, _ := propsReadIn(append([]rnFree{f}, way.through...))
	read = slices.DeleteFunc(read, func(n string) bool {
		return !rnEntryProp.MatchString(n) || rnReadsAsNumber.MatchString(n)
	})
	on := argPlace{pos, prop}
	tries := []argPlace{at, on}
	if pos < 0 { // ...args
		tries, read = tries[:1], nil
	}
	for _, n := range read {
		tries = append(tries, on.of(n))
	}
	if len(read) <= rnMaxProbed {
		for _, n := range read {
			for _, k := range read {
				tries = append(tries, on.of(n).of(k))
			}
		}
	}
	var left []rnCall
	for _, p := range tries {
		if !sends(p) {
			continue
		}
		if l := r.unnamedAt(p, calls); !ok || len(l) < len(left) {
			place, left, ok = p, l, true
		}
		if len(left) == 0 {
			return place, "", true
		}
	}
	if !ok || len(left) == len(calls) {
		return at, "", false
	}
	c := left[0]
	return place, fmt.Sprintf("; with the entry, %d call(s) stay (unresolved) in events list, as they give the name in another place, such as %s:%d", len(left), c.Mod.File, c.Node.StartPosition().Row+1), true
}

// unnamedAt are those of calls that give an object or a string there, but no name
// at p.
func (r *rnEventReader) unnamedAt(p argPlace, calls []rnCall) []rnCall {
	return slices.DeleteFunc(slices.Clone(calls), func(c rnCall) bool {
		args := ts.CallArgs(c.Node)
		if p.pos >= len(args) {
			return true
		}
		e := rnEvent{Mod: c.Mod, Name: args[p.pos]}
		if p.path != "" {
			e.Path = strings.Split(p.path, ".")
		}
		known, named := false, false
		r.fresh(func() {
			names, _ := r.eventNames(e)
			named = len(names) > 0
		})
		r.fresh(func() {
			names, _ := r.x.names(e.Mod, e.Name, 0)
			known = len(names) > 0
			r.x.each(e.Mod, e.Name, 0, func(v rnValue) { known = known || v.Node != nil && v.Node.Kind() == "object" })
		})
		return named || !known
	})
}

// rnReadsAsNumber matches a property that YAML takes for part of a number: 0.e1.
var rnReadsAsNumber = regexp.MustCompile(`^[eE]\d+$`)

// madeUp are arguments that aren't the app's: args, as source.
func (r *rnEventReader) madeUp(args string) rnArgs {
	m := r.x.parsed("f(" + args + ")")
	if m == nil {
		return rnArgs{}
	}
	var given []*sitter.Node
	ts.Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		if n.Kind() == "call_expression" && given == nil {
			given = ts.CallArgs(n)
		}
		return given == nil
	})
	return rnArgs{Mod: m, Nodes: given}
}

// passedIn are the properties scan reads in c, a call of a helper declared with
// name and props.
func (r *rnEventReader) passedIn(c rnCall, name argPlace, props *argPlace) (map[string]extract.PropType, bool) {
	e := rnEvent{Mod: c.Mod}
	args := ts.CallArgs(c.Node)
	if name.pos < len(args) {
		e.Name = args[name.pos]
	}
	if name.path != "" {
		e.Path = strings.Split(name.path, ".")
	}
	if props != nil && props.pos < len(args) {
		e.Props = args[props.pos]
		if props.path != "" {
			e.PropsPath = strings.Split(props.path, ".")
		}
	}
	out, settled := map[string]extract.PropType{}, true
	if e.Name == nil && e.Props == nil {
		return out, true
	}
	r.fresh(func() {
		found, expr := r.eventProperties(e)
		maps.Copy(out, found)
		settled = expr == ""
	})
	return out, settled
}

// rnMaxProbed is how many property names propsPlace looks for.
const rnMaxProbed = 10

// propsPlace is the argument of f's function that the properties in ways are, or
// nil when the CLI can't tell. It calls the function with made-up objects: one
// whose keys say where they were passed, then only the object it found, then all
// but that one.
func (r *rnEventReader) propsPlace(f rnFree, ways []rnWay) *argPlace {
	fns := []rnFree{f}
	for _, w := range ways {
		if w.cut {
			return nil
		}
		fns = append(fns, w.through...)
	}
	names, ok := propsReadIn(fns)
	if !ok || len(ways) == 0 {
		return nil
	}
	params := len(ts.Params(f.Fn))
	keys := map[string]argPlace{}
	// object is the one at p, without the one at out. Its own key is @p.
	var object func(p argPlace, depth int, out string) string
	object = func(p argPlace, depth int, out string) string {
		if p.String() == out {
			return "undefined"
		}
		key := "@" + p.String()
		keys[key] = p
		fields := []string{fmt.Sprintf("%q: 0", key)}
		for _, n := range names {
			v := "0"
			if at := (argPlace{p.pos, strings.TrimPrefix(p.path+"."+n, ".")}); depth < 2 {
				v = object(at, depth+1, out)
			}
			if v != "undefined" {
				fields = append(fields, fmt.Sprintf("%q: %s", n, v))
			}
		}
		return "{" + strings.Join(fields, ", ") + "}"
	}
	sent := func(arg func(i int) string) map[string]extract.PropType {
		var args []string
		for i := range params {
			args = append(args, arg(i))
		}
		given := r.madeUp(strings.Join(args, ", "))
		if given.Mod == nil {
			return nil
		}
		out, settled := r.sentBy(ways, f.Fn, given)
		if !settled {
			return nil
		}
		return out
	}

	var place *argPlace
	all := sent(func(i int) string { return object(argPlace{pos: i}, 0, "") })
	for k := range all {
		if p, ok := keys[k]; ok {
			place = &p
		}
	}
	if place == nil || len(all) != len(names)+1 { // a key less: it isn't sent whole
		return nil
	}
	only := sent(func(i int) string {
		if i != place.pos {
			return "undefined"
		}
		v := `{"@": 0}`
		if place.path != "" {
			path := strings.Split(place.path, ".")
			for _, n := range slices.Backward(path) {
				v = fmt.Sprintf("{%q: %s}", n, v)
			}
		}
		return v
	})
	if _, ok := only["@"]; !ok || len(only) != 1 { // or something is put over it
		return nil
	}
	if rest := sent(func(i int) string { return object(argPlace{pos: i}, 0, place.String()) }); rest == nil || len(rest) > 0 {
		return nil // something else is sent for want of it
	}
	return place
}

// propsReadIn are the names of the properties that fns read of anything. ok is
// false when that isn't enough to tell which object they send: there are too
// many, one has a name that a path in the config can't, or fns change an object or
// assign a variable, other than {} to a missing one.
func propsReadIn(fns []rnFree) (out []string, ok bool) {
	ok = true
	for _, f := range fns {
		add := func(n *sitter.Node) {
			if n == nil {
				return
			}
			name := strings.Trim(f.Mod.Text(n), "'\"`")
			if !rnPropName.MatchString(name) {
				ok = false
			} else if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
		ts.Walk(f.Fn, func(n *sitter.Node) bool {
			switch n.Kind() {
			case "member_expression":
				add(n.ChildByFieldName("property"))
			case "subscript_expression":
				if i := n.ChildByFieldName("index"); i != nil && i.Kind() == "string" {
					add(i)
				}
			case "pair_pattern":
				if k := n.ChildByFieldName("key"); k != nil && k.Kind() != "computed_property_name" {
					add(k)
				}
			case "shorthand_property_identifier_pattern":
				add(n)
			case "assignment_expression", "augmented_assignment_expression":
				switch left := ts.Unwrap(n.ChildByFieldName("left")); left.Kind() {
				case "member_expression", "subscript_expression":
					if on := assignedOn(left); on != nil && on.Kind() == "identifier" {
						ok = false
					}
				default:
					ok = ok && emptyDefault(f.Mod, n)
				}
			case "for_in_statement":
				if n.ChildByFieldName("kind") == nil { // for (p of list)
					ok = false
				}
			case "unary_expression":
				if op := n.ChildByFieldName("operator"); op != nil && f.Mod.Text(op) == "delete" {
					ok = false
				}
			case "call_expression":
				if fn := n.ChildByFieldName("function"); fn != nil && f.Mod.Text(fn) == "Object.assign" {
					if args := ts.CallArgs(n); len(args) > 0 && ts.Unwrap(args[0]).Kind() == "identifier" {
						ok = false
					}
				}
			}
			return true
		})
	}
	return out, ok && len(out) <= rnMaxProbed
}

var rnPropName = regexp.MustCompile(`^#?[A-Za-z_$][\w$]*$`)

// assignedOn is x of x.a.b = y, or nil for another assignment.
func assignedOn(left *sitter.Node) *sitter.Node {
	n := ts.Unwrap(left)
	if n == nil || n.Kind() != "member_expression" && n.Kind() != "subscript_expression" {
		return nil
	}
	for n != nil && (n.Kind() == "member_expression" || n.Kind() == "subscript_expression") {
		n = ts.Unwrap(n.ChildByFieldName("object"))
	}
	return n
}

// emptyDefault reports whether the assignment n only gives a variable {} where it
// has nothing: p = p || {}, p ??= {}, or if (!p) p = {}.
func emptyDefault(m *ts.Module, n *sitter.Node) bool {
	left, right := ts.Unwrap(n.ChildByFieldName("left")), ts.Unwrap(n.ChildByFieldName("right"))
	if left.Kind() != "identifier" || right == nil {
		return false
	}
	name := m.Text(left)
	is := func(n *sitter.Node, text string) bool { return n != nil && m.Text(ts.Unwrap(n)) == text }
	empty := func(n *sitter.Node) bool {
		n = ts.Unwrap(n)
		return n != nil && n.Kind() == "object" && len(ts.Children(n)) == 0
	}
	op := func(n *sitter.Node) string {
		if o := n.ChildByFieldName("operator"); o != nil {
			return m.Text(o)
		}
		return ""
	}
	if n.Kind() == "augmented_assignment_expression" {
		return (op(n) == "||=" || op(n) == "??=") && empty(right)
	}
	if right.Kind() == "binary_expression" {
		return (op(right) == "||" || op(right) == "??") && is(right.ChildByFieldName("left"), name) && empty(right.ChildByFieldName("right"))
	}
	if !empty(right) {
		return false
	}
	at := n.Parent()
	if at == nil || at.Kind() != "expression_statement" {
		return false
	}
	if p := at.Parent(); p != nil && p.Kind() == "statement_block" {
		at = p
	}
	when := at.Parent()
	if when == nil || when.Kind() != "if_statement" || when.ChildByFieldName("consequence").Id() != at.Id() {
		return false
	}
	switch c := ts.Unwrap(when.ChildByFieldName("condition")); c.Kind() {
	case "unary_expression":
		return op(c) == "!" && is(c.ChildByFieldName("argument"), name)
	case "binary_expression":
		none := c.ChildByFieldName("right")
		return (op(c) == "==" || op(c) == "===") && is(c.ChildByFieldName("left"), name) && (is(none, "null") || is(none, "undefined"))
	}
	return false
}

// parsed is src as a module that isn't a file of the app's.
func (x *rnIndex) parsed(src string) *ts.Module {
	name := "\x00" + src // no file's
	if m, ok := x.mods[name]; ok {
		return m
	}
	tree, err := x.pool.Parse(context.Background(), []byte(src))
	if err != nil {
		return nil
	}
	x.mods[name] = ts.NewModule(tree, []byte(src), name)
	return x.mods[name]
}
