package cli

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

const firebaseAnalytics = "@react-native-firebase/analytics"

// analyticsPackages are the libraries whose event calls are leads. Crash and
// performance tools aren't analytics.
var analyticsPackages = []string{
	firebaseAnalytics, "@segment/analytics-react-native", "mixpanel-react-native", "@amplitude/analytics-react-native",
	"posthog-react-native", "@braze/react-native-sdk", "react-native-appsflyer", "react-native-moengage", "clevertap-react-native",
	"react-native-adjust", "react-native-fbsdk-next", "@rudderstack/rudder-sdk-react-native", "@aptabase/react-native",
}

// analyticsMethods are what those libraries call sending an event.
var analyticsMethods = []string{"track", "trackEvent", "logEvent", "logCustomEvent", "recordEvent", "capture"}

// eventNameKeys hold the name in the libraries that take an object: Amplitude's
// and AppsFlyer's.
var eventNameKeys = []string{"event_type", "eventName"}

// helperNameKeys hold it in what an app gives its own helper.
var helperNameKeys = []string{"name", "event", "eventName", "action"}

const (
	// The noun starts a word: not the metric of trackBiometric.
	eventHelperName = `(?i:track|capture|metric)|(?i:track|log|send|record|report|capture)(?:(?i:event|analytics|metric)|\w*(?:Event|Analytics|Metric|_(?i:event|analytics|metric)))\w*`

	rnMaxVendorSteps  = 5  // followed from a call to the library it's of
	rnMaxLeadEvidence = 10 // callers, or direct calls, that a lead lists
	rnMinNamedCalls   = 3  // for a function that is only named like a helper
	rnMaxFixText      = 60 // of source that a Fix repeats
)

var (
	rnNamedHelper  = regexp.MustCompile(`^(?:` + eventHelperName + `)$`)
	rnNamedCall    = regexp.MustCompile(`\b(` + eventHelperName + `)\s*(?:\?\.\s*)?(?:<[^()]*>\s*)?\(`)
	rnNamesAnEvent = regexp.MustCompile(`(?i)event|name|action`)
)

// analyticsLeads are the places that send events to other analytics and not to
// AppStorys. It sets x.events, so the leads that need it unset come first.
func analyticsLeads(app *App, inv rnInventory, r *rnEventReader) []Lead {
	sm, err := symbols.LoadPlatform(string(project.ReactNative))
	if err != nil {
		return nil // the scan, which comes first, reports it
	}
	inv.Index.events = r
	a := &rnAnalytics{
		r: r, x: inv.Index, sm: withConfigSymbols(sm, *app.Config), opts: extract.Options{ExtraReceivers: app.Config.Receivers},
		helpers: map[uintptr]*rnHelper{}, direct: map[string][]rnCall{}, seen: map[uintptr]*sitter.Node{}, library: map[uintptr]bool{}, storys: map[*ts.Module][]rnNamed{}, gets: map[*ts.Module][]rnNamed{}, sends: map[uintptr]rnFree{}, by: map[uintptr][]rnNamed{},
		contains: map[uintptr]bool{}, sent: map[uintptr]bool{}, callees: map[uintptr][]rnCallee{}, givers: map[string][]rnGiven{},
		indexed: map[string]bool{}, read: map[uintptr]bool{}, asked: map[string]bool{},
	}
	a.needles = rnScanNeedles(a.sm, *app.Config)
	r.indexCalls(nil) // only reads the files' text
	a.findSenders()
	a.libraryCalls()
	a.namedHelpers()
	a.fanOuts()
	return a.leads()
}

type rnAnalytics struct {
	r       *rnEventReader
	x       *rnIndex
	sm      *symbols.Map
	opts    extract.Options
	needles []string // one of them is in any file with an AppStorys call

	helpers map[uintptr]*rnHelper    // by function
	direct  map[string][]rnCall      // by library
	seen    map[uintptr]*sitter.Node // the library calls, and the name each sends
	library map[uintptr]bool         // the functions that give one the name they're given
	storys  map[*ts.Module][]rnNamed // the AppStorys event calls
	gets    map[*ts.Module][]rnNamed // those, and the calls of the app's functions that lead to one
	sends   map[uintptr]rnFree       // those functions, by the parameter
	by      map[uintptr][]rnNamed    // the calls each of them sends it with
	known   map[uintptr]bool         // settled's answer
	names   []string                 // the names of calls that look like a helper's
	asked   map[string]bool          // those of an unknown lead about a function that sends to AppStorys
	indexed map[string]bool          // the names index has read the calls of
	read    map[uintptr]bool         // and those calls

	// Answers already given, by function.
	contains map[uintptr]bool
	sent     map[uintptr]bool
	callees  map[uintptr][]rnCallee
	givers   map[string][]rnGiven
}

// rnHelper is a function that takes an event's name and sends it somewhere.
type rnHelper struct {
	param rnFree
	name  string   // the source of the name it sends, or "" when one can't be given
	props string   // and of the properties
	named int      // the calls that give it a name, when only its own name says it's a helper
	at    argPlace // and where they give it
	sends []rnCall // its calls to libraries, one for each
	pkgs  []string

	ways      *rnWays
	unsettled []string // what isn't known about calls that may reach it
	cond      string   // where it sends to AppStorys too, but only under a condition
}

// gives notes the name and properties of one of the helper's calls.
func (h *rnHelper) gives(first bool, name, props string) {
	switch {
	case first:
		h.name, h.props = name, props
	case h.name != name: // each of its calls sends its own
		h.name, h.props = "", ""
	case h.props == "":
		h.props = props
	case props != "" && h.props != props:
		h.props = ""
	}
}

func (h *rnHelper) sendsTo(pkg string, call rnCall) {
	if !slices.Contains(h.pkgs, pkg) {
		h.pkgs, h.sends = append(h.pkgs, pkg), append(h.sends, call)
	}
}

// libraryCalls finds the calls that send an event to a library: a helper's when
// the name depends on the function's parameter, direct ones otherwise.
func (a *rnAnalytics) libraryCalls() {
	defer func(p string) { a.x.platform = p }(a.x.platform)
	names := slices.Clone(analyticsMethods)
	for _, m := range a.modulesWith(analyticsMethods) { // export const send = client.track
		for name := range localNames(m, analyticsMethods) {
			if _, exported := m.Exports[name]; exported && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	for _, m := range a.modulesWith(names) {
		if !a.x.onlyWeb(m.File) {
			a.x.platform = rnPlatforms(m.File)[0]
			a.libraryCallsIn(m, names)
		}
	}
}

func (a *rnAnalytics) libraryCallsIn(m *ts.Module, names []string) {
	called := localNames(m, names)
	ts.Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		if n.Kind() == "call_expression" && called[calleeName(m, n)] {
			a.libraryCall(m, n)
		}
		return true
	})
}

func (a *rnAnalytics) libraryCall(m *ts.Module, n *sitter.Node) {
	v, ok := a.r.vendorOf(m, n.ChildByFieldName("function"), 0)
	if !ok || !slices.Contains(analyticsMethods, v.name) {
		return
	}
	args, at := ts.CallArgs(n), 0
	if v.pkg == firebaseAnalytics && !v.made {
		at = 1 // logEvent(getAnalytics(), name)
	}
	if len(args) <= at {
		return
	}
	a.seen[n.Id()] = a.libraryName(m, args[at])
	call := rnCall{Mod: m, Node: n}
	param, ok := a.nameParam(m, args[at])
	if !ok {
		fn := functionAround(n)
		if fn != nil && a.covered(m, fn) {
			return
		}
		a.direct[v.pkg] = append(a.direct[v.pkg], call)
		return
	}
	if a.declared(m, param.Fn) {
		return
	}
	a.library[param.Fn.Id()] = true
	sends, cond := a.sender(m, param.Fn, n)
	if sends && cond == "" {
		return
	}
	name, props := "", ""
	if v.pkg != "react-native-adjust" { // it takes an event object
		name = nameSource(m, a.libraryName(m, args[at]))
	}
	if len(args) > at+1 && v.pkg != "react-native-moengage" { // it takes a MoEProperties
		props = source(m, args[at+1], nil)
	}
	h := a.helpers[param.Fn.Id()]
	first := h == nil
	if first {
		h = &rnHelper{param: param}
		a.helpers[param.Fn.Id()] = h
	}
	h.cond = cmp.Or(h.cond, cond)
	h.gives(first, name, props)
	h.sendsTo(v.pkg, call)
}

// source is n's own text, for a Fix to repeat, or "" when it's long. It has a
// *** in it when n holds a value, which helperFix then leaves out.
func source(m *ts.Module, n *sitter.Node, keep func(*sitter.Node) bool) string {
	if n.Kind() != "await_expression" {
		n = ts.Unwrap(n)
	}
	text := m.Text(n)
	if strings.Contains(text, "\n") || len([]rune(text)) > rnMaxFixText || n.Kind() == "spread_element" || n.Kind() == "new_expression" {
		return ""
	}
	if n.Kind() == "object" && hasLiteral(n) {
		return hiddenText
	}
	return shownSource(m, n, keep)
}

// hasLiteral reports whether an object has a literal for a value.
func hasLiteral(obj *sitter.Node) bool {
	found := false
	ts.Walk(obj, func(n *sitter.Node) bool {
		if v := ts.Unwrap(n.ChildByFieldName("value")); n.Kind() == "pair" && v != nil {
			found = found || slices.Contains([]string{"string", "template_string", "number", "regex", "true", "false", "null"}, v.Kind())
		}
		return !found
	})
	return found
}

func nameSource(m *ts.Module, n *sitter.Node) string {
	if ts.Unwrap(n).Kind() == "object" {
		return ""
	}
	return source(m, n, namedBy(n))
}

// libraryName is the name in a library call's argument, which may be an object.
func (a *rnAnalytics) libraryName(m *ts.Module, arg *sitter.Node) *sitter.Node {
	if name, _ := namedProperty(m, arg, eventNameKeys); name != nil {
		return name
	}
	return arg
}

// namedProperty is the first of keys that the object n has.
func namedProperty(m *ts.Module, n *sitter.Node, keys []string) (*sitter.Node, string) {
	if obj := ts.Unwrap(n); obj != nil && obj.Kind() == "object" {
		for _, key := range keys {
			if v, ok := ts.Property(obj, m.Src, key); ok {
				return v, key
			}
		}
	}
	return nil, ""
}

// nameParam is the parameter an event's name depends on. ok is false when the
// source settles the name, or it's made at runtime from something else.
func (a *rnAnalytics) nameParam(m *ts.Module, name *sitter.Node) (rnFree, bool) {
	name = a.libraryName(m, name)
	settled := false
	a.r.fresh(func() { _, settled = a.x.names(m, name, 0) })
	if settled {
		return rnFree{}, false
	}
	params := paramsIn(m, name)
	if len(params) == 0 {
		return rnFree{}, false
	}
	for _, p := range params { // `${area}: ${event}`
		if p.Fn.Id() == params[0].Fn.Id() && rnNamesAnEvent.MatchString(p.Name) {
			return p, true
		}
	}
	return params[0], true
}

// declared reports whether fn is under wrappers, whose calls are read by name.
func (a *rnAnalytics) declared(m *ts.Module, fn *sitter.Node) bool {
	return slices.ContainsFunc(a.r.labels(m, fn), func(n string) bool { return a.r.helpers[n] })
}

// covered reports whether fn is declared, or it or a function it calls has an
// AppStorys event call.
func (a *rnAnalytics) covered(m *ts.Module, fn *sitter.Node) bool {
	known, ok := a.sent[fn.Id()]
	if !ok {
		known = a.sends[fn.Id()].Fn != nil || a.declared(m, fn) || a.containsAppStorys(m, fn) ||
			slices.ContainsFunc(a.callsIn(m, fn), func(c rnCallee) bool { return a.containsAppStorys(c.fn.Mod, c.fn.Node) })
		a.sent[fn.Id()] = known
	}
	return known
}

// sender reports whether fn sends the name it's given to AppStorys, and where
// it does when that's under a condition that beside, the call that sends it
// elsewhere, isn't under.
func (a *rnAnalytics) sender(m *ts.Module, fn, beside *sitter.Node) (sends bool, cond string) {
	if a.sends[fn.Id()].Fn != nil {
		return true, a.condition(fn, beside, map[uintptr]bool{})
	}
	// The files of other packages aren't among those findSenders reads.
	outside := func(m *ts.Module) bool { return strings.HasPrefix(m.File, "../") }
	if outside(m) && slices.ContainsFunc(a.storysCalls(m), func(c rnNamed) bool { return within(c.call, fn) && a.givesParam(m, fn, c.call) }) {
		return true, ""
	}
	return slices.ContainsFunc(a.callsIn(m, fn), func(c rnCallee) bool {
		return outside(c.fn.Mod) && a.containsAppStorys(c.fn.Mod, c.fn.Node) && a.givesParam(m, fn, c.call)
	}), ""
}

// condition is where fn, one of a.sends, sends to AppStorys, when every way it
// does is under a condition; "" when one isn't.
func (a *rnAnalytics) condition(fn, beside *sitter.Node, seen map[uintptr]bool) string {
	seen[fn.Id()] = true
	first := ""
	for _, c := range a.by[fn.Id()] {
		cond := a.conditionOf(c, fn, beside, seen)
		if cond == "" {
			return ""
		}
		first = cmp.Or(first, cond)
	}
	return first
}

// conditionOf is condition for one call c, in fn, or in no function when that's
// nil.
func (a *rnAnalytics) conditionOf(c rnNamed, fn, beside *sitter.Node, seen map[uintptr]bool) string {
	place := placed("", c.mod, c.call)
	if a.onlyIf(c, fn, beside, seen) {
		return place
	}
	if c.to == nil {
		return ""
	}
	if seen[c.to.Id()] {
		return place // it only leads back
	}
	return a.condition(c.to, nil, seen)
}

// onlyIf reports whether c is in a branch that beside isn't in, other than one
// that checks that there's a name or that AppStorys is ready, or whose other
// branch sends the name too.
func (a *rnAnalytics) onlyIf(c rnNamed, fn, beside *sitter.Node, seen map[uintptr]bool) bool {
	for n, p := c.call, c.call.Parent(); p != nil && (fn == nil || n.Id() != fn.Id()); n, p = p, p.Parent() {
		var test *sitter.Node
		switch p.Kind() {
		case "if_statement", "ternary_expression":
			test = p.ChildByFieldName("condition")
		case "binary_expression":
			if op := p.ChildByFieldName("operator"); op != nil && op.Kind() == "&&" {
				test = p.ChildByFieldName("left")
			}
		}
		if test == nil || test.Id() == n.Id() {
			continue
		}
		other := p.ChildByFieldName("alternative")
		if other != nil && other.Id() == n.Id() {
			other = p.ChildByFieldName("consequence")
		} else if isGuard(c.mod, test, c.name) {
			continue
		}
		if (beside == nil || !within(beside, n)) && !a.sentIn(other, c, beside, seen) {
			return true
		}
	}
	return false
}

// sentIn reports whether branch always sends the name that c does.
func (a *rnAnalytics) sentIn(branch *sitter.Node, c rnNamed, beside *sitter.Node, seen map[uintptr]bool) bool {
	return branch != nil && slices.ContainsFunc(a.gets[c.mod], func(o rnNamed) bool {
		return within(o.call, branch) && a.sameName(c.mod, c.name, o.name) && a.conditionOf(o, branch, beside, maps.Clone(seen)) == ""
	})
}

var readyTest = regexp.MustCompile(`^(?:!!)?(?:[\w$.?]*(?:Ready|[iI]nitiali[sz]ed|[aA]pp[sS]torys)[\w$.?]*|(?:[\w$.?]*\.)?ready)(?:\(\))?$`)

// isGuard reports whether test only asks for a name, or for AppStorys itself.
func isGuard(m *ts.Module, test, name *sitter.Node) bool {
	test = ts.Unwrap(test)
	if test == nil {
		return false
	}
	if op := test.ChildByFieldName("operator"); test.Kind() == "binary_expression" && op != nil && op.Kind() == "&&" {
		return isGuard(m, test.ChildByFieldName("left"), name) && isGuard(m, test.ChildByFieldName("right"), name)
	}
	text := m.Text(test)
	if readyTest.MatchString(text) {
		return true
	}
	guards := false
	ts.Walk(name, func(n *sitter.Node) bool {
		if n.Kind() == "identifier" || n.Kind() == "member_expression" {
			asked := regexp.MustCompile(`^(?:!!)?` + regexp.QuoteMeta(m.Text(n)) + `(?:\??\.length)?(?:\s*(?:!==?|>)\s*(?:null|undefined|0|''|""))?$`)
			guards = guards || asked.MatchString(text)
		}
		return !guards
	})
	return guards
}

func (a *rnAnalytics) containsAppStorys(m *ts.Module, fn *sitter.Node) bool {
	known, ok := a.contains[fn.Id()]
	if !ok {
		known = slices.ContainsFunc(a.storysCalls(m), func(c rnNamed) bool { return within(c.call, fn) })
		a.contains[fn.Id()] = known
	}
	return known
}

// rnNamed is a call that sends an event to AppStorys, and the name it gives.
type rnNamed struct {
	mod        *ts.Module
	call, name *sitter.Node
	to         *sitter.Node // the app's function it calls, or nil for the SDK
	event      rnEvent      // what the SDK is given
}

// storysCalls are m's AppStorys event calls.
func (a *rnAnalytics) storysCalls(m *ts.Module) []rnNamed {
	if out, ok := a.storys[m]; ok {
		return out
	}
	var out []rnNamed
	if containsAny(string(m.Src), a.needles) {
		for _, c := range ts.Extract(m.Tree, m.Src) {
			c = a.r.canonical(m, c)
			for _, s := range extract.Match([]extract.CallExpr{c}, m.File, m.Src, project.ReactNative, a.sm, ts.LiteralReader{}, a.opts) {
				if s.Kind != "event" {
					continue
				}
				n := rnNamed{mod: m, call: c.Node}
				if e := a.r.event(m, c, s, a.sm); len(e) > 0 {
					n.name, n.event = e[0].Name, e[0]
				}
				out = append(out, n)
				break
			}
		}
	}
	a.storys[m] = out
	return out
}

// findSenders finds the app's functions that send the name they're given to
// AppStorys, through others too, and every call that gives one of them a name.
func (a *rnAnalytics) findSenders() {
	var level []rnFree
	add := func(n rnNamed) {
		if n.name == nil {
			return
		}
		a.gets[n.mod] = append(a.gets[n.mod], n)
		f, ok := a.nameParam(n.mod, n.name)
		if !ok || !within(n.call, f.Fn) {
			return
		}
		id := f.Fn.Id()
		a.by[id] = append(a.by[id], n)
		if a.sends[id].Fn == nil {
			a.sends[id] = f
			level = append(level, f)
		}
	}
	for _, m := range a.modulesWith(a.needles) {
		for _, c := range a.storysCalls(m) {
			add(c)
		}
	}
	for len(level) > 0 {
		fns := level
		level = nil
		a.indexFor(fns)
		for _, f := range fns {
			for _, g := range a.given(f) {
				add(rnNamed{mod: g.call.Mod, call: g.call.Node, name: g.name, to: f.Fn})
			}
		}
	}
}

// rnCallee is a call, and the app's function it calls.
type rnCallee struct {
	call *sitter.Node
	fn   rnValue
}

func (a *rnAnalytics) callsIn(m *ts.Module, fn *sitter.Node) []rnCallee {
	if out, ok := a.callees[fn.Id()]; ok {
		return out
	}
	var out []rnCallee
	ts.Walk(fn, func(n *sitter.Node) bool {
		if n.Kind() == "call_expression" {
			if f, ok := a.r.function(m, n.ChildByFieldName("function")); ok {
				out = append(out, rnCallee{n, f})
			}
		}
		return true
	})
	a.callees[fn.Id()] = out
	return out
}

// callsBeside are the calls in the function n is in, or outside every function
// when n is.
func (a *rnAnalytics) callsBeside(m *ts.Module, n *sitter.Node) []rnCallee {
	if fn := functionAround(n); fn != nil {
		return a.callsIn(m, fn)
	}
	return slices.DeleteFunc(slices.Clone(a.callsIn(m, m.Tree.RootNode())), func(c rnCallee) bool { return functionAround(c.call) != nil })
}

// function is the app's own function that callee names.
func (r *rnEventReader) function(m *ts.Module, callee *sitter.Node) (v rnValue, ok bool) {
	r.fresh(func() { v, ok = r.x.value(m, callee, 0) })
	ok = ok && v.Node != nil && ts.IsFunction(v.Node) && !strings.Contains(v.Mod.File, "node_modules/")
	return v, ok
}

// namedHelpers finds the functions named like an event helper that are called
// with names the CLI can read, whatever they do with them.
func (a *rnAnalytics) namedHelpers() {
	var names []string
	for _, f := range a.r.files {
		for _, s := range rnNamedCall.FindAllStringSubmatch(a.r.contents[f], -1) {
			names = append(names, s[1])
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	a.index(names)

	var found []*rnHelper
	fns := map[uintptr]rnValue{}
	for id, calls := range a.r.callers {
		for _, c := range calls {
			if c.Node.Kind() != "call_expression" || !rnNamedHelper.MatchString(calleeName(c.Mod, c.Node)) {
				continue
			}
			if f, ok := a.r.function(c.Mod, c.Node.ChildByFieldName("function")); ok && f.Node.Id() == id {
				fns[id] = f
				break
			}
		}
	}
	var all []string
	outside := map[*ts.Module]bool{}
	for id, f := range fns {
		if !slices.Contains(a.r.files, f.Mod.File) {
			if !strings.HasPrefix(f.Mod.File, "../") { // a test, or one the config excludes
				delete(fns, id)
				continue
			}
			outside[f.Mod] = true
		}
		all = append(all, a.r.labels(f.Mod, f.Node)...)
	}
	for m := range outside { // a helper in another package of the workspace
		a.libraryCallsIn(m, analyticsMethods)
	}
	a.index(all) // at once: each time reads the syntax of many files
	for id, f := range fns {
		labels := a.r.labels(f.Mod, f.Node)
		if a.helpers[id] != nil || len(labels) == 0 || !rnNamedHelper.MatchString(labels[0]) {
			continue
		}
		calls := a.callersOf(f.Mod, f.Node)
		pos, key, n := a.namesPassed(calls)
		// Only its name says it's a helper, so any AppStorys event in it will do.
		if n < rnMinNamedCalls || a.givenTasks(calls) || a.covered(f.Mod, f.Node) {
			continue
		}
		h := &rnHelper{param: rnFree{Mod: f.Mod, Fn: f.Node}, named: n, at: argPlace{pos, key}}
		h.param.Name = paramNamed(f, pos, key)
		if h.name = h.param.Name; h.name != "" && key != "" && ts.Params(f.Node)[pos].Kind() != "object_pattern" {
			if _, prop := paramPlace(h.param); prop == "" {
				h.name += "." + key
			}
		}
		found = append(found, h)
	}
	slices.SortFunc(found, func(p, q *rnHelper) int { return comparePlaces(p.param.Mod, p.param.Fn, q.param.Mod, q.param.Fn) })
	for _, h := range found {
		a.helpers[h.param.Fn.Id()] = h
	}
	for _, h := range found { // the innermost is enough: its callers' events are then listed
		if a.passesOn(h.param.Mod, h.param.Fn, map[uintptr]bool{}, func(f rnValue) bool { return a.helpers[f.Node.Id()] != nil }) {
			delete(a.helpers, h.param.Fn.Id())
		}
	}
	a.names = names
}

// paramNamed is what f calls the argument at pos, or its property key.
func paramNamed(f rnValue, pos int, key string) string {
	params := ts.Params(f.Node)
	if pos >= len(params) {
		return ""
	}
	known, _ := ts.Bindings(params[pos], f.Mod.Src)
	for _, b := range known {
		if b.Pos < 0 && (b.Prop == key || b.Prop == "") {
			return b.Name
		}
	}
	return ""
}

// passesOn reports whether fn gives what it's called with to a function that is
// one of to, however far down.
func (a *rnAnalytics) passesOn(m *ts.Module, fn *sitter.Node, seen map[uintptr]bool, to func(rnValue) bool) bool {
	seen[fn.Id()] = true
	return slices.ContainsFunc(a.callsIn(m, fn), func(c rnCallee) bool {
		return !seen[c.fn.Node.Id()] && a.givesParam(m, fn, c.call) && (to(c.fn) || a.passesOn(c.fn.Mod, c.fn.Node, seen, to))
	})
}

// givesParam reports whether an argument of call depends on what fn is given.
func (a *rnAnalytics) givesParam(m *ts.Module, fn, call *sitter.Node) bool {
	return slices.ContainsFunc(ts.CallArgs(call), func(arg *sitter.Node) bool {
		return slices.ContainsFunc(paramsIn(m, arg), func(p rnFree) bool { return p.Fn.Id() == fn.Id() })
	})
}

// givenTasks reports whether calls all pass a function, as those of a helper
// that times a task do.
func (a *rnAnalytics) givenTasks(calls []rnCall) bool {
	return len(calls) > 0 && !slices.ContainsFunc(calls, func(c rnCall) bool {
		return !slices.ContainsFunc(ts.CallArgs(c.Node), func(arg *sitter.Node) bool {
			if ts.IsFunction(ts.Unwrap(arg)) {
				return true
			}
			_, ok := a.r.function(c.Mod, arg)
			return ok
		})
	})
}

// rnGiven is a call of a helper, and the name it gives it.
type rnGiven struct {
	call rnCall
	name *sitter.Node // nil when it isn't in the call
	next *sitter.Node // the argument after it
	from rnFree       // the parameter around the call that the name depends on; Fn is nil when there's none
	to   uintptr      // the function called
}

// given are the calls that give the parameter f its value.
func (a *rnAnalytics) given(f rnFree) []rnGiven {
	key := fmt.Sprint(f.Fn.Id(), f.Name)
	if out, ok := a.givers[key]; ok {
		return out
	}
	pos, prop := paramPlace(f)
	pos = max(pos, 0) // (...args)
	var out []rnGiven
	for _, c := range a.callersOf(f.Mod, f.Fn) {
		g := rnGiven{call: c, to: f.Fn.Id()}
		if args := ts.CallArgs(c.Node); c.Node.Kind() == "call_expression" && pos < len(args) {
			g.name = args[pos]
			keys := helperNameKeys
			if prop != "" {
				keys = []string{prop}
			}
			if v, _ := namedProperty(c.Mod, g.name, keys); v != nil {
				g.name = v
			} else if pos+1 < len(args) {
				g.next = args[pos+1]
			}
			if p, ok := a.nameParam(c.Mod, g.name); ok && within(c.Node, p.Fn) {
				g.from = p
			}
		}
		out = append(out, g)
	}
	a.givers[key] = out
	return out
}

// fanOuts makes a function that gives its name to several helpers a helper
// itself: AppStorys is then added to it once, not to each of them.
func (a *rnAnalytics) fanOuts() {
	for range rnMaxHelpers {
		above := a.aboveHelpers()
		created := false
		for id, f := range above {
			h := a.helpers[id]
			if !f.several(h) || slices.ContainsFunc(f.calls, func(g rnGiven) bool { // the innermost
				in, ok := above[g.to]
				return ok && a.helpers[g.to] == nil && in.several(nil)
			}) {
				continue
			}
			if h == nil {
				h, created = &rnHelper{param: f.param}, true
				for i, g := range f.calls {
					props := ""
					if g.next != nil {
						props = source(g.call.Mod, g.next, nil)
					}
					h.gives(i == 0, nameSource(g.call.Mod, g.name), props)
				}
				f.created = h
			}
			for _, in := range f.helpers {
				for i, pkg := range in.pkgs {
					h.sendsTo(pkg, in.sends[i])
				}
			}
		}
		for id, f := range above {
			if f.created != nil {
				a.helpers[id] = f.created
			}
		}
		if !created {
			return
		}
	}
}

// rnAbove is a function that gives its parameter to helpers.
type rnAbove struct {
	param   rnFree
	calls   []rnGiven   // to them, or to functions on the way
	helpers []*rnHelper // those it reaches, through others too
	created *rnHelper
}

// several reports whether f sends an event to more than one place; h is its own
// helper, when it is one.
func (f *rnAbove) several(h *rnHelper) bool {
	n := len(f.helpers)
	if h != nil && len(h.pkgs) > 0 {
		n++
	}
	return n > 1
}

// aboveHelpers are the functions that give a helper its name, up to the next
// helper or one that sends to AppStorys.
func (a *rnAnalytics) aboveHelpers() map[uintptr]*rnAbove {
	out := map[uintptr]*rnAbove{}
	type step struct { // up from f, on the way from a helper
		f    rnFree
		from *rnHelper
	}
	var level []step
	for _, h := range a.sortedHelpers() {
		level = append(level, step{h.param, h})
	}
	for len(level) > 0 {
		var fns []rnFree
		for _, s := range level {
			fns = append(fns, s.f)
		}
		a.indexFor(fns)
		steps := level
		level = nil
		for _, s := range steps {
			for _, g := range a.given(s.f) {
				if g.from.Fn == nil || a.declared(g.from.Mod, g.from.Fn) {
					continue
				}
				if sends, _ := a.sender(g.from.Mod, g.from.Fn, g.call.Node); sends {
					continue
				}
				id := g.from.Fn.Id()
				up := out[id]
				if up == nil {
					up = &rnAbove{param: g.from}
					out[id] = up
				}
				if !slices.ContainsFunc(up.calls, func(o rnGiven) bool { return o.call.Node.Id() == g.call.Node.Id() && o.to == g.to }) {
					up.calls = append(up.calls, g)
				}
				if a.helpers[id] == s.from || slices.Contains(up.helpers, s.from) {
					continue
				}
				up.helpers = append(up.helpers, s.from)
				if a.helpers[id] == nil {
					level = append(level, step{g.from, s.from})
				}
			}
		}
	}
	return out
}

// indexFor reads the calls of fns at once: each time reads the syntax of many
// files.
func (a *rnAnalytics) indexFor(fns []rnFree) {
	var names []string
	for _, f := range fns {
		names = append(names, a.r.labels(f.Mod, f.Fn)...)
	}
	a.index(names)
}

func (a *rnAnalytics) sortedHelpers() []*rnHelper {
	return slices.SortedFunc(maps.Values(a.helpers), func(p, q *rnHelper) int {
		return comparePlaces(p.param.Mod, p.param.Fn, q.param.Mod, q.param.Fn)
	})
}

// rnWays is what's known of how events get to a helper.
type rnWays struct {
	via    []rnFree  // the helper, and the functions on the way to it
	sent   []string  // where AppStorys gets them already
	listed []uintptr // the helpers with a lead of their own that call it
	conds  []string  // where AppStorys gets them only under a condition
	open   bool      // some don't come through any of those
	by     []rnFree  // the functions of sent
}

// ways follows the calls that give f a name out to where it's settled.
func (a *rnAnalytics) ways(f rnFree, w *rnWays) {
	w.via = append(w.via, f)
	given := a.given(f)
	if len(given) == 0 {
		w.open = true // nothing found calls it
	}
	for _, g := range given {
		m, fn := g.from.Mod, g.from.Fn
		if fn == nil {
			sent, cond := a.sentBeside(g)
			w.note(sent, cond, placed(ts.EnclosingName(g.call.Node, g.call.Mod.Src), g.call.Mod, g.call.Node))
			continue
		}
		sends, cond := a.sender(m, fn, g.call.Node)
		sends = sends || a.declared(m, fn)
		switch by := placed(a.label(m, fn), m, fn); {
		case sends && cond == "":
			w.note(true, "", by)
			w.by = append(w.by, g.from)
		case a.helpers[fn.Id()] != nil:
			if !slices.Contains(w.listed, fn.Id()) {
				w.listed = append(w.listed, fn.Id())
			}
		case sends:
			w.note(true, cond, by)
		case !slices.ContainsFunc(w.via, func(v rnFree) bool { return v.Fn.Id() == fn.Id() }):
			a.ways(g.from, w)
		}
	}
}

func (w *rnWays) note(sent bool, cond, by string) {
	switch {
	case !sent:
		w.open = true
	case cond != "":
		if !slices.Contains(w.conds, cond) {
			w.conds = append(w.conds, cond)
		}
	case !slices.Contains(w.sent, by):
		w.sent = append(w.sent, by)
	}
}

// unsettledCalls says which calls may be of f, but the source doesn't settle it.
// Those another lead asks about, as calls of a function that sends to AppStorys
// and is on the way, aren't among them.
func (a *rnAnalytics) unsettledCalls(f rnFree, by []rnFree) string {
	labels := a.r.labels(f.Mod, f.Fn)
	if len(labels) == 0 {
		return ""
	}
	name := labels[0]
	if a.asked[name] && slices.ContainsFunc(by, func(s rnFree) bool { return a.label(s.Mod, s.Fn) == name }) {
		return ""
	}
	n := 0
	pos, prop := paramPlace(f)
	keys := helperNameKeys
	if prop != "" {
		keys = []string{prop}
	}
	for _, c := range a.looseCalls(name) {
		if c.Mod == f.Mod && within(c.Node, f.Fn) {
			continue
		}
		if arg := nameArg(c, max(pos, 0), keys); arg != nil && !a.reaches(c, arg) {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("the CLI can't tell whether %d call(s) of a %s reach it", n, name)
}

// looseCalls are the calls of something of the app's named name that the source
// doesn't settle, but for those of libraries.
func (a *rnAnalytics) looseCalls(name string) []rnCall {
	calls := slices.Clone(a.r.loose[name])
	for _, c := range a.r.others[name] {
		if !a.settled()[c.Node.Id()] {
			calls = append(calls, c)
		}
	}
	calls = slices.DeleteFunc(calls, func(c rnCall) bool { return a.seen[c.Node.Id()] != nil })
	sortCalls(calls)
	return calls
}

// settled are the calls whose function is known.
func (a *rnAnalytics) settled() map[uintptr]bool {
	if a.known == nil {
		a.known = map[uintptr]bool{}
		for _, calls := range a.r.callers {
			for _, c := range calls {
				a.known[c.Node.Id()] = true
			}
		}
	}
	return a.known
}

// nameArg is what c gives at pos, or in the first of keys of the object there;
// nil when that can't be a name.
func nameArg(c rnCall, pos int, keys []string) *sitter.Node {
	args := ts.CallArgs(c.Node)
	if pos >= len(args) {
		return nil
	}
	if v, _ := namedProperty(c.Mod, args[pos], keys); v != nil {
		return v
	}
	switch arg := ts.Unwrap(args[pos]); arg.Kind() {
	case "object", "array", "number", "true", "false", "null", "arrow_function", "function_expression":
		return nil
	}
	return args[pos]
}

// reaches reports whether AppStorys gets the event that c gives name to, from
// the function c is in.
func (a *rnAnalytics) reaches(c rnCall, name *sitter.Node) bool {
	if f, ok := a.nameParam(c.Mod, name); ok && within(c.Node, f.Fn) {
		sends, cond := a.sender(f.Mod, f.Fn, c.Node)
		return sends && cond == ""
	}
	sent, cond := a.sentBeside(rnGiven{call: c, name: name})
	return sent && cond == ""
}

// sentBeside reports whether the function around g's call sends the same event
// to AppStorys, itself or through a function it calls, and where when that's
// only under a condition.
func (a *rnAnalytics) sentBeside(g rnGiven) (sent bool, cond string) {
	if g.name == nil {
		return false, ""
	}
	around := functionAround(g.call.Node)
	for _, c := range a.gets[g.call.Mod] {
		if around != nil && !within(c.call, around) || around == nil && functionAround(c.call) != nil || !a.sameName(g.call.Mod, g.name, c.name) {
			continue
		}
		only := a.conditionOf(c, around, g.call.Node, map[uintptr]bool{})
		if only == "" {
			return true, ""
		}
		sent, cond = true, cmp.Or(cond, only)
	}
	return sent, cond
}

// sameName reports whether p and q, in one function, give the same names.
func (a *rnAnalytics) sameName(m *ts.Module, p, q *sitter.Node) bool {
	if m.Text(p) == m.Text(q) {
		return true
	}
	names := func(n *sitter.Node) (out []string) {
		a.r.fresh(func() {
			if all, ok := a.x.names(m, n, 0); ok {
				out = slices.Sorted(slices.Values(all))
			}
		})
		return out
	}
	one := names(p)
	return len(one) > 0 && slices.Equal(one, names(q))
}

func (a *rnAnalytics) label(m *ts.Module, fn *sitter.Node) string {
	if labels := a.r.labels(m, fn); len(labels) > 0 {
		return labels[0]
	}
	return fileLabel(m.File)
}

// placed is name with where n is: "track (src/log.ts:3)".
func placed(name string, m *ts.Module, n *sitter.Node) string {
	place := fmt.Sprintf("%s:%d", m.File, n.StartPosition().Row+1)
	if name == "" {
		return place
	}
	return name + " (" + place + ")"
}

// sendsMixed reports whether f's function sends events named by more than one of
// its arguments, or by more than one part of an argument.
func (a *rnAnalytics) sendsMixed(f rnFree) bool {
	places := map[argPlace]bool{}
	for _, n := range a.by[f.Fn.Id()] {
		p, ok := a.nameParam(n.mod, n.name)
		if !ok || p.Fn.Id() != f.Fn.Id() {
			continue
		}
		pos, prop := paramPlace(p)
		if obj := n.name.ChildByFieldName("object"); prop == "" && n.name.Kind() == "member_expression" && n.mod.Text(obj) == p.Name {
			prop = n.mod.Text(n.name.ChildByFieldName("property"))
		}
		places[argPlace{pos, prop}] = true
	}
	return len(places) > 1
}

// unknownHelpers are calls that look like an event helper's, of something the
// source doesn't settle: a lead for each of names.
func (a *rnAnalytics) unknownHelpers(names []string) (out []Lead) {
	for _, name := range names {
		if a.r.helpers[name] {
			continue
		}
		calls := a.looseCalls(name)
		pos, key, _ := a.namesPassed(calls)
		var f rnFree
		senders := a.sendersNamed(name)
		sends := len(senders) > 0
		if sends { // it says which argument the name is
			f = senders[0]
			if at, prop := paramPlace(f); at >= 0 && (at != pos || prop != "") {
				pos, key = at, prop
			}
		}
		calls = slices.DeleteFunc(calls, func(c rnCall) bool {
			arg := nameArg(c, pos, []string{key})
			return arg != nil && a.reaches(c, arg)
		})
		_, _, n := a.namesPassed(calls)
		if n == 0 || !sends && n < rnMinNamedCalls || a.givenTasks(calls) {
			continue
		}
		first := calls[0]
		l := newLead(kindEventHelper, name, first.Mod.File, int(first.Node.StartPosition().Row)+1)
		l.Evidence = evidenceOf(calls, func(c rnCall) *sitter.Node { return givenName(c, pos, []string{key}) })
		if sends {
			a.asked[name] = true
			l.Reason = fmt.Sprintf("%d calls of a %s pass it a name, and the CLI can't tell whether they reach %s, which already sends to AppStorys", n, name, placed(name, f.Mod, f.Fn))
			l.Check = "Do these calls reach it?"
			listed := a.listedCalls(name)
			ways := a.waysOut(f, nil)
			helpers := []rnHelperCalls{{f, ways, calls}}
			var also []rnCall
			for _, g := range listed {
				also = append(also, g.call)
				helpers = append(helpers, rnHelperCalls{a.sends[g.to], a.waysOut(a.sends[g.to], nil), []rnCall{g.call}})
			}
			place, lost, ok := argPlace{pos, key}, "", false
			mixed, unnamed := false, false
			for i, w := range ways {
				p, l, sent := a.r.entryPlace(f, w, slices.Concat(calls, also), argPlace{pos, key})
				if i == 0 {
					place, lost, ok = p, l, sent
				}
				mixed = mixed || sent && p != place
				unnamed = unnamed || !sent
			}
			for _, other := range senders[1:] { // the calls may be of this one
				at, prop := paramPlace(other)
				for _, w := range a.waysOut(other, nil) {
					_, _, sent := a.r.entryPlace(other, w, nil, argPlace{max(at, 0), prop})
					ok = ok && sent
				}
			}
			props, hidden := a.r.propsArg(place, helpers)
			mixed = mixed || slices.ContainsFunc(helpers, func(h rnHelperCalls) bool { return a.sendsMixed(h.f) })
			if mixed { // as withFixes does
				props, hidden = "", hidden || props != ""
			}
			l.Fix = "if they do, their events are sent but not listed: add to .appstorys-cli.yaml under wrappers: " + wrapperFor(place, props, calls, also) + lost
			if strings.Contains(l.Fix, "receivers: [") {
				l.Fix += "; leave out a receiver whose calls don't reach it"
			}
			if mixed {
				l.Fix += otherEvent
			}
			if unnamed {
				l.Fix += unnamedEvent
			}
			if hidden {
				l.Fix += hiddenProps
			}
			if !ok {
				l.Fix = "if they do, their events are sent but not listed: " + noEntry
			}
		} else {
			l.Reason = nameAlone(n) + ", and can't tell which function they reach"
			l.Check = helperCheck
			l.Fix = "find the function these calls reach; " + helperFix("", "")
		}
		l.Reason += leftOut(len(calls), "the %d calls")
		out = append(out, l)
	}
	return out
}

// likeHelper reports whether f, one of a.sends, is more than a function that
// leads to a helper, as one that opens a screen may: it's named like a helper,
// or sends to a library too.
func (a *rnAnalytics) likeHelper(f rnFree) bool {
	labels := a.r.labels(f.Mod, f.Fn)
	return len(labels) > 0 && (a.library[f.Fn.Id()] || rnNamedHelper.MatchString(labels[0]))
}

// sendersNamed are the helpers called name that send what they're given to
// AppStorys, in the order of their places.
func (a *rnAnalytics) sendersNamed(name string) (found []rnFree) {
	for _, f := range a.sends {
		if a.likeHelper(f) && a.label(f.Mod, f.Fn) == name {
			found = append(found, f)
		}
	}
	slices.SortFunc(found, func(p, q rnFree) int { return comparePlaces(p.Mod, p.Fn, q.Mod, q.Fn) })
	return found
}

// waysOut are the events that f, one of a.sends, sends to AppStorys. through are
// the functions on the way to it.
func (a *rnAnalytics) waysOut(f rnFree, through []uintptr) (out []rnWay) {
	id := f.Fn.Id()
	if slices.Contains(through, id) {
		return nil
	}
	if len(through) > rnMaxHelpers {
		return []rnWay{{args: map[uintptr]rnArgs{}, cut: true}}
	}
	for _, c := range a.by[id] {
		if c.to == nil {
			out = append(out, rnWay{e: c.event, args: map[uintptr]rnArgs{}})
			continue
		}
		for _, w := range a.waysOut(a.sends[c.to.Id()], append(slices.Clone(through), id)) {
			w.args[c.to.Id()] = rnArgs{Mod: c.mod, Nodes: ts.CallArgs(c.call)}
			w.through = append(w.through, a.sends[c.to.Id()])
			out = append(out, w)
		}
	}
	return out
}

// listedCalls are the calls that scan reads from what the functions called name
// send to AppStorys, and no longer does once name is declared.
func (a *rnAnalytics) listedCalls(name string) (out []rnGiven) {
	a.indexAll(name)
	is := func(f rnFree) bool { return slices.Contains(a.r.labels(f.Mod, f.Fn), name) }
	var fns []rnFree
	for id, f := range a.sends {
		if is(f) && slices.ContainsFunc(a.by[id], func(c rnNamed) bool { return c.to == nil }) {
			fns = append(fns, f)
		}
	}
	seen := map[uintptr]bool{}
	for len(fns) > 0 {
		f := fns[0]
		fns = fns[1:]
		if seen[f.Fn.Id()] {
			continue
		}
		seen[f.Fn.Id()] = true
		for _, g := range a.given(f) {
			if g.from.Fn != nil && is(g.from) {
				fns = append(fns, g.from) // the call is in a helper of that name, which scan leaves out
			} else if g.name != nil {
				out = append(out, g)
			}
		}
	}
	slices.SortStableFunc(out, func(p, q rnGiven) int { return comparePlaces(p.call.Mod, p.call.Node, q.call.Mod, q.call.Node) })
	return out
}

// wrapperFor is the config that declares calls, and listed, which scan lists
// already, by the names scan has for them. props is its props_arg, from propsArg.
// It says what scan then leaves out.
func wrapperFor(place argPlace, props string, calls, listed []rnCall) string {
	arg, pos := place.String()+props, place.pos
	read := map[*ts.Module]map[uintptr]extract.CallExpr{}
	called := func(c rnCall) (receiver, name string) {
		if read[c.Mod] == nil {
			read[c.Mod] = map[uintptr]extract.CallExpr{}
			for _, e := range ts.Extract(c.Mod.Tree, c.Mod.Src) {
				read[c.Mod][e.Node.Id()] = e
			}
		}
		e := read[c.Mod][c.Node.Id()]
		receiver, name = e.ReceiverPath(), e.Method()
		if ref, ok := c.Mod.Imports[name]; ok && receiver == "" && ref.Name != "default" && ref.Name != "*" {
			name = ref.Name // scan knows it by the name it's exported under
		}
		return receiver, name
	}
	on := map[string][]string{} // the receivers, by method; "" for a function
	var methods []string
	for _, c := range slices.Concat(calls, listed) {
		receiver, name := called(c)
		if name == "" {
			continue
		}
		if !slices.Contains(methods, name) {
			methods = append(methods, name)
		}
		if !slices.Contains(on[name], receiver) {
			on[name] = append(on[name], receiver)
		}
	}
	// In a function named like a declared method or function, scan leaves out a
	// call whose name isn't a plain string, but not when it's declared as a.track.
	inside := func(c rnCall) string {
		args := ts.CallArgs(c.Node)
		if name := ts.EnclosingName(c.Node, c.Mod.Src); on[name] != nil && pos < len(args) {
			if _, plain := (ts.LiteralReader{}).StringLiteral(args[pos], c.Mod.Src); !plain {
				return name
			}
		}
		return ""
	}
	var left []rnCall
	whole := map[string]bool{}
	for _, c := range listed {
		in := inside(c)
		whole[in] = true
		if _, name := called(c); name == "" || in != "" && slices.Contains(on[in], "") {
			left = append(left, c)
		}
	}
	var out, names []string
	for _, m := range methods {
		slices.Sort(on[m])
		receivers := slices.DeleteFunc(slices.Clone(on[m]), func(r string) bool { return r == "" })
		switch {
		case whole[m]:
			for _, r := range receivers {
				names = append(names, r+"."+m)
			}
		case len(receivers) > 0:
			out = append(out, fmt.Sprintf("{method: %s, receivers: [%s], concept: event, name_arg: %s}", m, strings.Join(receivers, ", "), arg))
		}
		if len(receivers) < len(on[m]) {
			names = append(names, m)
		}
	}
	for _, n := range names {
		out = append(out, fmt.Sprintf("{name: %s, concept: event, name_arg: %s}", n, arg))
	}
	line := entryList(out)
	if len(left) > 0 {
		line += fmt.Sprintf("; scan then no longer lists %d call(s) it can't declare, such as %s", len(left), placed("", left[0].Mod, left[0].Node))
	}
	return line
}

// nameAlone is the Reason of a lead with no library behind it.
func nameAlone(calls int) string {
	return fmt.Sprintf("its name suggests it sends analytics events, and %d calls pass it a name; the CLI found no analytics library behind it", calls)
}

// namesPassed is the argument, or the property key of it, that most of calls
// give a name the CLI can read, and how many do.
func (a *rnAnalytics) namesPassed(calls []rnCall) (pos int, key string, most int) {
	type place struct {
		pos int
		key string
	}
	count := map[place]int{}
	for _, c := range calls {
		for i, arg := range ts.CallArgs(c.Node) {
			at := place{pos: i}
			if v, k := namedProperty(c.Mod, arg, helperNameKeys); v != nil {
				arg, at.key = v, k
			}
			var names []string
			settled := false
			a.r.fresh(func() { names, settled = a.x.names(c.Mod, arg, 0) })
			if settled && len(names) > 0 {
				count[at]++
			}
		}
	}
	var best place
	for p, n := range count {
		if n > most || n == most && cmp.Or(cmp.Compare(p.pos, best.pos), cmp.Compare(p.key, best.key)) < 0 {
			best, most = p, n
		}
	}
	return best.pos, best.key, most
}

// index reads the calls of names, and the elements, into the reader, as its
// indexCalls does for every call of a file. An app can hold a bundled library
// that mentions one of these common words, where that takes minutes.
func (a *rnAnalytics) index(names []string) {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return a.indexed[n] })
	if len(names) == 0 {
		return
	}
	for _, n := range names {
		a.indexed[n] = true
	}
	for _, m := range a.modulesWith(names) {
		called := localNames(m, names)
		ts.Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
			switch n.Kind() {
			case "call_expression":
				if (called[calleeName(m, n)] || callsItem(m, n)) && !a.read[n.Id()] {
					a.read[n.Id()] = true
					a.r.indexCall(m, n)
				}
			case "jsx_opening_element", "jsx_self_closing_element":
				name := ts.JSXName(n, m.Src)
				if called[name[strings.LastIndex(name, ".")+1:]] && !a.read[n.Id()] {
					a.read[n.Id()] = true
					a.r.indexElement(m, n)
				}
			}
			return true
		})
	}
}

// indexAll reads every call that scan does to find those of name, whatever
// they're made by.
func (a *rnAnalytics) indexAll(name string) {
	for _, m := range a.modulesWith([]string{name}) {
		ts.Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
			if n.Kind() == "call_expression" && !a.read[n.Id()] {
				a.read[n.Id()] = true
				a.r.indexCall(m, n)
			}
			return true
		})
	}
	a.known, a.givers = nil, map[string][]rnGiven{} // they may have more calls now
}

// callsItem reports whether n calls what a loop goes over: `sinks.forEach((send)
// => send(name))`.
func callsItem(m *ts.Module, n *sitter.Node) bool {
	callee := n.ChildByFieldName("function")
	if callee == nil || callee.Kind() != "identifier" {
		return false
	}
	fn := functionAround(n)
	if fn == nil || !declaresParam(fn, m, m.Text(callee)) {
		return false
	}
	_, list := loopOver(rnFree{m, fn, m.Text(callee)})
	return list != nil
}

// modulesWith is the index's, on the text already read.
func (a *rnAnalytics) modulesWith(names []string) []*ts.Module {
	var files []string
	for _, f := range a.r.files {
		if containsAny(a.r.contents[f], names) {
			files = append(files, f)
		}
	}
	return a.x.modulesWith(files, names)
}

// localNames are names, and what m calls them: `import { track as t }`,
// `const { track: t } = useAnalytics()`, `const t = analytics.track`.
func localNames(m *ts.Module, names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	for local, ref := range m.Imports {
		if out[ref.Name] || ref.Name == "default" && slices.Contains(names, path.Base(rnStem(ref.Spec))) {
			out[local] = true
		}
	}
	ts.Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		var from, to *sitter.Node
		switch n.Kind() {
		case "pair_pattern":
			from, to = n.ChildByFieldName("key"), n.ChildByFieldName("value")
		case "variable_declarator":
			from, to = ts.Unwrap(n.ChildByFieldName("value")), n.ChildByFieldName("name")
			if from != nil && from.Kind() == "call_expression" && calleeName(m, from) == "bind" {
				if from = ts.Unwrap(from.ChildByFieldName("function")); from.Kind() == "member_expression" {
					from = from.ChildByFieldName("object")
				}
			}
			if from != nil && from.Kind() == "member_expression" {
				from = from.ChildByFieldName("property")
			}
		}
		if from != nil && to != nil && to.Kind() == "identifier" && slices.Contains(names, m.Text(from)) {
			out[m.Text(to)] = true
		}
		return true
	})
	return out
}

// callersOf are the calls of fn, or a component's elements, outside itself.
func (a *rnAnalytics) callersOf(m *ts.Module, fn *sitter.Node) []rnCall {
	a.index(a.r.labels(m, fn))
	calls := slices.DeleteFunc(slices.Clone(a.r.callers[fn.Id()]), func(c rnCall) bool { return c.Mod == m && within(c.Node, fn) })
	sortCalls(calls)
	return slices.CompactFunc(calls, func(p, q rnCall) bool { return p.Node.Id() == q.Node.Id() })
}

const helperCheck = "Does every event the app sends go through it, and which of them should AppStorys get?"

func helperFix(param, props string) string {
	if strings.Contains(param, hiddenText) {
		param = ""
	}
	if strings.Contains(props, hiddenText) {
		props = ""
	}
	return fmt.Sprintf("if AppStorys should get them, add AppStorys.trackEvent(%s, undefined, %s) inside it; then run sweep again: it says if the CLI needs a wrappers line to list its callers' events", cmp.Or(param, "<event name>"), cmp.Or(props, "<properties>"))
}

func (a *rnAnalytics) leads() []Lead {
	var senders []string
	for _, f := range a.sends {
		if a.likeHelper(f) {
			senders = append(senders, a.label(f.Mod, f.Fn))
		}
	}
	slices.Sort(senders)
	senders = slices.Compact(senders)
	unknown := a.unknownHelpers(senders)

	var leads []Lead
	var fns []rnFree               // of leads
	listed := map[uintptr]string{} // their names
	taken := map[string]bool{}
	for _, h := range a.openHelpers() {
		l := a.helperLead(h)
		leads, fns = append(leads, l), append(fns, h.param)
		listed[h.param.Fn.Id()], taken[l.Symbol] = l.Symbol, true
	}
	unknown = append(unknown, a.unknownHelpers(slices.DeleteFunc(a.names, func(n string) bool { return taken[n] || slices.Contains(senders, n) }))...)
	out := append(unknown, leads...)
	a.sayWhichMayCall(out, fns)
	for pkg, calls := range a.direct {
		out = append(out, a.directLead(pkg, calls, listed))
	}
	slices.SortStableFunc(out, func(p, q Lead) int {
		return cmp.Or(cmp.Compare(p.File, q.File), cmp.Compare(p.Line, q.Line), cmp.Compare(p.Symbol, q.Symbol))
	})
	return joinNamesakes(out)
}

// openHelpers are the helpers that events may get to without AppStorys getting
// them, or a helper with a lead that covers them.
func (a *rnAnalytics) openHelpers() []*rnHelper {
	helpers := a.sortedHelpers()
	settled := map[uintptr]bool{} // those that keep their lead, or don't need one
	open := map[*rnHelper]bool{}
	for _, h := range helpers {
		h.ways = &rnWays{}
		a.ways(h.param, h.ways)
		for _, f := range h.ways.via {
			if len(a.given(f)) == 0 && len(h.sends) > 0 {
				continue // noCallers says it
			}
			if text := a.unsettledCalls(f, h.ways.by); text != "" && !slices.Contains(h.unsettled, text) {
				h.unsettled = append(h.unsettled, text)
			}
		}
		w := h.ways
		if !a.needless(h) && (len(w.listed) == 0 || w.open || h.cond != "" || len(w.conds) > 0 || len(h.unsettled) > 0) {
			open[h], settled[h.param.Fn.Id()] = true, true
		}
	}
	for {
		var left *rnHelper
		changed := false
		for _, h := range helpers {
			if settled[h.param.Fn.Id()] {
				continue
			}
			if !slices.ContainsFunc(h.ways.listed, func(id uintptr) bool { return !settled[id] }) {
				settled[h.param.Fn.Id()], changed = true, true
			} else if left == nil {
				left = h
			}
		}
		if changed {
			continue
		}
		if left == nil {
			break
		}
		// They only call each other: this one's lead covers the rest.
		left.ways.listed = slices.DeleteFunc(left.ways.listed, func(id uintptr) bool { return !settled[id] })
		open[left], settled[left.param.Fn.Id()] = true, true
	}
	return slices.DeleteFunc(helpers, func(h *rnHelper) bool { return !open[h] })
}

// needless reports whether h has no lead because AppStorys gets all it's given.
func (a *rnAnalytics) needless(h *rnHelper) bool {
	w := h.ways
	return !w.open && h.cond == "" && len(w.conds) == 0 && len(h.unsettled) == 0 && len(w.listed) == 0 && len(w.sent) > 0
}

func (a *rnAnalytics) helperLead(h *rnHelper) Lead {
	m, fn, w := h.param.Mod, h.param.Fn, h.ways
	l := newLead(kindEventHelper, a.label(m, fn), m.File, int(fn.StartPosition().Row)+1)
	callers := a.callersOf(m, fn)
	var conds []string
	if h.cond != "" {
		conds = append(conds, h.cond)
	}
	for _, c := range w.conds {
		if !slices.Contains(conds, c) {
			conds = append(conds, c)
		}
	}
	var listed []string
	sent := slices.Clone(w.sent)
	for _, id := range w.listed {
		o := a.helpers[id]
		by := placed(a.label(o.param.Mod, o.param.Fn), o.param.Mod, o.param.Fn)
		if a.needless(o) {
			sent = append(sent, by)
		} else {
			listed = append(listed, by)
		}
	}
	if len(h.sends) > 0 {
		l.Evidence = append(a.sentEvidence(h.sends), evidenceOf(callers, h.nameIn)...)
		l.Reason = "sends an event name that depends on its caller to " + strings.Join(h.pkgs, " and ")
		if len(sent) == 0 && len(conds) == 0 {
			l.Reason += ", and never to AppStorys"
		}
	} else {
		l.Evidence = append([]LeadEvidence{{File: l.File, Line: l.Line, Note: l.Symbol}}, evidenceOf(callers, h.nameIn)...)
		l.Reason = nameAlone(h.named)
	}
	l.Reason += leftOut(len(callers), "its %d calls")
	if len(callers) == 0 {
		l.Reason += "; " + a.noCallers(h.param, l.Symbol)
	}
	rest := w.open || len(h.unsettled) > 0
	if len(sent) > 0 {
		l.Reason += "; AppStorys already gets what comes through " + shortList(sent)
		if w.open {
			l.Reason += ", but not the rest"
		}
	}
	if len(listed) > 0 {
		l.Reason += "; " + shortList(listed) + " calls it, and has a lead of its own"
	}
	for _, text := range h.unsettled {
		l.Reason += ", and " + text
	}
	l.Check = helperCheck
	if len(conds) > 0 {
		l.Reason += "; AppStorys gets it only under a condition (" + shortList(conds) + ")"
		l.Fix = "if the condition is there on purpose (consent, readiness, a chosen set of events), dismiss this; otherwise move the call out of it"
		if h.cond != "" || !rest {
			return l
		}
		l.Fix += "; "
	}
	by := append(slices.Clone(sent), listed...)
	if len(by) > 0 || len(conds) > 0 {
		l.Fix += fmt.Sprintf("if AppStorys should get the rest, add AppStorys.trackEvent(<event name>, undefined, <properties>) beside its other calls, not inside it, or what comes through %s is sent twice", shortList(append(by, conds...)))
		return l
	}
	name := h.name
	if name == h.param.Name && slices.ContainsFunc(callers, func(c rnCall) bool { // it's an object
		args, pos := ts.CallArgs(c.Node), 0
		if p, prop := paramPlace(h.param); prop != "" {
			return false
		} else if p > 0 {
			pos = p
		}
		return c.Node.Kind() == "call_expression" && pos < len(args) && ts.Unwrap(args[pos]).Kind() == "object"
	}) {
		name = ""
	}
	l.Fix = helperFix(name, h.props)
	return l
}

// shortList is the first few of places, in words.
func shortList(places []string) string {
	if n := len(places) - 3; n > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(places[:3], ", "), n)
	}
	return strings.Join(places, " and ")
}

// sayWhichMayCall adds to the Fix of two leads that following both could send an
// event twice: one's function, of fns, calls something the source doesn't settle
// that has the other's name. The leads of fns are the last of out.
func (a *rnAnalytics) sayWhichMayCall(out []Lead, fns []rnFree) {
	helpers := out[len(out)-len(fns):]
	for i, f := range fns {
		var names []string
		ts.Walk(f.Fn, func(n *sitter.Node) bool {
			if n.Kind() == "call_expression" && a.seen[n.Id()] == nil {
				if name := calleeName(f.Mod, n); !slices.Contains(names, name) && a.unsettled(f.Mod, n, name) && a.givesParam(f.Mod, f.Fn, n) {
					names = append(names, name)
				}
			}
			return true
		})
		for _, name := range names {
			said := false
			for j := range out {
				if o := &out[j]; o.Symbol == name && o != &helpers[i] {
					caller, called := helpers[i].Symbol, name
					if caller == called {
						caller, called = caller+" ("+helpers[i].File+")", called+" ("+o.File+")"
					}
					note := fmt.Sprintf("; add it to only one of %s and %s, since %s may call %s", caller, called, caller, called)
					o.Fix += note
					if !said || caller != helpers[i].Symbol {
						helpers[i].Fix += note
					}
					said = true
				}
			}
		}
	}
}

// unsettled reports whether n, a call of something named name, is one of the
// app's functions, but the source doesn't settle which.
func (a *rnAnalytics) unsettled(m *ts.Module, n *sitter.Node, name string) bool {
	if _, ok := a.r.function(m, n.ChildByFieldName("function")); ok {
		return false
	}
	is := func(c rnCall) bool { return c.Node.Id() == n.Id() }
	return slices.ContainsFunc(a.r.loose[name], is) || slices.ContainsFunc(a.r.others[name], is)
}

// directLead is the lead for calls, those that go straight to pkg.
func (a *rnAnalytics) directLead(pkg string, calls []rnCall, listed map[uintptr]string) Lead {
	sortCalls(calls)
	first := calls[0]
	l := newLead(kindEventDirect, pkg, first.Mod.File, int(first.Node.StartPosition().Row)+1)
	l.Count, l.Evidence = len(calls), a.sentEvidence(calls)
	l.Reason = fmt.Sprintf("%d call(s) send an event straight to %s, with no AppStorys event beside them", len(calls), pkg) + leftOut(len(calls), "the %d calls")
	l.Check = "Which of these events should AppStorys get?"
	l.Fix = "the developer chooses which of these AppStorys should get; add AppStorys.trackEvent beside each, or move them into one helper"
	var helpers, places []string
	for _, c := range calls {
		beside := false
		for _, in := range a.callsBeside(c.Mod, c.Node) {
			var name string
			is := func(f rnValue) bool {
				name = listed[f.Node.Id()]
				return name != ""
			}
			if !is(in.fn) && !a.passesOn(in.fn.Mod, in.fn.Node, map[uintptr]bool{}, is) {
				continue
			}
			beside = true
			if !slices.Contains(helpers, name) {
				helpers = append(helpers, name)
			}
		}
		if beside {
			places = append(places, placed("", c.Mod, c.Node))
		}
	}
	if len(helpers) > 0 {
		names := strings.Join(helpers, " or ")
		some := strings.Join(places[:min(len(places), rnMaxLeadEvidence)], ", ")
		if n := len(places) - rnMaxLeadEvidence; n > 0 {
			some += fmt.Sprintf(" and %d more", n)
		}
		l.Reason += fmt.Sprintf("; %d of them in a function that also calls %s (%s)", len(places), names, some)
		l.Fix += "; skip those beside a call to " + names + ", or the event is sent twice"
	}
	return l
}

// joinNamesakes makes one lead of functions of one name in a file, which have
// the same ID, and keeps what each says.
func joinNamesakes(in []Lead) []Lead {
	var out []Lead
	at := map[string]int{}
	for _, l := range in {
		i, ok := at[l.ID]
		if !ok {
			at[l.ID] = len(out)
			out = append(out, l)
			continue
		}
		o := &out[i]
		o.Reason += fmt.Sprintf("; the one on line %d %s", l.Line, l.Reason)
		o.Evidence = append(o.Evidence, l.Evidence...)
		if l.Fix != o.Fix {
			o.Fix += fmt.Sprintf("; for the one on line %d, %s", l.Line, l.Fix)
		}
	}
	return out
}

// noCallers says what is known about the calls of a helper none were found of.
func (a *rnAnalytics) noCallers(f rnFree, name string) string {
	var s extract.CallSite
	a.r.explain(&s, f, nil)
	return cmp.Or(s.Unread, "no use of "+name+" was found")
}

// leftOut says that evidenceOf lists only some of n calls, which what counts.
func leftOut(n int, what string) string {
	if n <= rnMaxLeadEvidence {
		return ""
	}
	return fmt.Sprintf("; only the first %d of "+what+" are listed", rnMaxLeadEvidence, n)
}

// evidenceOf lists calls; name is the event's name in one of them, or nil.
func evidenceOf(calls []rnCall, name func(rnCall) *sitter.Node) []LeadEvidence {
	var out []LeadEvidence
	for _, c := range calls[:min(len(calls), rnMaxLeadEvidence)] {
		out = append(out, LeadEvidence{File: c.Mod.File, Line: int(c.Node.StartPosition().Row) + 1, Note: snippet(c.Mod, c.Node, name(c))})
	}
	return out
}

// sentEvidence is evidenceOf for calls of libraries.
func (a *rnAnalytics) sentEvidence(calls []rnCall) []LeadEvidence {
	return evidenceOf(calls, func(c rnCall) *sitter.Node { return a.seen[c.Node.Id()] })
}

// nameIn is the name that c, a call of h, gives it, or nil.
func (h *rnHelper) nameIn(c rnCall) *sitter.Node {
	pos, prop := h.at.pos, h.at.path
	if h.named == 0 {
		pos, prop = paramPlace(h.param)
	}
	keys := helperNameKeys
	if key, ok := strings.CutPrefix(h.name, h.param.Name+"."); ok && prop == "" { // track(o.title)
		prop = key
	}
	if prop != "" {
		keys = []string{prop}
	}
	return givenName(c, max(pos, 0), keys)
}

// givenName is nameArg for a call or an element.
func givenName(c rnCall, pos int, keys []string) *sitter.Node {
	if c.Node.Kind() != "call_expression" {
		return jsxProp(c.Mod, c.Node, keys)
	}
	return nameArg(c, pos, keys)
}

// snippet is n's source on one line, cut short. name is the event's or screen's
// name in it, or nil: the only literal that shows.
func snippet(m *ts.Module, n, name *sitter.Node) string {
	return oneLine(shownSource(m, n, namedBy(name)))
}

func sortCalls(calls []rnCall) {
	slices.SortStableFunc(calls, func(p, q rnCall) int { return comparePlaces(p.Mod, p.Node, q.Mod, q.Node) })
}

func comparePlaces(m *ts.Module, n *sitter.Node, o *ts.Module, p *sitter.Node) int {
	return cmp.Or(cmp.Compare(m.File, o.File), cmp.Compare(n.StartByte(), p.StartByte()))
}

func functionAround(n *sitter.Node) *sitter.Node {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if ts.IsFunction(p) {
			return p
		}
	}
	return nil
}

// rnVendor is a part of an analytics library.
type rnVendor struct {
	pkg  string
	name string // the export or member it was read by last
	made bool   // a client, not something the package exports itself
}

func vendorPackage(spec string) string {
	if name, _ := splitPackage(spec); slices.Contains(analyticsPackages, name) {
		return name
	}
	return ""
}

// vendorOf follows n to the analytics library it's part of: through imports,
// initializers, clients and hooks, fields of the app's classes, and types.
func (r *rnEventReader) vendorOf(m *ts.Module, n *sitter.Node, steps int) (rnVendor, bool) {
	n = ts.Unwrap(n)
	if n == nil || steps > rnMaxVendorSteps {
		return rnVendor{}, false
	}
	switch n.Kind() {
	case "identifier", "shorthand_property_identifier":
		scope, decl := boundAt(m, n)
		switch {
		case decl != nil:
			return r.vendorDecl(m, decl, scope, m.Text(n), steps+1)
		case scope != nil && ts.IsFunction(scope):
			return vendorType(m, paramNode(scope, m, m.Text(n)))
		case scope == nil:
			if ref, ok := m.Imports[m.Text(n)]; ok {
				return r.vendorImport(m, ref, steps)
			}
		}
	case "member_expression":
		obj, prop := n.ChildByFieldName("object"), m.Text(n.ChildByFieldName("property"))
		if v, ok := r.vendorOf(m, obj, steps); ok {
			v.name = prop
			return v, true
		}
		return r.vendorMember(m, obj, prop, steps+1)
	case "new_expression":
		v, ok := r.vendorOf(m, n.ChildByFieldName("constructor"), steps)
		return rnVendor{pkg: v.pkg, made: true}, ok
	case "call_expression":
		return r.vendorCall(m, n, steps)
	case "ternary_expression":
		return r.vendorEither(m, steps, n.ChildByFieldName("consequence"), n.ChildByFieldName("alternative"))
	case "binary_expression":
		return r.vendorEither(m, steps, n.ChildByFieldName("left"), n.ChildByFieldName("right"))
	}
	return rnVendor{}, false
}

func (r *rnEventReader) vendorEither(m *ts.Module, steps int, options ...*sitter.Node) (rnVendor, bool) {
	for _, n := range options {
		if v, ok := r.vendorOf(m, n, steps); ok {
			return v, true
		}
	}
	return rnVendor{}, false
}

func (r *rnEventReader) vendorCall(m *ts.Module, n *sitter.Node, steps int) (rnVendor, bool) {
	if spec := ts.RequireSpec(n, m.Src); spec != "" {
		pkg := vendorPackage(spec)
		return rnVendor{pkg: pkg, name: "*"}, pkg != ""
	}
	callee, args, name := ts.Unwrap(n.ChildByFieldName("function")), ts.CallArgs(n), calleeName(m, n)
	if name == "bind" && callee.Kind() == "member_expression" {
		return r.vendorOf(m, callee.ChildByFieldName("object"), steps)
	}
	if v, ok := r.vendorOf(m, callee, steps); ok {
		return rnVendor{pkg: v.pkg, made: true}, true // createClient(), usePostHog()
	}
	if v, ok := vendorType(m, n.ChildByFieldName("type_arguments")); ok {
		return v, true // createContext<PostHog>()
	}
	if len(args) > 0 && (name == "useContext" || slices.Contains(passThrough, name)) {
		return r.vendorOf(m, args[0], steps)
	}
	fn := rnValue{Mod: m}
	if name == "useMemo" && len(args) > 0 && ts.IsFunction(args[0]) {
		fn.Node = args[0]
	} else if f, ok := r.function(m, callee); ok {
		fn = f
	} else {
		return rnVendor{}, false
	}
	if v, ok := vendorType(fn.Mod, fn.Node); ok {
		return v, true
	}
	return r.vendorEither(fn.Mod, steps+1, ts.ReturnedExprs(fn.Node, fn.Mod.Src)...)
}

// vendorDecl is what decl, in scope, gives name: by its type, its value, or what
// is assigned to it later.
func (r *rnEventReader) vendorDecl(m *ts.Module, decl, scope *sitter.Node, name string, steps int) (rnVendor, bool) {
	if decl.Kind() != "variable_declarator" || steps > rnMaxVendorSteps {
		return rnVendor{}, false
	}
	value := decl.ChildByFieldName("value")
	if prop := boundProp(m, decl, name); prop != "" { // const { track } = useAnalytics()
		if v, ok := r.vendorOf(m, value, steps); ok {
			v.name = prop
			return v, true
		}
		return r.vendorMember(m, value, prop, steps)
	}
	if v, ok := vendorType(m, decl); ok {
		return v, true
	}
	if v, ok := r.vendorOf(m, value, steps); ok {
		return v, true
	}
	return r.vendorEither(m, steps, r.reassigned(m, decl, scope, name)...)
}

func (r *rnEventReader) vendorImport(m *ts.Module, ref ts.ImportRef, steps int) (rnVendor, bool) {
	if pkg := vendorPackage(ref.Spec); pkg != "" {
		return rnVendor{pkg: pkg, name: ref.Name}, true
	}
	f := r.x.file(m.File, ref.Spec)
	if f == "" || strings.Contains(f, "node_modules/") {
		return rnVendor{}, false
	}
	t := r.x.module(f)
	if t == nil || ref.Name == "*" {
		return rnVendor{}, false
	}
	return r.vendorExport(t, ref.Name, steps+1)
}

func (r *rnEventReader) vendorExport(m *ts.Module, name string, steps int) (rnVendor, bool) {
	if steps > rnMaxVendorSteps {
		return rnVendor{}, false
	}
	if e, ok := m.Exports[name]; ok {
		if e.From != nil {
			return r.vendorImport(m, *e.From, steps)
		}
		if e.Node != nil {
			return r.vendorOf(m, e.Node, steps)
		}
		name = e.Local
	}
	// `export let client` has no entry of its own in Exports.
	root := m.Tree.RootNode()
	if decl := declaredIn(root, m, name); decl != nil {
		return r.vendorDecl(m, decl, root, name, steps)
	}
	if ref, ok := m.Imports[name]; ok {
		return r.vendorImport(m, ref, steps)
	}
	for _, spec := range m.StarExports {
		if v, ok := r.vendorImport(m, ts.ImportRef{Spec: spec, Name: name}, steps); ok {
			return v, true
		}
	}
	return rnVendor{}, false
}

// vendorMember is the property prop of obj, one of the app's own objects,
// classes or modules.
func (r *rnEventReader) vendorMember(m *ts.Module, obj *sitter.Node, prop string, steps int) (rnVendor, bool) {
	var o rnValue
	ok := false
	r.fresh(func() { o, ok = r.x.value(m, obj, 0) })
	if !ok || o.Mod == nil || o.Undef || o.SDK != "" || strings.Contains(o.Mod.File, "node_modules/") {
		return rnVendor{}, false
	}
	switch {
	case o.Node == nil:
		return r.vendorExport(o.Mod, prop, steps)
	case o.Node.Kind() == "object":
		if value, ok := ts.Property(o.Node, o.Mod.Src, prop); ok {
			if v, ok := r.vendorOf(o.Mod, value, steps); ok {
				return v, true
			}
		}
	case !ts.IsClass(o.Node):
		return rnVendor{}, false
	}
	var values []*sitter.Node
	var found rnVendor
	if id := o.Node.ChildByFieldName("name"); id != nil { // Tracker.client = new Mixpanel()
		static := o.Mod.Text(id) + "." + prop
		ts.Walk(o.Mod.Tree.RootNode(), func(n *sitter.Node) bool {
			if n.Kind() == "assignment_expression" && o.Mod.Text(n.ChildByFieldName("left")) == static {
				values = append(values, n.ChildByFieldName("right"))
			}
			return true
		})
	}
	ts.Walk(o.Node, func(n *sitter.Node) bool {
		switch n.Kind() {
		case "public_field_definition":
			if id := n.ChildByFieldName("name"); id != nil && o.Mod.Text(id) == prop {
				if v, ok := vendorType(o.Mod, n); ok {
					found = v
				}
				values = append(values, n.ChildByFieldName("value"))
			}
		case "required_parameter": // constructor(private client: PostHog)
			if id := n.ChildByFieldName("pattern"); id != nil && o.Mod.Text(id) == prop && n.NamedChildCount() > 0 && n.NamedChild(0).Kind() == "accessibility_modifier" {
				if v, ok := vendorType(o.Mod, n); ok {
					found = v
				}
			}
		case "assignment_expression":
			if left := n.ChildByFieldName("left"); left != nil && o.Mod.Text(left) == "this."+prop {
				values = append(values, n.ChildByFieldName("right"))
			}
		}
		return found.pkg == ""
	})
	if found.pkg != "" {
		return found, true
	}
	return r.vendorEither(o.Mod, steps, values...)
}

// vendorType is the library whose type n, a declaration or type arguments, names.
func vendorType(m *ts.Module, n *sitter.Node) (rnVendor, bool) {
	if n == nil {
		return rnVendor{}, false
	}
	t := n
	if n.Kind() != "type_arguments" {
		if t = n.ChildByFieldName("type"); t == nil {
			t = n.ChildByFieldName("return_type")
		}
	}
	pkg := ""
	ts.Walk(t, func(c *sitter.Node) bool {
		switch c.Kind() {
		case "object_type", "function_type": // one inside it isn't what the value is
			return false
		case "type_identifier", "identifier":
			if ref, ok := m.Imports[m.Text(c)]; ok && pkg == "" {
				pkg = vendorPackage(ref.Spec)
			}
		}
		return pkg == ""
	})
	return rnVendor{pkg: pkg, made: true}, pkg != ""
}

// boundAt is where id is given its meaning: the function whose parameter it is,
// the loop, or the block or file, with its declaration there. A nil scope is an
// import or a global.
func boundAt(m *ts.Module, id *sitter.Node) (scope, decl *sitter.Node) {
	name := m.Text(id)
	for p := id.Parent(); p != nil; p = p.Parent() {
		switch {
		case ts.IsFunction(p):
			if declaresParam(p, m, name) {
				return p, nil
			}
		case p.Kind() == "for_in_statement":
			if binds(m, p.ChildByFieldName("left"), name) {
				return p, nil
			}
		case p.Kind() == "statement_block" || p.Kind() == "program":
			if d := declaredIn(p, m, name); d != nil {
				return p, d
			}
		}
	}
	return nil, nil
}

func binds(m *ts.Module, pattern *sitter.Node, name string) bool {
	known, unknown := ts.Bindings(pattern, m.Src)
	return slices.Contains(unknown, name) || slices.ContainsFunc(known, func(b ts.Binding) bool { return b.Name == name })
}

// declaredIn is block's own declaration of name, one without a value included.
func declaredIn(block *sitter.Node, m *ts.Module, name string) *sitter.Node {
	for _, c := range ts.Children(block) {
		if c.Kind() == "export_statement" {
			if c = c.ChildByFieldName("declaration"); c == nil {
				continue
			}
		}
		switch c.Kind() {
		case "function_declaration", "generator_function_declaration", "class_declaration", "abstract_class_declaration":
			if id := c.ChildByFieldName("name"); id != nil && m.Text(id) == name {
				return c
			}
		case "lexical_declaration", "variable_declaration":
			for _, d := range ts.Children(c) {
				if binds(m, d.ChildByFieldName("name"), name) {
					return d
				}
			}
		}
	}
	return nil
}

// boundProp is the property of its value that decl gives name, or "".
func boundProp(m *ts.Module, decl *sitter.Node, name string) string {
	known, _ := ts.Bindings(decl.ChildByFieldName("name"), m.Src)
	for _, b := range known {
		if b.Name == name {
			return b.Prop
		}
	}
	return ""
}

// classOfProps is the class n is the props of, for `this.props`.
func classOfProps(m *ts.Module, n *sitter.Node) *sitter.Node {
	if n.Kind() != "member_expression" || m.Text(n) != "this.props" {
		return nil
	}
	for p := n.Parent(); p != nil; p = p.Parent() {
		if ts.IsClass(p) {
			return p
		}
	}
	return nil
}

// paramsIn are the parameters n's value depends on, of the functions around it
// that something calls. It follows variables and loops, and leaves out what only
// chooses between values.
func paramsIn(m *ts.Module, n *sitter.Node) []rnFree {
	var out []rnFree
	seen := map[uintptr]bool{} // the variables followed
	var walk func(n *sitter.Node)
	name := func(id *sitter.Node) {
		scope, decl := boundAt(m, id)
		if scope == nil {
			return
		}
		f := rnFree{m, scope, m.Text(id)}
		switch {
		case decl != nil:
			if seen[decl.Id()] || scope.Kind() == "program" || decl.Kind() != "variable_declarator" {
				return
			}
			seen[decl.Id()] = true
			walk(decl.ChildByFieldName("value"))
			for _, v := range reassigned(m, decl, scope, f.Name) {
				walk(v)
			}
		case !ts.IsFunction(scope):
			walk(scope.ChildByFieldName("right"))
		case !within(n, scope): // a function inside the value has its own
		default:
			if _, list := loopOver(f); list != nil {
				walk(list)
			} else if !isCallback(m, scope) {
				out = append(out, f)
			}
		}
	}
	walk = func(n *sitter.Node) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "identifier", "shorthand_property_identifier":
			name(n)
			return
		case "ternary_expression":
			walk(n.ChildByFieldName("consequence"))
			walk(n.ChildByFieldName("alternative"))
			return
		case "member_expression":
			if class := classOfProps(m, n); class != nil {
				out = append(out, rnFree{m, class, "props"})
				return
			}
		}
		for _, c := range ts.Children(n) {
			walk(c)
		}
	}
	walk(n)
	return out
}

// isCallback reports whether fn is handed over where it's written, to a library
// or an element: nothing calls it by a name.
func isCallback(m *ts.Module, fn *sitter.Node) bool {
	p := fn.Parent()
	if p == nil || p.Kind() == "jsx_expression" {
		return true
	}
	if p.Kind() != "arguments" {
		return false
	}
	name := calleeName(m, p.Parent())
	return !slices.Contains(passThrough, name) && name != "memo" && name != "forwardRef"
}

// declaredName is the name the function or class n goes by in its file, through
// calls such as memo(), or the file's own name when it has none.
func declaredName(m *ts.Module, n *sitter.Node) string {
	for ; n != nil; n = n.Parent() {
		switch n.Kind() {
		case "arguments", "call_expression", "arrow_function", "parenthesized_expression", "as_expression":
			continue
		}
		if id := n.ChildByFieldName("name"); id != nil {
			return m.Text(id)
		}
		if n.Kind() != "function_expression" && n.Kind() != "class" {
			break
		}
	}
	return fileLabel(m.File)
}
