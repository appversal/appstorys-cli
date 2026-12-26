package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/code"
	"github.com/appversal/appstorys-cli/internal/lang/kotlin"
	"github.com/appversal/appstorys-cli/internal/lang/swift"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// nativeMaxHelpers bounds the helpers an event's name is followed out through.
const nativeMaxHelpers = 8

// nativeMaxGuess bounds the names listed for a call that can send any value of a
// type. With more, they are the app's whole list of names, not what it sends.
const nativeMaxGuess = 50

// nativeMaxMade bounds the ones after the making of an object: its subtype's
// constructor and the function that made that.
const nativeMaxMade = 2

// nativeReader finds the events of an Android or iOS app: the SDK's own calls,
// whatever name the SDK goes by, and the calls of the app's helpers that lead to
// one. A call whose name is a parameter is read once for each call of the
// function around it, and those calls are then the events.
type nativeReader struct {
	x         *nativeIndex
	cfg       config.Config
	platform  project.Platform
	sm        *symbols.Map
	sdkImport string // com.appversal.appstorys.AppStorys, or a Swift module
	sdkName   string // AppStorys

	// What reading the current value came across; see fresh.
	frees  []nativeFree
	steps  int
	depth  int
	soft   int  // over 0 while reading a condition
	guess  bool // it has every value there is, for want of the one that is used
	read   map[readKey]nativeRead
	listed map[*code.Node]bool // the calls of declared helpers
	cut    int                 // how often reading stopped short

	active  map[*code.Func]int
	reading map[*code.Prop]int
	sets    map[assignKey][]*code.Node
	sends   map[*code.Prop][]*code.Node // what is put in a channel, by the property holding it
	setting map[assignKey]bool
	called  map[*code.Node][]nativeValue
	wanted  map[*code.Node]*code.Type
	callers map[*code.Func][]nativeCaller
	levels  map[*code.Func]*nativeEnv // what the event's levels give each function
	several []nativeSeveral           // what the event's levels give several values
	picked  map[nativeGiven]int       // the one of them to read

	unread map[string]*nativeUnreadHelper // the helpers explain found calls of, by what stands for their Fix
}

// nativeUnreadHelper is a helper whose calls the source doesn't settle, and all it
// sends. Its events are read one by one, so its Fix waits until they all are.
type nativeUnreadHelper struct {
	fn     *code.Func
	name   *symbols.ArgRef
	param  int // the parameter name is
	calls  []*code.Node
	events []nativeEvent
	mixed  bool                            // its events' names are in different arguments
	other  bool                            // and that's certain: a name passed on in an object has no path here
	fix    func(props, note string) string // the entry for props
}

// nativeGiven is a parameter of one of an event's levels; param is -1 for what
// its function is called on.
type nativeGiven struct {
	fn    *code.Func
	param int
}

type nativeSeveral struct {
	nativeGiven
	values, reads int
}

// pick is vs, what an event's level gives g, or the one of them being read.
func (r *nativeReader) pick(g nativeGiven, vs []nativeValue) []nativeValue {
	if len(vs) < 2 || len(vs) > nativeMaxGuess {
		return vs
	}
	if i, ok := r.picked[g]; ok {
		if i < len(vs) {
			return vs[i : i+1]
		}
		return vs
	}
	if i := slices.IndexFunc(r.several, func(s nativeSeveral) bool { return s.nativeGiven == g }); i >= 0 {
		r.several[i].reads++
	} else {
		r.several = append(r.several, nativeSeveral{g, len(vs), 1})
	}
	return vs
}

// nativeCaller is a place that calls a function.
type nativeCaller struct {
	node  *code.Node // the call, or what gives a constructor its arguments
	scope *code.Scope
	args  []code.Arg
	recv  *code.Node // what it's called on
	this  *nativeValue
	still bool // the arguments are part of a declaration: the event is elsewhere
}

// nativeLevel is one step out from an event to a caller.
type nativeLevel struct {
	fn     *code.Func
	caller nativeCaller
}

type nativeEvent struct {
	call   *code.Node
	site   extract.CallSite
	name   *code.Node
	props  *code.Node
	path   []string // where the name is in name's value
	within []string // and the properties in props' value
	as     bool     // of a declared helper: name can be an object that stands for it
	levels []nativeLevel
	moved  bool // site is a caller's
}

func newNativeReader(x *nativeIndex, cfg config.Config, p project.Platform, sm *symbols.Map) *nativeReader {
	name := sm.Import[strings.LastIndexByte(sm.Import, '.')+1:]
	if len(sm.Receivers) > 0 {
		name = sm.Receivers[0]
	}
	return &nativeReader{
		x: x, cfg: cfg, platform: p, sm: sm, sdkImport: sm.Import, sdkName: name,
		active: map[*code.Func]int{}, reading: map[*code.Prop]int{}, sets: map[assignKey][]*code.Node{}, setting: map[assignKey]bool{},
		called: map[*code.Node][]nativeValue{}, wanted: map[*code.Node]*code.Type{}, callers: map[*code.Func][]nativeCaller{}, levels: map[*code.Func]*nativeEnv{}, listed: map[*code.Node]bool{}, unread: map[string]*nativeUnreadHelper{},
	}
}

// isSDK reports whether the type written as name in s is the SDK. A file that
// doesn't import it still counts, unless the app has a type of that name.
func (r *nativeReader) isSDK(name string, s *code.Scope) bool {
	name = code.BaseType(name)
	if name == r.sdkImport || s.File.Swift && name == r.sdkImport+"."+r.sdkName {
		return true
	}
	if strings.Contains(name, ".") {
		return false
	}
	if as := r.x.aliases[name]; len(as) > 0 && as[0].to != name && r.x.visible(name, as[0].file, s.File) {
		return r.isSDK(as[0].to, &code.Scope{File: as[0].file})
	}
	if path, ok := s.File.Named[name]; ok {
		return path == r.sdkImport
	}
	return name == r.sdkName && r.x.typeOf(name, s) == nil
}

// sdkCall is the SDK method c calls, "" for another call.
func (r *nativeReader) sdkCall(c *code.Node) string {
	for _, v := range r.static(c) {
		if v.k == nSDK {
			return v.s
		}
	}
	return ""
}

// events reads every event of the app. at says which of the files' calls can be
// events.
func (r *nativeReader) events(at func(file string) bool) []extract.CallSite {
	var sites []extract.CallSite
	var events []nativeEvent
	seen := map[*code.Node]bool{}
	for _, sym := range r.sm.Symbols {
		if sym.Concept != "event" || sym.Call == "" {
			continue
		}
		method, receiver := sym.Call, ""
		if i := strings.LastIndexByte(sym.Call, '.'); i >= 0 {
			receiver, method = sym.Call[:i], sym.Call[i+1:]
		}
		sdk := receiver == r.sdkName
		for _, c := range r.x.calls[method] {
			if !at(c.Scope.File.Path) {
				continue
			}
			on := chain(c.X)
			switch {
			case sdk:
				if r.sdkCall(c) != method && !slices.Contains(r.cfg.Receivers, strings.TrimSuffix(on, "."+method)) {
					continue
				}
				seen[c] = true
			case on != sym.Call && on != "this."+sym.Call && on != "self."+sym.Call && !importedAs(c, on, sym.Call) && !(on == method && extends(c, receiver)):
				continue
			}
			e := r.event(c, sym, c.Args, sym.Call)
			if !sdk {
				if e.name == nil && r.lacks(c, sym.NameArg) {
					continue // another helper of the same name
				}
				r.listed[c] = true
			}
			events = append(events, e)
		}
		if !sdk {
			continue
		}
		for _, ref := range r.x.refs[method] { // AppStorys::trackEvents, called elsewhere
			if !at(ref.Scope.File.Path) || ref.X == nil {
				continue
			}
			var vs []nativeValue
			r.fresh(func() { vs = r.eval(ref.X, nil) })
			if len(vs) != 1 || vs[0].k != nSDK {
				continue
			}
			for _, c := range r.flows(ref, map[*code.Node]bool{}, 0) {
				events = append(events, r.event(c.node, sym, c.args, sym.Call))
			}
		}
	}
	for _, name := range nativeOtherMethods[r.platform] {
		for _, c := range r.x.calls[name] {
			if !at(c.Scope.File.Path) || seen[c] || r.sdkCall(c) != name {
				continue
			}
			s := r.site(c)
			s.Kind, s.Via, s.Fix = "misuse", r.sdkName+"."+name, nativeRightCall[r.platform]
			sites = append(sites, s)
		}
	}
	// A declared helper's calls come first, to be listed under its name.
	slices.SortStableFunc(events, func(a, b nativeEvent) int { return cmp.Compare(b2i(r.sdks(a)), b2i(r.sdks(b))) })
	// A helper can have an entry for each of its forms: the ones that fit a call say
	// what it sends.
	fits := map[*code.Node]bool{}
	for _, e := range events {
		fits[e.call] = fits[e.call] || e.name != nil
	}
	none := map[*code.Node]bool{}
	events = slices.DeleteFunc(events, func(e nativeEvent) bool {
		if e.name != nil {
			return false
		}
		again := none[e.call]
		none[e.call] = true
		return fits[e.call] || again
	})
	var found []extract.CallSite
	for _, e := range events {
		found = append(found, r.follow(e)...)
	}
	return append(sites, r.withFixes(distinctEvents(found))...)
}

// importedAs reports whether on, how c is written, is call by one of its file's
// imports: track, of import com.acme.Analytics.Companion.track.
func importedAs(c *code.Node, on, call string) bool {
	head, rest, _ := strings.Cut(on, ".")
	path, ok := c.Scope.File.Named[head]
	if !ok {
		return false
	}
	if rest != "" {
		path += "." + rest
	}
	path = strings.ReplaceAll(path, ".Companion.", ".")
	return strings.Contains(call, ".") && (path == call || strings.HasSuffix(path, "."+call))
}

// extends reports whether c is in an extension of the type receiver, a name
// wrappers gives, is called after: fun Pixel.both() { fire(...) }, for pixel.
func extends(c *code.Node, receiver string) bool {
	f := outerFunc(c)
	return f != nil && f.Recv != "" && strings.EqualFold(code.BaseType(f.Recv), receiver)
}

func (r *nativeReader) sdks(e nativeEvent) bool { return strings.HasPrefix(e.site.Via, r.sdkName+".") }

// nativeOtherMethods are what the SDK's event method is called on the other
// platforms.
var nativeOtherMethods = map[project.Platform][]string{
	project.Android: {"trackEvent", "triggerEvent", "triggerEventAsync"},
	project.IOS:     {"trackEvent"},
}

var nativeRightCall = map[project.Platform]string{
	project.Android: `AppStorys.trackEvents(event = name, metadata = properties)`,
	project.IOS:     `AppStorys.triggerEvent(name, metadata: properties)`,
}

// chain is a callee as its names: a.b.c for a.b().c.
func chain(n *code.Node) string {
	switch {
	case n == nil:
		return ""
	case n.Kind == code.Ident:
		return n.Name
	case n.Kind == code.This && n.Scope.File.Swift:
		return "self"
	case n.Kind == code.This:
		return "this"
	case n.Kind == code.Call:
		return chain(n.X)
	case n.Kind == code.Member && n.X != nil:
		if on := chain(n.X); on != "" {
			return on + "." + n.Name
		}
	}
	return ""
}

func (r *nativeReader) site(n *code.Node) extract.CallSite {
	s := extract.CallSite{File: n.Scope.File.Path, Line: n.Line, Col: n.Col, Platform: r.platform}
	s.Enclosing, s.EnclosingIsType = enclosing(n)
	return s
}

func enclosing(n *code.Node) (string, bool) {
	fn, typ := outerFunc(n), n.Scope.Type
	name := ""
	if fn != nil && (n.Scope.Prop == nil || fn != n.Scope.Prop.Get && !slices.Contains(n.Scope.Prop.Sets, fn)) {
		name = fn.Name
		if fn.Ctor && !n.Scope.File.Swift {
			name = ""
		}
	}
	switch {
	case typ != nil && typ.Local && strings.HasPrefix(typ.Name, "object@"):
		return name, false
	case typ != nil && name != "":
		return typ.Name + "." + name, false
	case name != "":
		return name, false
	case typ != nil:
		return typ.Name, typ.File.Swift
	}
	return "", false
}

func (r *nativeReader) event(c *code.Node, sym symbols.Symbol, args []code.Arg, via string) nativeEvent {
	e := nativeEvent{call: c, site: r.site(c), as: !strings.HasPrefix(via, r.sdkName+".")}
	e.site.Kind, e.site.Via = "event", via
	var target *code.Func
	if e.as {
		for _, v := range r.static(c) {
			if v.k == nFunc {
				target = v.f
			}
		}
	}
	if target == nil && e.as { // some function of that name says where its parameters are
		target = r.x.named(calledName(c), sym.NameArg, args)
	}
	if target == nil && r.platform == project.IOS { // labelled arguments keep their order
		e.name, e.props = nthArg(args, sym.NameArg), nthArg(args, sym.PropsArg)
	}
	e.name = cmp.Or(e.name, nativeArg(args, sym.NameArg, target))
	if target == nil && e.as {
		target = r.x.named(calledName(c), sym.PropsArg, args) // for these only: name_arg keeps its meaning
	}
	e.props = cmp.Or(e.props, nativeArg(args, sym.PropsArg, target))
	if sym.NameArg != nil && sym.NameArg.Path != "" {
		e.path = strings.Split(sym.NameArg.Path, ".")
	}
	if sym.PropsArg != nil && sym.PropsArg.Path != "" {
		e.within = strings.Split(sym.PropsArg.Path, ".")
	}
	if e.name != nil && e.name.Kind != code.Str {
		e.site.NameExpr = shortText(e.name)
	}
	return e
}

// lacks reports whether c calls a function of the app without a parameter called
// what ref is.
func (r *nativeReader) lacks(c *code.Node, ref *symbols.ArgRef) bool {
	fs := r.static(c)
	return ref != nil && ref.Named != "" && len(fs) > 0 && !slices.ContainsFunc(fs, func(v nativeValue) bool {
		return v.k != nFunc || slices.ContainsFunc(v.f.Params, func(p code.Param) bool { return p.Name == ref.Named || p.Label == ref.Named })
	})
}

// named is a function called name with a parameter at ref's position that args has
// by name.
func (x *nativeIndex) named(name string, ref *symbols.ArgRef, args []code.Arg) *code.Func {
	if ref == nil || ref.Positional == nil {
		return nil
	}
	for _, f := range slices.Concat(x.methods[name], x.funcs[name]) {
		if at := *ref.Positional; at < len(f.Params) && match(f, args) != nil && slices.ContainsFunc(args, func(a code.Arg) bool { return a.Name != "" && a.Name == f.Params[at].Name }) {
			return f
		}
	}
	return nil
}

// nthArg is the argument at ref's position, labelled ones counted.
func nthArg(args []code.Arg, ref *symbols.ArgRef) *code.Node {
	if ref == nil || ref.Positional == nil || *ref.Positional >= len(args) || args[*ref.Positional].Trailing {
		return nil
	}
	return args[*ref.Positional].X
}

// nativeArg finds the argument ref points at, written either by name or by position
// when the function's declaration says which is which.
func nativeArg(args []code.Arg, ref *symbols.ArgRef, fn *code.Func) *code.Node {
	if ref == nil {
		return nil
	}
	at := 0
	for _, a := range args {
		if a.Name != "" {
			if a.Name == ref.Named {
				return a.X
			}
			continue
		}
		if ref.Positional != nil && *ref.Positional == at && !a.Trailing {
			return a.X
		}
		at++
	}
	if fn == nil {
		return nil
	}
	i := -1
	if ref.Positional != nil {
		i = *ref.Positional
	} else {
		i = slices.IndexFunc(fn.Params, func(p code.Param) bool { return p.Name == ref.Named || p.Label == ref.Named })
	}
	if as := match(fn, args); as != nil && i >= 0 && i < len(as) && len(as[i]) > 0 {
		return args[as[i][0]].X
	}
	return nil
}

// env is what the callers found so far give the parameters between them and the
// event.
func (e nativeEvent) env(r *nativeReader) *nativeEnv {
	var env *nativeEnv
	clear(r.levels)
	for i := len(e.levels) - 1; i >= 0; i-- {
		l := e.levels[i]
		next := &nativeEnv{fn: l.fn, args: l.caller.args, argEnv: env, up: env}
		if l.caller.this != nil {
			next.this = []nativeValue{*l.caller.this}
		} else if l.caller.recv != nil {
			next.this = r.pick(nativeGiven{l.fn, -1}, r.eval(l.caller.recv, env))
		}
		env = next
		r.levels[l.fn] = env
	}
	return env
}

// names are what e's name can be. missing is what one is in that the app doesn't
// have the source of.
// eachName is names, read once for each value of something the name uses more
// than once: a prefix and a name that both come from the event go together.
func (r *nativeReader) eachName(e nativeEvent, depth int) ([]string, bool, string) {
	r.several = nil
	env := e.env(r)
	r.frees = nil
	names, settled, missing := r.names(e, env)
	i := slices.IndexFunc(r.several, func(s nativeSeveral) bool { return s.reads > 1 || s.param < 0 })
	if len(names) < 2 || i < 0 || depth > 2 {
		return names, settled, missing
	}
	of := r.several[i]
	frees, guess := r.frees, r.guess
	if r.picked == nil {
		r.picked = map[nativeGiven]int{}
	}
	names, settled = nil, true
	for v := range of.values {
		r.picked[of.nativeGiven] = v
		r.steps, r.read = 0, map[readKey]nativeRead{}
		more, all, from := r.eachName(e, depth+1)
		for _, n := range more {
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		settled, missing = settled && all, cmp.Or(missing, from)
	}
	delete(r.picked, of.nativeGiven)
	r.frees, r.guess = frees, guess
	return names, settled, missing
}

func (r *nativeReader) names(e nativeEvent, env *nativeEnv) (out []string, settled bool, missing string) {
	vs := r.inside(r.eval(e.name, env), e.path, e.name, env)
	settled = true
	for _, v := range vs {
		for _, w := range spread(v) {
			if e.as && w.t != nil {
				for _, u := range r.nameOf(w) {
					if u.k == nStr {
						out = append(out, u.s)
					} else {
						settled, missing = false, cmp.Or(missing, u.s)
					}
				}
				continue
			}
			switch w.k {
			case nStr:
				if !slices.Contains(out, w.s) {
					out = append(out, w.s)
				}
			case nNull:
			case nSome:
				settled, missing = false, cmp.Or(missing, w.s)
			default:
				settled = false
			}
		}
	}
	return out, settled, missing
}

// inside is what vs, the values of n, have at path.
func (r *nativeReader) inside(vs []nativeValue, path []string, n *code.Node, env *nativeEnv) []nativeValue {
	for _, p := range path {
		var next []nativeValue
		for _, v := range vs {
			for _, w := range spread(v) {
				if w.k == nNull {
					continue
				}
				got := r.memberOf(w, p, n, env, false)
				if got == nil {
					got = []nativeValue{{}}
					if w.k == nSome {
						got[0].s = w.s
					}
				}
				next = add(next, got...)
			}
		}
		vs = next
	}
	return vs
}

// within is what vs, the values of n, have at path. One without it stands for
// itself: its own properties may be what is sent.
func (r *nativeReader) within(vs []nativeValue, path []string, n *code.Node, env *nativeEnv) []nativeValue {
	if len(path) == 0 {
		return vs
	}
	var out []nativeValue
	for _, v := range vs {
		at := []nativeValue{v}
		for _, p := range path {
			var next []nativeValue
			for _, w := range at {
				if w.k == nMap {
					for _, e := range w.entries {
						if slices.Contains(e.keys, p) {
							next = add(next, e.vals()...)
						}
					}
				} else if w.k != nNull {
					next = add(next, r.memberOf(w, p, n, env, false)...)
				}
			}
			at = next
		}
		if !slices.ContainsFunc(at, func(w nativeValue) bool { return w.k != nNull }) {
			at = []nativeValue{v}
		}
		out = add(out, at...)
	}
	return out
}

// follow reads e's names. When they depend on who calls the function e is in, it
// reads them again for each of its calls, which are then the events.
func (r *nativeReader) follow(e nativeEvent) []extract.CallSite {
	if e.name == nil {
		e.site.Dynamic = true
		return []extract.CallSite{e.site}
	}
	var names []string
	var settled bool
	var frees []nativeFree
	var missing string
	var guess bool
	site := e.site
	r.fresh(func() {
		names, settled, missing = r.eachName(e, 0)
		frees, guess = r.frees, r.guess
	})
	frees = slices.DeleteFunc(slices.Clone(frees), func(f nativeFree) bool { return !f.hard })
	if len(e.levels) < nativeMaxHelpers {
		for _, f := range climbable(frees) {
			if !e.canClimb(f) {
				continue
			}
			out, ok := r.climb(e, f)
			if !ok || len(out) == 0 && f.fn.Ctor {
				continue
			}
			if len(out) == 0 && len(e.levels) == 0 && r.declared(f.fn) && len(names) > 0 && !guess {
				settled = true // its own names, whoever calls it
				break
			}
			if f.fn.Ctor && !f.own && len(distinctNames(out)) > nativeMaxGuess {
				out = nil
				site.Properties, site.PropsExpr = r.eventProperties(e)
				if r.explain(&site, e, frees[0]); site.Fix == "" {
					site.Dynamic = true
					return []extract.CallSite{site}
				}
			}
			if f.fn.Ctor && !f.own { // every event there is, for want of the ones that are sent
				if r.explain(&site, e, frees[0]); site.Fix != "" {
					site.Dynamic, site.Partial = true, true
					out = append(out, site)
				}
			}
			return out
		}
	}
	if guess && len(names) > nativeMaxGuess {
		names, settled = nil, false
	}
	site.Properties, site.PropsExpr = r.eventProperties(e)
	var out []extract.CallSite
	for _, n := range names {
		if n == "" && len(e.levels) > 0 {
			continue
		}
		s := site
		s.Properties = maps.Clone(site.Properties)
		s.Name = n
		if s.ResolvedFrom == "" {
			s.ResolvedFrom = s.NameExpr
		}
		out = append(out, s)
	}
	if settled && guess && len(frees) > 0 {
		if r.explain(&site, e, frees[0]); site.Fix != "" {
			site.Dynamic, site.Partial = true, true
			return append(out, site)
		}
		site.Unread = ""
	}
	if settled && (len(names) > 0 || len(e.levels) > 0) {
		return out // a helper called without a name sends nothing
	}
	site.Name, site.Dynamic, site.ResolvedFrom = "", true, ""
	site.Partial = len(out) > 0
	if missing != "" {
		site.Unread = "it comes from " + missing + ", whose source isn't in this project"
	} else if len(frees) > 0 && !site.Partial {
		r.explain(&site, e, frees[0])
	}
	return append(out, site)
}

// canClimb reports whether f can lead to more of e: its function isn't one e
// went through already, and f isn't deep in the app's data, where what an object
// was made with is another object's.
func (e nativeEvent) canClimb(f nativeFree) bool {
	made := slices.IndexFunc(e.levels, func(l nativeLevel) bool { return l.fn.Ctor })
	if made >= 0 && len(e.levels)-made > nativeMaxMade {
		return false
	}
	return !slices.ContainsFunc(e.levels, func(l nativeLevel) bool { return l.fn == f.fn })
}

func distinctNames(sites []extract.CallSite) map[string]bool {
	out := map[string]bool{}
	for _, s := range sites {
		if s.Name != "" {
			out[s.Name] = true
		}
	}
	return out
}

// climbable orders frees: the functions' parameters first, then what the object
// the event is sent from was made with, then what another object was.
func climbable(frees []nativeFree) []nativeFree {
	rank := func(f nativeFree) int {
		switch {
		case !f.fn.Ctor:
			return 0
		case f.own:
			return 1
		}
		return 2
	}
	out := slices.Clone(frees)
	slices.SortStableFunc(out, func(a, b nativeFree) int { return rank(a) - rank(b) })
	return out
}

// eventProperties are the properties e sends. The ones its callers pass are
// those of all of them.
func (r *nativeReader) eventProperties(e nativeEvent) (map[string]extract.PropType, string) {
	if e.props == nil {
		return nil, ""
	}
	props := map[string]extract.PropType{}
	expr := ""
	var frees []nativeFree
	r.fresh(func() {
		env := e.env(r)
		r.frees = nil
		if !properties(r.within(r.eval(e.props, env), e.within, e.props, env), props) {
			expr = shortText(e.props)
			frees = r.frees
		}
	})
	if expr != "" && len(e.levels) < nativeMaxHelpers {
		for _, f := range climbable(frees) {
			if !f.hard || f.fn.Ctor && !f.own || !e.canClimb(f) {
				continue
			}
			settled, some := true, false
			for _, c := range r.callersOf(f.fn) {
				if c.node != nil && inside(c.node, f.fn) {
					continue
				}
				next := e
				next.levels = append(slices.Clone(e.levels), nativeLevel{f.fn, c})
				more, unread := r.eventProperties(next)
				settled, some = settled && unread == "", true
				for k, t := range more {
					if old, ok := props[k]; ok && old != t && t != extract.PropDynamic && old != extract.PropDynamic {
						t = extract.PropDynamic
					} else if ok && t == extract.PropDynamic {
						t = old
					}
					props[k] = t
				}
			}
			if some {
				if settled {
					expr = ""
				}
				break
			}
		}
	}
	if len(props) == 0 {
		return nil, expr
	}
	return props, expr
}

func funcLabel(f *code.Func) string {
	if f.Owner != nil && f.Name != "" && !f.Ctor {
		return f.Owner.Name + "." + f.Name
	}
	return cmp.Or(f.Name, "its function")
}

// declared reports whether wrappers lists f.
func (r *nativeReader) declared(f *code.Func) bool {
	return slices.ContainsFunc(r.cfg.Wrappers, func(w config.WrapperConfig) bool {
		if w.Method != "" {
			return w.Method == f.Name
		}
		owner, name := "", w.Name
		if i := strings.LastIndexByte(w.Name, '.'); i >= 0 {
			owner, name = w.Name[:i], w.Name[i+1:]
		}
		if f.Ctor {
			return owner == "" && f.Name == name
		}
		return name == f.Name && name != "" && (owner == "" || f.Owner != nil && (owner == f.Owner.Name || strings.HasPrefix(owner, f.Owner.Name+".") || strings.HasSuffix(f.Owner.Path, owner)))
	})
}

// climb reads e for each call of f's function. ok is false when there are none.
func (r *nativeReader) climb(e nativeEvent, f nativeFree) (out []extract.CallSite, ok bool) {
	ok = len(e.levels) == 0 && r.declared(f.fn)
	for _, c := range r.callersOf(f.fn) {
		if c.node != nil && r.listed[c.node] {
			ok = true
			continue // wrappers has it
		}
		if c.node != nil && inside(c.node, f.fn) {
			continue // it calls itself
		}
		next := e
		next.levels = append(slices.Clone(e.levels), nativeLevel{f.fn, c})
		if !c.still && (!f.fn.Ctor || !e.moved || f.own && !argued(e)) && !(f.fn.Ctor && !f.own) {
			next.moved = true
			s := r.site(c.node)
			next.site.File, next.site.Line, next.site.Col = s.File, s.Line, s.Col
			next.site.Enclosing, next.site.EnclosingIsType = s.Enclosing, s.EnclosingIsType
			next.site.ResolvedFrom = funcLabel(f.fn)
			next.site.NameExpr = shortText(c.node)
			if at := f.param; at >= 0 && at < len(f.fn.Params) {
				if as := match(f.fn, c.args); as != nil && len(as[at]) > 0 {
					next.site.NameExpr = shortText(c.args[as[at][0]].X)
				}
			}
		}
		out = append(out, r.follow(next)...)
		ok = true
		if f.fn.Ctor && !f.own && len(distinctNames(out)) > nativeMaxGuess {
			break // follow drops them
		}
	}
	return out, ok
}

// argued reports whether a caller already gave the event part of its name, which
// makes that caller its place.
func argued(e nativeEvent) bool {
	return slices.ContainsFunc(e.levels, func(l nativeLevel) bool { return !l.fn.Ctor && l.fn.Lambda == nil })
}

func inside(n *code.Node, f *code.Func) bool {
	if n.Scope.Func == f {
		return true
	}
	for p := n; p != nil; p = p.Parent {
		if (p.Kind == code.Lambda || p.Kind == code.LocalFunc) && p.Func == f {
			return true
		}
	}
	return false
}

// callersOf are the calls of f that the source settles.
func (r *nativeReader) callersOf(f *code.Func) []nativeCaller {
	if cs, ok := r.callers[f]; ok {
		return cs
	}
	r.callers[f] = nil
	var out []nativeCaller
	switch {
	case f.Ctor:
		out = r.makers(f)
	case f.Lambda != nil && f.Lambda.Kind == code.Lambda:
		out = r.flows(f.Lambda, map[*code.Node]bool{}, 0)
	default:
		names := []string{f.Name}
		if f.Name == "invoke" || f.Name == "callAsFunction" {
			names = append(names, r.x.namesFor(f.Owner)...)
		}
		for _, name := range r.x.importNames(names, f) {
			for _, c := range r.x.calls[name] {
				if v, ok := r.calls(c, f); ok {
					n := nativeCaller{node: c, scope: c.Scope, args: c.Args}
					if v.this != nil && !v.this.own {
						n.this = v.this
					}
					if c.X.Kind == code.Member {
						n.recv, n.this = c.X.X, nil
						if c.X.X == nil || c.X.X.Kind == code.Super {
							n.recv = nil
						}
						if f.Name == "invoke" || f.Name == "callAsFunction" {
							n.recv = c.X
						}
					}
					out = append(out, n)
				}
			}
			for _, ref := range r.x.refs[name] {
				var vs []nativeValue
				r.fresh(func() {
					if ref.Kind == code.Ident {
						vs = r.lookup(ref, ref.Name, nil, true)
					} else if ref.Kind == code.Member {
						vs = r.member(ref, nil, true)
					} else {
						vs = r.eval(ref, nil)
					}
				})
				if slices.ContainsFunc(vs, func(v nativeValue) bool { return v.k == nFunc && r.reaches(v.f, f) }) {
					out = append(out, r.flows(ref, map[*code.Node]bool{}, 0)...)
				}
			}
		}
	}
	r.callers[f] = out
	return out
}

// importNames adds what f is imported as elsewhere.
func (x *nativeIndex) importNames(names []string, f *code.Func) []string {
	if f.File.Swift || f.Owner != nil && f.Owner.Kind != "object" {
		return names
	}
	for _, g := range x.files {
		for _, im := range g.Imports {
			if im.Alias != "" && strings.HasSuffix(im.Path, "."+f.Name) && !slices.Contains(names, im.Alias) {
				names = append(names, im.Alias)
			}
		}
	}
	return names
}

// namesFor are the names things of type t have, by which an operator is called.
func (x *nativeIndex) namesFor(t *code.Type) []string {
	var out []string
	add := func(name, typ string, s *code.Scope) {
		if typ != "" && !slices.Contains(out, name) && strings.Contains(typ, t.Name) && x.isA(t, x.typeOf(typ, s)) {
			out = append(out, name)
		}
	}
	var visit func(t *code.Type)
	params := func(f *code.Func, s *code.Scope) {
		for _, p := range f.Params {
			add(p.Name, p.Type, s)
		}
	}
	visit = func(t *code.Type) {
		s := &code.Scope{File: t.File, Type: t}
		for _, f := range slices.Concat(t.Ctors, t.Funcs) {
			params(f, s)
		}
		for _, p := range t.Props {
			add(p.Name, p.Type, s)
			if p.Value != nil && p.Value.Kind == code.Call && calledName(p.Value) == t.Name {
				add(p.Name, t.Name, s)
			}
		}
		for _, in := range t.Types {
			visit(in)
		}
	}
	for _, f := range x.files {
		for _, t := range f.Types {
			visit(t)
		}
		for _, fn := range f.Funcs {
			params(fn, &code.Scope{File: f})
		}
		for _, p := range f.Props {
			add(p.Name, p.Type, &code.Scope{File: f})
		}
	}
	return append(out, t.Name)
}

// calls reports whether c is a call of f, and what it's called on.
func (r *nativeReader) calls(c *code.Node, f *code.Func) (nativeValue, bool) {
	if match(f, c.Args) == nil {
		return nativeValue{}, false
	}
	for _, v := range r.static(c) {
		if v.k == nFunc && r.reaches(v.f, f) {
			return v, true
		}
	}
	return nativeValue{}, false
}

// reaches reports whether calling g can run f: they are the same function, f
// overrides g, or they are the same declared in two build variants.
func (r *nativeReader) reaches(g, f *code.Func) bool {
	if g == f {
		return true
	}
	if g.Name != f.Name || len(g.Params) != len(f.Params) || g.Ctor != f.Ctor {
		return false
	}
	if g.Owner == nil || f.Owner == nil {
		return g.Owner == nil && f.Owner == nil && g.Recv == f.Recv && g.File.Package == f.File.Package && g.File != f.File && !f.File.Swift
	}
	return r.x.isA(f.Owner, g.Owner) && sameLabels(g, f) && r.x.sameTypes(g, f)
}

// makers are the places that make an object with the constructor f.
func (r *nativeReader) makers(f *code.Func) []nativeCaller {
	t := f.Owner
	var out []nativeCaller
	for _, c := range t.Cases {
		if match(f, c.Args) != nil && !t.File.Swift {
			out = append(out, nativeCaller{args: c.Args, scope: &code.Scope{File: t.File, Type: t}, still: true, this: &nativeValue{k: nCase, t: t, c: c, args: c.Args, ctor: f}})
		}
	}
	for _, s := range r.x.subs[t] {
		if s.File.Test {
			continue
		}
		if args, ok := r.superArgs(s, t, nil); ok && match(f, args) != nil {
			out = append(out, nativeCaller{args: args, scope: &code.Scope{File: s.File, Type: s}, still: true})
		}
	}
	names := []string{t.Name}
	if t.File.Swift {
		names = append(names, "init")
	}
	for _, name := range names {
		for _, c := range r.x.calls[name] {
			if c.X.Kind == code.Member && c.X.X != nil && c.X.X.Kind == code.Super {
				continue // superArgs has it
			}
			for _, v := range r.static(c) {
				if v.k == nFunc && v.f.Ctor && (v.f == f || !f.File.Swift && v.f.Owner != nil && v.f.Owner.Path == t.Path && len(v.f.Params) == len(f.Params)) {
					out = append(out, nativeCaller{node: c, scope: c.Scope, args: c.Args})
					break
				}
			}
		}
	}
	return out
}

// flows are the calls of the function n is, a lambda or a reference, followed
// through the variables, properties and parameters it's given to.
func (r *nativeReader) flows(n *code.Node, seen map[*code.Node]bool, hops int) []nativeCaller {
	if seen[n] || hops > nativeMaxHelpers {
		return nil
	}
	seen[n] = true
	p, child := n.Parent, n
	for p != nil && (p.Kind == code.If && child != p.X || p.Kind == code.Elvis || p.Kind == code.Cast) {
		p, child = p.Parent, p
	}
	switch {
	case p == nil:
		if prop := n.Scope.Prop; prop != nil && n.Scope.Func == nil {
			return r.propCalls(prop, seen, hops)
		}
	case p.Kind == code.Call && p.X == child:
		return []nativeCaller{{node: p, scope: p.Scope, args: p.Args}}
	case p.Kind == code.Member && p.X == child && p.Name == "invoke" && p.Parent != nil && p.Parent.Kind == code.Call:
		return []nativeCaller{{node: p.Parent, scope: p.Scope, args: p.Parent.Args}}
	case p.Kind == code.Call:
		if f, i := r.argTarget(p, child); f != nil {
			return r.paramCalls(f, i, seen, hops+1)
		}
	case p.Kind == code.Var && len(p.Names) == 1:
		var out []nativeCaller
		if b := p.Parent; b != nil {
			for _, id := range identsOf(b, p.Names[0], p.End) {
				out = append(out, r.flows(id, seen, hops)...)
			}
		}
		return out
	case p.Kind == code.Assign && p.Y == child && p.X != nil:
		var out []nativeCaller
		for _, prop := range r.propsAt(p.X) {
			out = append(out, r.propCalls(prop, seen, hops)...)
		}
		return out
	}
	return nil
}

// propsAt are the properties the expression n, a name or X.name, is.
func (r *nativeReader) propsAt(n *code.Node) []*code.Prop {
	var t *code.Type
	switch {
	case n.Kind == code.Ident || n.Kind == code.Member && n.X != nil && n.X.Kind == code.This:
		t = r.x.home(n.Scope)
	case n.Kind == code.Member && n.X != nil:
		var vs []nativeValue
		r.fresh(func() { vs = r.eval(n.X, nil) })
		if len(vs) == 1 {
			t = vs[0].t
		}
	}
	if t == nil {
		return nil
	}
	if p := r.x.propOf(t, n.Name, 0); p != nil {
		return []*code.Prop{p}
	}
	return nil
}

// identsOf are the uses of name in b, after from.
func identsOf(b *code.Node, name string, from uint) []*code.Node {
	var out []*code.Node
	code.Walk(b, func(n *code.Node) bool {
		if n.Kind == code.Ident && n.Name == name && n.Start >= from {
			out = append(out, n)
		}
		return true
	})
	return out
}

// paramCalls are the calls of f's parameter at, a function.
func (r *nativeReader) paramCalls(f *code.Func, at int, seen map[*code.Node]bool, hops int) []nativeCaller {
	p := f.Params[at]
	var out []nativeCaller
	for _, id := range identsOf(f.Body, p.Name, 0) {
		out = append(out, r.flows(id, seen, hops)...)
	}
	if f.Ctor && f.Owner != nil {
		if p.Prop {
			out = append(out, r.propCalls(&code.Prop{Name: p.Name, Owner: f.Owner, File: f.File}, seen, hops)...)
		}
		return out
	}
	if f.Body == nil && f.Owner != nil { // an interface's
		for _, t := range r.x.under(f.Owner) {
			for _, g := range t.Funcs {
				if g.Name == f.Name && len(g.Params) == len(f.Params) && g.Body != nil && !t.File.Test {
					out = append(out, r.paramCalls(g, at, seen, hops+1)...)
				}
			}
		}
	}
	return out
}

// propCalls are the calls of the function the property p holds.
func (r *nativeReader) propCalls(p *code.Prop, seen map[*code.Node]bool, hops int) []nativeCaller {
	var out []nativeCaller
	is := func(n *code.Node) bool {
		if p.Owner == nil {
			var v []nativeValue
			r.fresh(func() { v, _ = r.local(n, n.Name, nil, false) })
			return v == nil && r.x.visible(p.Name, p.File, n.Scope.File)
		}
		if n.Kind == code.Ident {
			return r.x.isA(r.x.home(n.Scope), p.Owner) && !hidden(n, p.Name)
		}
		var vs []nativeValue
		r.fresh(func() { vs = r.eval(n.X, nil) })
		return slices.ContainsFunc(vs, func(v nativeValue) bool { return v.t != nil && r.x.isA(v.t, p.Owner) })
	}
	for _, c := range r.x.calls[p.Name] {
		if c.X.Kind == code.Member && c.X.X == nil || !is(c.X) {
			continue
		}
		out = append(out, nativeCaller{node: c, scope: c.Scope, args: c.Args})
	}
	for _, c := range r.x.calls["invoke"] {
		if on := c.X.X; on != nil && on.Name == p.Name && (on.Kind == code.Ident || on.Kind == code.Member && on.X != nil) && is(on) {
			out = append(out, nativeCaller{node: c, scope: c.Scope, args: c.Args})
		}
	}
	// Handed on to another function.
	if p.Owner != nil {
		for _, f := range slices.Concat(p.Owner.Funcs, p.Owner.Ctors) {
			for _, id := range identsOf(f.Body, p.Name, 0) {
				if id.Parent != nil && id.Parent.Kind == code.Call && id.Parent.X != id && is(id) {
					out = append(out, r.flows(id, seen, hops+1)...)
				}
			}
		}
		for _, q := range p.Owner.Props {
			for _, f := range append(slices.Clone(q.Sets), q.Get) {
				if f == nil {
					continue
				}
				for _, id := range identsOf(f.Body, p.Name, 0) {
					if id.Parent != nil && id.Parent.Kind == code.Call && id.Parent.X != id && is(id) {
						out = append(out, r.flows(id, seen, hops+1)...)
					}
				}
			}
		}
	}
	return out
}

// explain says why a helper's names aren't known, and what to declare when calls
// that look like the helper's were seen.
func (r *nativeReader) explain(s *extract.CallSite, e nativeEvent, f nativeFree) {
	fn := f.fn
	name := fn.Name
	if name == "" || f.param < 0 || fn.Ctor {
		return
	}
	var loose []*code.Node
	for _, c := range r.x.calls[name] {
		if (match(fn, c.Args) != nil || len(c.Args) > f.param && !fn.File.Swift) && len(r.static(c)) == 0 && !inside(c, fn) && r.plausible(c, fn) {
			loose = append(loose, c)
		}
	}
	if len(loose) == 0 {
		s.Unread = name + " takes it from its caller, and no call of " + name + " was found"
		return
	}
	p := fn.Params[f.param]
	arg, misfits := r.wrapperArg(fn, f.param, loose, func(c *code.Node, ref *symbols.ArgRef) *code.Node {
		return r.event(c, symbols.Symbol{NameArg: ref}, c.Args, name).name
	})
	if at := memberPath(e.name, p.Name); at != "" && len(e.levels) == 0 {
		arg.Path = at
	}
	misfit := ""
	if n := len(misfits); n > 0 {
		misfit = fmt.Sprintf("; name_arg doesn't fit %d of these %d call(s), such as %s:%d", n, len(loose), misfits[0].Scope.File.Path, misfits[0].Line)
	}
	var receivers []string
	bare := false
	for _, c := range loose {
		if c.X.Kind == code.Ident {
			bare = true
			continue
		}
		if on := chain(c.X.X); on != "" && !slices.Contains(receivers, on) {
			receivers = append(receivers, on)
		}
	}
	slices.Sort(receivers)
	c := loose[0]
	s.Unread = fmt.Sprintf("%s takes it from its caller, and the CLI can't tell whether %d call(s) of a %s are calls of this one (the first is %s:%d)", name, len(loose), name, c.Scope.File.Path, c.Line)
	if len(receivers) == 0 && !bare {
		return
	}
	s.Fix = fmt.Sprintf("\x00%p", fn)
	u := r.unread[s.Fix]
	if u == nil {
		u = &nativeUnreadHelper{fn: fn, name: arg, param: f.param, calls: loose, fix: func(props, note string) string {
			return wrappersFix(name, receivers, bare, "name_arg: "+argText(arg)+props, misfit+note)
		}}
		r.unread[s.Fix] = u
	}
	if argText(u.name) != argText(arg) {
		u.mixed = true
		u.other = u.other || f.param != u.param || u.name.Path != "" && arg.Path != ""
	}
	u.events = append(u.events, e)
}

// withFixes is sites with the Fix of each helper that explain left for later.
func (r *nativeReader) withFixes(sites []extract.CallSite) []extract.CallSite {
	fixes := map[string]string{}
	for i, s := range sites {
		u := r.unread[s.Fix]
		if u == nil {
			continue
		}
		if fixes[s.Fix] == "" {
			props, hidden := r.propsArg(u.events, u.fn, u.name, u.calls)
			if u.mixed {
				props, hidden = "", hidden || props != ""
			}
			note := ""
			if u.other {
				note = otherEvent
			}
			if hidden {
				note += hiddenProps
			}
			fixes[s.Fix] = u.fix(props, note)
		}
		sites[i].Fix = fixes[s.Fix]
	}
	return sites
}

// wrapperArg is fn's parameter at i as wrappers gives it: a Swift label, or a
// position. A call that names or leaves out others can have it at another
// position, so it's the one with which read finds the parameter in most of calls.
// misfits are the rest.
func (r *nativeReader) wrapperArg(fn *code.Func, i int, calls []*code.Node, read func(*code.Node, *symbols.ArgRef) *code.Node) (ref *symbols.ArgRef, misfits []*code.Node) {
	tries := []*symbols.ArgRef{{Positional: &i}}
	if l := fn.Params[i].Label; fn.File.Swift && l != "_" {
		tries = []*symbols.ArgRef{{Named: l}}
	} else {
		for j := range fn.Params {
			if j != i {
				tries = append(tries, &symbols.ArgRef{Positional: &j})
			}
		}
	}
	for _, try := range tries {
		var bad []*code.Node
		for _, c := range calls {
			as := match(fn, c.Args)
			if as == nil {
				continue // not a call of it
			}
			var want *code.Node
			if len(as[i]) > 0 {
				want = c.Args[as[i][0]].X
			}
			if read(c, try) != want {
				bad = append(bad, c)
			}
		}
		if ref == nil || len(bad) < len(misfits) {
			ref, misfits = try, bad
		}
	}
	return ref, misfits
}

func argText(a *symbols.ArgRef) string {
	out := a.Named
	if a.Positional != nil {
		out = fmt.Sprint(*a.Positional)
	}
	if a.Path != "" {
		out += "." + a.Path
	}
	return out
}

// propsArg is the rest of the entry that declares fn, after name: the argument
// the properties of events, which fn sends, are. It's empty, and hidden is true,
// when they may have properties that it can't show are one argument in every call.
func (r *nativeReader) propsArg(events []nativeEvent, fn *code.Func, name *symbols.ArgRef, calls []*code.Node) (arg string, hidden bool) {
	param, path := -1, ""
	for _, e := range events {
		if e.props == nil || noProps(e.props) {
			continue
		}
		at, within := propsPlace(e, fn)
		if at < 0 || param >= 0 && (at != param || within != path) {
			return "", true
		}
		param, path = at, within
	}
	if param < 0 {
		return "", false
	}
	ref, misfits := r.wrapperArg(fn, param, calls, func(c *code.Node, ref *symbols.ArgRef) *code.Node {
		return r.event(c, symbols.Symbol{NameArg: name, PropsArg: ref}, c.Args, fn.Name).props
	})
	if len(misfits) > 0 {
		return "", true
	}
	ref.Path = path
	for _, c := range calls {
		if match(fn, c.Args) == nil {
			continue
		}
		want, unread := map[string]extract.PropType{}, ""
		for _, sent := range events {
			sent.levels = append(slices.Clone(sent.levels), nativeLevel{fn, nativeCaller{node: c, scope: c.Scope, args: c.Args}})
			props, expr := r.eventProperties(sent)
			maps.Copy(want, props)
			unread = cmp.Or(unread, expr)
		}
		got, missed := r.eventProperties(r.event(c, symbols.Symbol{NameArg: name, PropsArg: ref}, c.Args, fn.Name))
		if (unread == "") != (missed == "") || !maps.Equal(want, got) {
			return "", true
		}
	}
	return ", props_arg: " + argText(ref), false
}

// noProps reports whether n is written as nothing: null, nil, [:] or emptyMap().
func noProps(n *code.Node) bool {
	switch n.Kind {
	case code.Null:
		return true
	case code.Map:
		return len(n.Kids) == 0
	case code.Call:
		return len(n.Args) == 0 && n.X != nil && n.X.Kind == code.Ident && (n.X.Name == "emptyMap" || n.X.Name == "mapOf")
	}
	return false
}

// propsPlace is the parameter of fn that e's properties are, and where they are in
// it. The parameter is -1 when the source doesn't hand it on as it is.
func propsPlace(e nativeEvent, fn *code.Func) (param int, path string) {
	n, within := e.props, e.within
	for i := 0; ; i++ {
		in := fn
		if i < len(e.levels) {
			in = e.levels[i].fn
		}
		at, before := handedOn(n, in)
		if at < 0 {
			return -1, ""
		}
		within = append(before, within...)
		if i == len(e.levels) {
			return at, strings.Join(within, ".")
		}
		args := e.levels[i].caller.args
		as := match(in, args)
		if as == nil || len(as[at]) != 1 {
			return -1, ""
		}
		n = args[as[at][0]].X
	}
}

// handedOn is the parameter of fn that n, in fn's body, is, and where n is in it:
// itself, a property, or a variable holding one of those, with nothing in the
// way that could change it. It's -1 for anything else.
func handedOn(n *code.Node, fn *code.Func) (param int, path []string) {
	var held []string // the variables gone through
	for n != nil {
		switch n.Kind {
		case code.Cast:
			n = n.X
		case code.Elvis:
			if n.Y == nil || !noProps(n.Y) {
				return -1, nil
			}
			n = n.X
		case code.Member:
			path = append([]string{n.Name}, path...)
			n = n.X
		case code.Ident:
			value, ok := heldBy(fn, n.Name)
			if !ok {
				return -1, nil
			}
			if value != nil && !slices.Contains(held, n.Name) {
				held = append(held, n.Name)
				n = value
				continue
			}
			i := slices.IndexFunc(fn.Params, func(p code.Param) bool { return p.Name == n.Name })
			if i < 0 || fn.Params[i].Vararg || fn.Params[i].Default != nil && !noProps(fn.Params[i].Default) {
				return -1, nil
			}
			return i, path
		default:
			return -1, nil
		}
	}
	return -1, nil
}

// heldBy is what the variable name in fn's body is given, or nil when there is no
// such variable. ok is false when it can be something else too, or is changed,
// itself or by another name it's given.
func heldBy(fn *code.Func, name string) (value *code.Node, ok bool) {
	ok = true
	found := false
	names := []string{name}
	code.Walk(fn.Body, func(n *code.Node) bool { // val m = p
		if (n.Kind == code.Var || n.Kind == code.Bind) && len(n.Names) == 1 && !n.Taken {
			x := n.X
			for x != nil && (x.Kind == code.Cast || x.Kind == code.Elvis) {
				x = x.X
			}
			if x != nil && x.Kind == code.Ident && slices.Contains(names, x.Name) {
				names = append(names, n.Names[0])
			}
		}
		return true
	})
	root := func(n *code.Node) bool {
		for n != nil && (n.Kind == code.Member || n.Kind == code.Index) {
			n = n.X
		}
		return n != nil && n.Kind == code.Ident && slices.Contains(names, n.Name)
	}
	src := fn.File.Src
	code.Walk(fn.Body, func(n *code.Node) bool {
		switch n.Kind {
		case code.Var, code.Bind:
			if slices.Contains(n.Names, name) {
				ok = ok && !found && !n.Taken && len(n.Names) == 1
				value, found = n.X, true
				if n.X == nil && n.Kind == code.Var {
					ok = false // given later
				}
			}
		case code.For, code.CasePattern:
			ok = ok && !slices.Contains(n.Names, name)
		case code.Assign:
			ok = ok && !root(n.X)
		case code.Call:
			// p.put(...), or a method of its own.
			ok = ok && !(n.X != nil && n.X.Kind == code.Member && root(n.X.X))
			for i, a := range n.Args {
				if a.X == nil {
					continue
				}
				if i == 0 && n.X != nil && n.X.Kind == code.Ident && n.X.Name == "with" { // with(p) { put(...) }
					ok = ok && !root(a.X)
				}
				if at := int(a.X.Start); fn.File.Swift && at > 0 && at <= len(src) && src[at-1] == '&' { // change(&p)
					ok = ok && !root(a.X)
				}
			}
		case code.Lambda, code.LocalFunc:
			ok = ok && !(n.Func != nil && slices.ContainsFunc(n.Func.Params, func(p code.Param) bool { return p.Name == name }))
		}
		return true
	})
	return value, ok
}

// plausible reports whether c, a call of something the CLI can't see, could be
// one of fn: a bare call can't be an instance's method.
func (r *nativeReader) plausible(c *code.Node, fn *code.Func) bool {
	if c.X.Kind == code.Ident {
		return fn.Owner == nil && fn.Recv == "" && r.x.visible(fn.Name, fn.File, c.Scope.File)
	}
	if c.X.X == nil || chain(c.X.X) == "" || fn.Owner == nil && fn.Recv == "" {
		return false
	}
	known := false
	r.fresh(func() {
		for _, v := range r.eval(c.X.X, nil) {
			known = known || v.k != nSome || v.t != nil || v.typ != "" && plainType(v.typ)
		}
	})
	return !known
}

// memberPath is key for param.key.
func memberPath(n *code.Node, param string) string {
	var out []string
	for ; n != nil && n.Kind == code.Member; n = n.X {
		out = append([]string{n.Name}, out...)
	}
	if n == nil || n.Kind != code.Ident || n.Name != param {
		return ""
	}
	return strings.Join(out, ".")
}

var javaEvent = regexp.MustCompile(`\bAppStorys\s*\.\s*(?:INSTANCE\s*\.\s*|getInstance\(\)\s*\.\s*)?trackEvents\s*\(`)

// javaEvents reports the events a Java file sends, which the CLI can't read.
func javaEvents(src []byte, rel string) []extract.CallSite {
	var out []extract.CallSite
	for _, m := range javaEvent.FindAllIndex(src, -1) {
		before := string(src[:m[0]])
		line := before[strings.LastIndexByte(before, '\n')+1:]
		if strings.Contains(line, "//") || strings.HasPrefix(strings.TrimSpace(line), "*") {
			continue
		}
		out = append(out, extract.CallSite{
			Kind: "event", Dynamic: true, File: rel, Line: strings.Count(before, "\n") + 1, Col: len(line) + 1, Via: "AppStorys.trackEvents", Platform: project.Android,
			Unread: "it is sent from a Java file, and the CLI reads only Kotlin",
		})
	}
	return out
}

// nativeFile is what one source file gives the scan.
type nativeFile struct {
	code  *code.File
	sites []extract.CallSite
}

var androidTestFile = regexp.MustCompile(`(^|/)src/(test|androidTest|testFixtures|sharedTest)[^/]*/`)

// scanAndroid finds the SDK's calls in an Android app's Kotlin and layout files,
// and the events its helpers send.
func scanAndroid(app *App, files []string, sm *symbols.Map, opts extract.Options) ([]extract.CallSite, error) {
	pool, err := parse.NewPool(kotlin.Language(), 0)
	if err != nil {
		return nil, fmt.Errorf("starting parser pool: %w", err)
	}
	defer pool.Close()
	var sites []extract.CallSite
	var kt []string
	for _, rel := range files {
		if filepath.Ext(rel) != ".xml" {
			kt = append(kt, rel)
			continue
		}
		found, err := scanAndroidLayoutXML(app, rel)
		if err != nil {
			return nil, err
		}
		sites = append(sites, found...)
	}
	read, err := inParallel(kt, func(rel string) (nativeFile, error) {
		src, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(rel)))
		if err != nil {
			return nativeFile{}, fmt.Errorf("reading %s: %w", rel, err)
		}
		tree, clean, types, err := kotlin.Parse(func(b []byte) (*sitter.Tree, error) { return pool.Parse(context.Background(), b) }, src)
		if err != nil {
			return nativeFile{}, fmt.Errorf("parsing %s: %w", rel, err)
		}
		defer tree.Close()
		f := nativeFile{code: kotlin.Code(tree, src, types, rel)}
		f.code.Test = androidTestFile.MatchString(rel)
		f.sites = extract.Match(kotlin.Extract(tree, clean), rel, src, project.Android, sm, kotlin.LiteralReader{}, opts)
		return f, nil
	})
	if err != nil {
		return nil, err
	}
	var all []*code.File
	for _, f := range read {
		all = append(all, f.code)
		sites = append(sites, f.sites...)
	}
	java, err := parse.Walk(app.Root, parse.WalkOptions{Include: []string{"*.java"}})
	if err != nil {
		return nil, fmt.Errorf("listing files: %w", err)
	}
	for _, rel := range java {
		if androidTestFile.MatchString(rel) {
			continue
		}
		src, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		all = append(all, javaConstants(src, rel))
		sites = append(sites, javaEvents(src, rel)...)
	}
	resources, err := parse.Walk(app.Root, parse.WalkOptions{Include: []string{"**/res/values/*.xml"}})
	if err != nil {
		return nil, fmt.Errorf("listing files: %w", err)
	}
	x := newNativeIndex(all)
	x.strings = androidStrings(app.Root, resources)
	r := newNativeReader(x, *app.Config, project.Android, sm)
	return r.replaceEvents(sites, func(string) bool { return true }), nil
}

// iosTestFile are the Swift files of an app's tests.
var iosTestFile = regexp.MustCompile(`(^|/)[^/]*(Tests?|TestUtils|Mocks)/|(Tests?|Mock)\.swift$`)

// scanIOS finds the SDK's calls in an iOS app's Swift files, and the events its
// helpers send, those in its frameworks and local packages included.
func scanIOS(app *App, files []string, sm *symbols.Map, opts extract.Options) ([]extract.CallSite, error) {
	pool, err := parse.NewPool(swift.Language(), 0)
	if err != nil {
		return nil, fmt.Errorf("starting parser pool: %w", err)
	}
	defer pool.Close()
	kept := map[string]bool{}
	for _, f := range files {
		kept[f] = true
	}
	modules, err := project.IOSModuleFiles(app.Root)
	if err != nil {
		return nil, fmt.Errorf("listing files: %w", err)
	}
	files = slices.Clone(files)
	for _, f := range append(modules, project.IOSOutsidePackages(app.Root)...) {
		if !kept[f] {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	read, err := inParallel(files, func(rel string) (nativeFile, error) {
		src, err := os.ReadFile(filepath.Join(app.Root, filepath.FromSlash(rel)))
		if err != nil {
			return nativeFile{}, fmt.Errorf("reading %s: %w", rel, err)
		}
		tree, err := pool.Parse(context.Background(), swift.Readable(src))
		if err != nil {
			return nativeFile{}, fmt.Errorf("parsing %s: %w", rel, err)
		}
		defer tree.Close()
		f := nativeFile{code: swift.Code(tree, src, rel)}
		f.code.Test = iosTestFile.MatchString(rel)
		if kept[rel] {
			f.sites = extract.Match(swift.Extract(tree, src), rel, src, project.IOS, sm, swift.LiteralReader{}, opts)
		}
		return f, nil
	})
	if err != nil {
		return nil, err
	}
	var all []*code.File
	var sites []extract.CallSite
	for _, f := range read {
		all = append(all, f.code)
		sites = append(sites, f.sites...)
	}
	r := newNativeReader(newNativeIndex(all), *app.Config, project.IOS, sm)
	return r.replaceEvents(sites, func(string) bool { return true }), nil
}

// replaceEvents puts the events of the whole app in the place of those found one
// file at a time, and adds the SDK calls that go by another name.
func (r *nativeReader) replaceEvents(sites []extract.CallSite, at func(string) bool) []extract.CallSite {
	out := slices.DeleteFunc(sites, func(s extract.CallSite) bool {
		return s.Kind == "event" && s.Unread == "" || s.Kind != "event" && s.Dynamic && isConfigHelperBody(r.cfg, s)
	})
	out = append(out, r.renamed(out, at)...)
	out = append(out, r.events(at)...)
	slices.SortStableFunc(out, func(a, b extract.CallSite) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col))
	})
	return out
}

// renamed are the SDK's other calls, init and screens, where the SDK goes by a
// name extract.Match doesn't know.
func (r *nativeReader) renamed(have []extract.CallSite, at func(string) bool) []extract.CallSite {
	var out []extract.CallSite
	for _, sym := range r.sm.Symbols {
		method, ok := strings.CutPrefix(sym.Call, r.sdkName+".")
		if !ok || sym.Concept == "event" || strings.Contains(method, ".") {
			continue
		}
		for _, c := range r.x.calls[method] {
			if !at(c.Scope.File.Path) || r.sdkCall(c) != method {
				continue
			}
			s := r.site(c)
			s.Kind, s.Via = sym.Concept, sym.Call
			if slices.ContainsFunc(have, func(h extract.CallSite) bool {
				return h.Kind == s.Kind && h.File == s.File && h.Line == s.Line && h.Col == s.Col
			}) {
				continue
			}
			if sym.NameArg != nil {
				n := nativeArg(c.Args, sym.NameArg, nil)
				var ss []string
				all := false
				if n != nil {
					r.fresh(func() { ss, all = texts(r.eval(n, nil)) })
					s.NameExpr = shortText(n)
				}
				if s.Dynamic = !all || len(ss) != 1; !s.Dynamic {
					s.Name = ss[0]
				}
			}
			if n := nativeArg(c.Args, sym.PositionsArg, nil); n != nil {
				r.fresh(func() {
					if ss, all := texts(r.items(r.eval(n, nil))); all {
						s.Position = strings.Join(ss, ",")
					}
				})
			}
			out = append(out, s)
		}
	}
	return out
}

// inParallel gives each of in to f, and returns the results in order.
func inParallel[A, B any](in []A, f func(A) (B, error)) ([]B, error) {
	out := make([]B, len(in))
	errs := make([]error, len(in))
	next := make(chan int)
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Go(func() {
			for i := range next {
				out[i], errs[i] = f(in[i])
			}
		})
	}
	for i := range in {
		next <- i
	}
	close(next)
	wg.Wait()
	return out, errors.Join(errs...)
}
