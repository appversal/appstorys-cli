package cli

import (
	"bytes"
	"fmt"
	"maps"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/project"
)

// sweepReactNative lists what a React Native app's integration may have missed,
// and the files of the screens the CLI does list.
func sweepReactNative(app *App, info project.ProjectInfo) (leads []Lead, listed []string, notLoaded SweepNotLoaded, err error) {
	inv, err := reactNativeInventory(app)
	if err != nil {
		return nil, nil, notLoaded, err
	}
	defer inv.close()
	leads, notLoaded = screenLeads(app, inv)
	sites, err := scanPlatform(app, info)
	if err != nil {
		return nil, nil, notLoaded, err
	}
	loaded := slices.DeleteFunc(slices.Clone(inv.Files), func(f string) bool { return inv.Index.unused[f] })
	leads = append(leads, registrationLeads(inv.Unread)...)
	leads = append(leads, trackerLeads(app, sites, inv)...)
	// Not the scan's reader: that one ran on an index of its own, already closed.
	leads = append(leads, analyticsLeads(app, inv, newRNEventReader(app, inv.Index, loaded))...)
	leads = append(leads, helperLeads(sites)...)
	for i := range leads {
		leads[i].Platform = string(info.Platform)
	}
	for _, s := range inv.Screens {
		if s.Comp != nil {
			listed = append(listed, s.Comp.Mod.File)
		} else {
			listed = append(listed, s.File) // where it's registered is all that's known
		}
	}
	return leads, listed, notLoaded, nil
}

func registrationLeads(unread []rnUnread) []Lead {
	var out []Lead
	for _, u := range unread {
		l := newLead(kindRegistrationUnread, u.What, u.File, u.Line)
		l.Reason, l.Fix = u.problem(), u.fix()
		l.Check = "What does it register, and are those screens in the CLI's list?"
		out = append(out, l)
	}
	return out
}

// helperLeads are the event helpers whose callers can't be tied to them. Other
// unread names, such as one in a package that isn't installed, are status's.
func helperLeads(sites []extract.CallSite) []Lead {
	var out []Lead
	for _, s := range sites {
		if s.Kind != "event" || !strings.Contains(s.Fix, "under wrappers") {
			continue
		}
		helper, _, _ := strings.Cut(s.Unread, " ") // "track takes it from its caller, ..."
		l := newLead(kindHelperUnread, helper, s.File, s.Line)
		l.Reason, l.Fix = s.Unread, s.Fix
		l.Check = "Are the calls named here calls of this helper?"
		out = append(out, l)
	}
	return out
}

// trackerLeads are the app's own components that pass a prop on as
// AppStorys.Screen's name.
func trackerLeads(app *App, sites []extract.CallSite, inv rnInventory) []Lead {
	listed := map[string]bool{}
	for _, s := range inv.Screens {
		if s.Comp != nil {
			listed[s.compKey()] = true
		}
	}
	var out []Lead
	for _, s := range sites {
		if s.Kind != "screen" || s.Via != "AppStorys.Screen" || !s.Dynamic || inv.Index.unused[s.File] {
			continue
		}
		m := inv.Index.module(s.File)
		if m == nil {
			continue
		}
		el := callAt(m, s)
		comp, prop, ok := screenNameProp(m, el)
		if !ok || listed[nodeKey(m, comp)] {
			continue
		}
		name := declaredName(m, comp)
		if slices.ContainsFunc(app.Config.Screens.Trackers, func(t config.TrackerConfig) bool { return t.Widget == name }) {
			continue
		}
		l := newLead(kindTracker, name, s.File, int(comp.StartPosition().Row)+1)
		l.Evidence = []LeadEvidence{{File: s.File, Line: s.Line, Note: snippet(m, el, screenName(m, el))}}
		l.Reason = "passes its " + prop + " prop on as AppStorys.Screen's name, so the CLI can't name the screens that use it"
		l.Check = "Do the screens that use it pass the names campaigns should target?"
		l.Fix = fmt.Sprintf("add to .appstorys-cli.yaml under screens.trackers: {widget: %s, name_arg: %s}", name, prop)
		out = append(out, l)
	}
	return out
}

// screenName is the value of el's name prop, or nil.
func screenName(m *ts.Module, el *sitter.Node) *sitter.Node {
	return jsxProp(m, el, []string{"name"})
}

// jsxProp is the value of the first of names that the element el is given, or nil.
func jsxProp(m *ts.Module, el *sitter.Node, names []string) *sitter.Node {
	for _, name := range names {
		for _, a := range ts.Children(el) {
			if parts := ts.Children(a); a.Kind() == "jsx_attribute" && len(parts) == 2 && m.Text(parts[0]) == name {
				return parts[1]
			}
		}
	}
	return nil
}

// screenNameProp is the prop el, an <AppStorys.Screen>, takes its name from, and
// the component it's a prop of.
func screenNameProp(m *ts.Module, el *sitter.Node) (comp *sitter.Node, prop string, ok bool) {
	for _, a := range ts.Children(el) {
		parts := ts.Children(a)
		switch {
		case a.Kind() == "jsx_attribute" && len(parts) == 2 && m.Text(parts[0]) == "name":
			return passedProp(m, parts[1], 0)
		case a.Kind() == "jsx_expression" && len(parts) == 1 && parts[0].Kind() == "spread_element":
			if comp = propsOf(m, parts[0].NamedChild(0)); comp != nil { // {...rest}
				prop, ok = "name", true
			}
		}
	}
	return comp, prop, ok
}

// passedProp is the prop n is, unchanged, and its component.
func passedProp(m *ts.Module, n *sitter.Node, hops int) (comp *sitter.Node, prop string, ok bool) {
	n = ts.Unwrap(n)
	if n == nil || hops > rnMaxHops {
		return nil, "", false
	}
	switch n.Kind() {
	case "binary_expression": // name ?? 'Home'
		return passedProp(m, n.ChildByFieldName("left"), hops+1)
	case "member_expression":
		comp = propsOf(m, n.ChildByFieldName("object"))
		return comp, m.Text(n.ChildByFieldName("property")), comp != nil
	case "identifier":
		scope, decl := boundAt(m, n)
		switch {
		case scope == nil:
		case decl == nil && ts.IsFunction(scope):
			pos, prop := paramPlace(rnFree{m, scope, m.Text(n)})
			return scope, prop, pos == 0 && prop != ""
		case decl != nil && decl.Kind() == "variable_declarator":
			if prop := boundProp(m, decl, m.Text(n)); prop != "" {
				comp = propsOf(m, decl.ChildByFieldName("value"))
				return comp, prop, comp != nil
			}
			return passedProp(m, decl.ChildByFieldName("value"), hops+1)
		}
	}
	return nil, "", false
}

// propsOf is the component n, an expression, is the props of: props, the
// ...rest of them, or this.props.
func propsOf(m *ts.Module, n *sitter.Node) *sitter.Node {
	n = ts.Unwrap(n)
	if n == nil {
		return nil
	}
	if class := classOfProps(m, n); class != nil {
		return class
	}
	if n.Kind() != "identifier" {
		return nil
	}
	scope, decl := boundAt(m, n)
	if scope == nil || decl != nil || !ts.IsFunction(scope) {
		return nil
	}
	if pos, prop := paramPlace(rnFree{m, scope, m.Text(n)}); pos != 0 || prop != "" {
		return nil
	}
	return scope
}

var (
	rnNamedScreen  = regexp.MustCompile(`^[A-Z]\w*(Screen|Page|Scene)$`)
	rnScreenFolder = regexp.MustCompile(`(?i)^(screens|pages|scenes)$`)
)

const shownInLoop = "shown only by components that show each other"

// screenLeads are the components named or filed like screens that the CLI
// doesn't list, unless only listed screens show them: those are their parts. One
// nothing seems to use is a lead too, since the use may be one the CLI can't read.
// It needs x.events unset, since the index follows calls differently with it.
func screenLeads(app *App, inv rnInventory) ([]Lead, SweepNotLoaded) {
	w := newScreenWalk(inv)
	defer w.close()
	found, notLoaded := w.candidates(app, inv)
	w.climb(found)

	leads := make([]*Lead, len(found))
	unregistered := func(i int, why string, evidence LeadEvidence) {
		c := found[i]
		l := newLead(kindScreenUnregistered, c.name, c.mod.File, c.line)
		l.Reason = c.like + ", not in the screen list, and " + why
		l.Evidence = []LeadEvidence{evidence}
		l.Fix = "find what shows it: describe that under screens.route_helpers or screens.route_tables in .appstorys-cli.yaml, or add " + c.name + " under screens.extra"
		leads[i] = &l
	}
	var unshown []rnHolder
	for i, c := range found {
		p, inListed, _ := w.outside(c)
		shown := w.places[c.key]
		switch {
		case p != nil:
			l := newLead(kindScreenElsewhere, c.name, c.mod.File, c.line)
			l.Reason = c.like + ", not in the screen list, and shown by " + p.shower()
			l.Evidence = []LeadEvidence{p.elementEvidence()}
			l.Fix = "if so, add " + c.name + " under screens.extra in .appstorys-cli.yaml, then run status"
			leads[i] = &l
		case !inListed && len(shown) > 0:
			unregistered(i, shownInLoop, shown[0].elementEvidence())
		case !inListed:
			c.by = byValue
			unshown = append(unshown, c)
		}
	}
	uses := w.find(unshown)
	for i, c := range found {
		used, sought := uses[c.key]
		if !sought {
			continue
		}
		at := slices.IndexFunc(used, func(p rnPlace) bool { return p.mod.File != c.mod.File })
		if at < 0 {
			// In its own file, one that only reads or sets a property says nothing, and
			// one in a listed screen makes it that screen's part.
			used = slices.DeleteFunc(used, rnPlace.takesProperty)
			at = slices.IndexFunc(used, func(p rnPlace) bool { return !p.listed })
			if at < 0 && len(used) > 0 {
				continue
			}
		}
		if at < 0 && c.private {
			continue // dead code, which a linter finds
		}
		why, evidence := "used but never shown as an element", LeadEvidence{File: c.mod.File, Line: c.line, Note: c.name}
		if at >= 0 {
			evidence = used[at].evidence(used[at].text())
		}
		if w.inItself[c.key] {
			why = shownInLoop
		}
		unregistered(i, why, evidence)
		if at < 0 && !w.inItself[c.key] { // the CLI may have lost track of it
			leads[i].Reason = "exported from a file the app loads, but the CLI found nothing that uses it"
			if w.root == "" { // which files it loads isn't known
				leads[i].Reason = "exported, but the CLI found nothing that uses it"
			}
		}
	}

	var out []Lead
	for i, l := range leads {
		if l != nil {
			if found[i].bare {
				l.Fix = "if so, declare it as const " + l.Symbol + " = ... in its file, add " + l.Symbol + " under screens.extra in .appstorys-cli.yaml, then run status"
			}
			l.Check = "Does it fill the screen when shown, and could a campaign target it?"
			out = append(out, *l)
		}
	}
	return out, notLoaded
}

// screenWalk follows components up to what shows them.
type screenWalk struct {
	x        *rnIndex
	imports  *rnImporters
	files    []string                      // those the app loads
	root     string                        // the key of the app's root
	listed   map[string]bool               // listed screens, and the declarations they're registered through
	places   map[string][]rnPlace          // where each holder climbed so far is shown
	values   map[string][]rnPlace          // where those with no element are used instead; see climb
	inItself map[string]bool               // holders with an element inside themselves
	refs     map[*ts.Module][]*sitter.Node // see readReferences
}

// rnHolder is a component, or another top-level declaration with an element in
// it: a helper that returns one, an object of them.
type rnHolder struct {
	key     string // see nodeKey
	of      string // the component it resolves to, when that's declared elsewhere: Home, for withHeader(Home, <Tip />)
	name    string
	names   []string // what its own file calls it
	mod     *ts.Module
	line    int
	like    string // for a candidate, why it is one
	end     int    // for a candidate, its last line
	private bool   // for a candidate, not exported
	bare    bool   // for a candidate, not declared under a name, so screens.extra can't find it
	by      rnSeek
}

// rnSeek is what to look for to find where a holder is shown.
type rnSeek int

const (
	byElement rnSeek = iota
	byName           // any use of its name: it isn't a component
	byValue          // a component's uses other than as an element
)

// rnPlace is where a holder is shown or used.
type rnPlace struct {
	mod    *ts.Module
	node   *sitter.Node
	in     *rnHolder // nil when no declaration holds it
	root   bool      // in the app's root
	listed bool      // in a listed screen
}

func (p rnPlace) evidence(note string) LeadEvidence {
	return LeadEvidence{File: p.mod.File, Line: int(p.node.StartPosition().Row) + 1, Note: note}
}

// text is the source of a use: () => import('./Page') for a function that's a
// property and only imports the page, since no setting reads a table of those.
func (p rnPlace) text() string {
	n := p.node
	if fn := n.Parent(); ts.DynamicImportSpec(n, p.mod.Src) != "" && fn != nil && fn.Kind() == "arrow_function" && fn.Parent() != nil && fn.Parent().Kind() == "pair" {
		n = fn
	}
	return shownSource(p.mod, n, nil)
}

func (p rnPlace) elementEvidence() LeadEvidence {
	return p.evidence("<" + ts.JSXName(p.node, p.mod.Src) + " />")
}

func (p rnPlace) shower() string {
	if p.in == nil || p.in.name == "" {
		return p.mod.File
	}
	return p.in.name
}

// nodeKey identifies a declaration's value across the index, as compKey does.
func nodeKey(m *ts.Module, n *sitter.Node) string {
	return fmt.Sprintf("%s\x00%d", m.File, n.StartByte())
}

func newScreenWalk(inv rnInventory) *screenWalk {
	w := &screenWalk{x: inv.Index, listed: map[string]bool{}, inItself: map[string]bool{}, places: map[string][]rnPlace{}, values: map[string][]rnPlace{}, refs: map[*ts.Module][]*sitter.Node{}}
	for _, f := range inv.Files {
		if !w.x.unused[f] {
			w.files = append(w.files, f)
		}
	}
	w.imports = newRNImporters(w.x, w.files, packageDeps(w.x.root))
	for _, s := range inv.Screens {
		if s.Comp != nil {
			w.list(s)
		}
	}
	if inv.RootErr == nil {
		w.root = nodeKey(inv.Root.Mod, inv.Root.node())
	}
	return w
}

func (w *screenWalk) close() {
	w.imports.aim(nil)
	w.x.platform = "ios"
}

// list records s's component, and the declarations it's registered through: for
// `const HomeScreen = withHeader(Home, <Tip />)`, HomeScreen's too.
func (w *screenWalk) list(s rnScreen) {
	key := s.compKey()
	w.listed[key] = true
	var through func(v rnValue)
	through = func(v rnValue) {
		c, ok := w.x.componentOf(v, 0)
		if !ok || nodeKey(c.Mod, c.Node) != key {
			return
		}
		if v.Node == nil {
			v, _ = w.x.exported(v.Mod, "default", 0)
		}
		k := nodeKey(v.Mod, v.Node)
		if k == key || w.listed[k] {
			return
		}
		w.listed[k] = true
		for _, n := range references(v.Node) {
			if spec := ts.DynamicImportSpec(n, v.Mod.Src); spec != "" {
				if t := w.x.module(w.x.file(v.Mod.File, spec)); t != nil {
					for export := range t.Exports {
						if e, ok := w.x.exported(t, export, 0); ok {
							through(e)
						}
					}
				}
			} else if inner, ok := w.x.value(v.Mod, n, 0); ok {
				through(inner)
			}
		}
	}
	for _, platform := range rnPlatforms(s.File) {
		w.x.platform = platform
		m := w.x.module(s.File)
		if m == nil {
			break
		}
		root, props, _ := strings.Cut(s.CompName, ".")
		v, ok := w.x.local(m, root, nil, 0)
		if s.Via == "expo-router" {
			v, ok = w.x.exported(m, "default", 0)
			props = ""
		}
		for _, prop := range strings.FieldsFunc(props, func(r rune) bool { return r == '.' }) {
			if ok {
				v, ok = w.x.memberOf(v, prop, 0)
			}
		}
		if !ok {
			continue
		}
		if c, ok := w.x.componentOf(v, 0); ok && nodeKey(c.Mod, c.Node) == key {
			through(v)
		}
	}
}

// candidates are the unlisted components named or filed like screens. Those in
// files the app never loads are only counted.
func (w *screenWalk) candidates(app *App, inv rnInventory) ([]rnHolder, SweepNotLoaded) {
	skip := map[string]bool{} // screens listed by name, their source not found
	for _, s := range inv.Screens {
		if s.Comp == nil {
			skip[s.CompName] = true
		}
	}
	for _, name := range app.Config.Screens.Ignore {
		skip[name] = true
	}
	expo := w.x.expoRouterDir(inv.Files) != ""

	var filed, others []string
	for _, f := range inv.Files {
		switch {
		case expo && rnLayout.MatchString(path.Base(f)):
		case filedLikeScreen(f), rnNamedScreen.MatchString(fileLabel(f)): // its source may not say so
			filed = append(filed, f)
		default:
			others = append(others, f)
		}
	}
	named := []string{"Screen", "Page", "Scene"}
	mods := append(w.x.modulesWith(filed, append([]string{"export"}, named...)), w.x.modulesWith(others, named)...)

	var out []rnHolder
	notLoaded := SweepNotLoaded{Folders: []string{}}
	for _, m := range mods {
		var found []rnHolder
		for _, c := range w.declaredHere(m) {
			if !w.listed[c.key] && c.key != w.root && !skip[c.name] && !slices.ContainsFunc(c.names, func(n string) bool { return skip[n] }) && !(c.private && registers(c, inv.Unread)) {
				found = append(found, c)
			}
		}
		if len(found) == 0 || w.x.onlyWeb(m.File) {
			continue
		}
		if !w.x.unused[m.File] {
			out = append(out, found...)
			continue
		}
		if !slices.ContainsFunc(found, func(c rnHolder) bool { return !c.private }) {
			continue
		}
		notLoaded.Count++
		top, _, _ := strings.Cut(m.File, "/")
		notLoaded.Folders = append(notLoaded.Folders, top+"/")
	}
	slices.Sort(notLoaded.Folders)
	notLoaded.Folders = slices.Compact(notLoaded.Folders)
	return out, notLoaded
}

// registers reports whether c holds a registration the CLI couldn't read, as
// `const AppScreen = (props) => <Stack.Screen {...props} />` does. That's a
// registration-unread lead, and not a screen.
func registers(c rnHolder, unread []rnUnread) bool {
	return slices.ContainsFunc(unread, func(u rnUnread) bool {
		return u.Components == 0 && u.File == c.mod.File && c.line <= u.Line && u.Line <= c.end
	})
}

// onlyWeb reports whether each platform loads a variant of f in its place, as
// X.native.tsx is for X.tsx.
func (x *rnIndex) onlyWeb(f string) bool {
	defer func(p string) { x.platform = p }(x.platform)
	base := rnSourceExt.ReplaceAllString(f, "")
	for _, platform := range []string{"ios", "android"} {
		x.platform = platform
		loaded := rnSourceExt.ReplaceAllString(x.source(base), "")
		if loaded != base+"."+platform && loaded != base+".native" {
			return false
		}
	}
	return true
}

// filedLikeScreen reports whether f, or the folder it is the index of, is
// directly in a folder of screens.
func filedLikeScreen(f string) bool {
	dir := path.Dir(f)
	if path.Base(rnStem(f)) == "index" {
		dir = path.Dir(dir)
	}
	return rnScreenFolder.MatchString(path.Base(dir))
}

// fileLabel is what an import of f ends in.
func fileLabel(f string) string {
	if stem := rnStem(f); path.Base(stem) != "index" {
		return path.Base(stem)
	}
	return path.Base(path.Dir(f))
}

// declaredHere are the components m declares at its top level that are named like
// screens. When m is filed like a screen, so is the export it's about: its default
// or its namesake, or any of them when it has neither.
func (w *screenWalk) declaredHere(m *ts.Module) []rnHolder {
	w.x.platform = rnPlatforms(m.File)[0]
	var all []rnHolder
	add := func(c rnComponent, private bool, names ...string) (at int) {
		if c.Navigator || c.Mod.File != m.File || !elementName(c.Name) || !holdsJSX(c.Node) {
			return -1
		}
		key := nodeKey(m, c.Node)
		at = slices.IndexFunc(all, func(h rnHolder) bool { return h.key == key })
		if at < 0 {
			at = len(all)
			all = append(all, rnHolder{key: key, mod: m, line: c.line(), end: int(c.Node.EndPosition().Row) + 1, private: private})
		}
		for _, name := range names {
			if name != "" && !slices.Contains(all[at].names, name) {
				all[at].names = append(all[at].names, name)
			}
		}
		return at
	}
	main := -1
	for _, export := range slices.Sorted(maps.Keys(m.Exports)) {
		v, ok := w.x.exported(m, export, 0)
		if !ok {
			continue
		}
		c, ok := w.x.componentOf(v, 0)
		if !ok {
			continue
		}
		at := add(c, false, c.Name, m.Exports[export].Local)
		if at < 0 {
			continue
		}
		if export == "default" || main < 0 && plainName(export) == plainName(fileLabel(m.File)) {
			main = at
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.Decls)) {
		if !rnNamedScreen.MatchString(name) {
			continue
		}
		if c, ok := w.x.component(m, m.Decls[name], 0); ok {
			add(c, true, name)
		}
	}

	var out []rnHolder
	for i, h := range all {
		if len(h.names) == 0 { // export default () => <View />
			h.name = fileLabel(m.File)
		} else {
			h.name = h.names[0]
		}
		// screens.extra finds a component by the name it's declared under.
		declared := func(n string) bool { return m.Decls[n] != nil }
		at := slices.IndexFunc(h.names, declared)
		if h.bare = at < 0; !h.bare {
			h.name = h.names[at]
		}
		named := slices.IndexFunc(h.names, rnNamedScreen.MatchString)
		switch {
		case named >= 0:
			h.like = "named like a screen"
			if declared(h.names[named]) {
				h.name = h.names[named]
			}
		case rnNamedScreen.MatchString(h.name):
			h.like = "named like a screen"
		case (i == main || main < 0) && !h.private && filedLikeScreen(m.File):
			h.like = "filed like a screen"
		default:
			continue
		}
		out = append(out, h)
	}
	return out
}

// elementName reports whether name can be an element's: a function with a small
// letter is called instead. An unnamed default export gets its name on import.
func elementName(name string) bool { return name == "" || unicode.IsUpper(rune(name[0])) }

func holdsJSX(n *sitter.Node) bool {
	found := false
	ts.Walk(n, func(c *sitter.Node) bool {
		found = found || ts.IsJSX(c)
		return !found
	})
	return found
}

// rnPlatforms are the platforms that load file, by its name.
func rnPlatforms(file string) []string {
	switch base := path.Base(file); {
	case strings.Contains(base, ".android."):
		return []string{"android"}
	case strings.Contains(base, ".ios."):
		return []string{"ios"}
	}
	return []string{"ios", "android"}
}

// climb finds what shows each of found, then what shows that, for as long as it
// can still settle one of them. Something above found that has no element is
// shown by the components it's passed on in, such as a list's header.
func (w *screenWalk) climb(found []rnHolder) {
	for level := found; len(level) > 0; {
		for key, places := range w.find(level) {
			if _, climbed := w.places[key]; climbed {
				w.values[key] = slices.DeleteFunc(places, rnPlace.passesNothingOn)
			} else {
				w.places[key] = places
			}
		}
		level = nil
		for _, c := range found {
			from, _, next := w.outside(c)
			if from != nil {
				continue
			}
			for _, h := range next {
				if !slices.ContainsFunc(level, func(l rnHolder) bool { return l.key == h.key }) {
					level = append(level, h)
				}
			}
		}
	}
}

// passesNothingOn reports whether p, a component's use, can't show it: outside
// any declaration, or only for a property of it.
func (p rnPlace) passesNothingOn() bool {
	return p.in == nil && !p.listed && !p.root || p.takesProperty()
}

// takesProperty reports whether p only reads or sets a property of the component.
func (p rnPlace) takesProperty() bool {
	parent := p.node.Parent()
	if parent == nil || parent.Kind() != "member_expression" {
		return false
	}
	object := parent.ChildByFieldName("object")
	return object != nil && object.Id() == p.node.Id()
}

// outside is the place showing c from which a path reaches the root, or
// something nothing shows, without a listed screen; nil when none is known.
// inListed reports whether a path stopped at a listed screen, and next are the
// holders at the end of the others, still to climb.
func (w *screenWalk) outside(c rnHolder) (from *rnPlace, inListed bool, next []rnHolder) {
	type step struct{ place, first rnPlace }
	var queue []step
	for _, p := range w.places[c.key] {
		queue = append(queue, step{p, p})
	}
	seen := map[string]bool{c.key: true}
	for ; len(queue) > 0; queue = queue[1:] {
		s := queue[0]
		in := s.place.in
		switch {
		case s.place.listed:
			inListed = true
			continue
		case s.place.root || in == nil:
			return &s.first, inListed, nil
		case seen[in.key]:
			continue
		}
		seen[in.key] = true
		h := *in
		up, climbed := w.places[h.key]
		if climbed && len(up) == 0 && h.by == byElement {
			h.by = byValue
			up, climbed = w.values[h.key]
		}
		switch {
		case !climbed:
			next = append(next, h)
		case len(up) == 0:
			return &s.first, inListed, nil
		}
		for _, p := range up {
			queue = append(queue, step{p, s.first})
		}
	}
	return nil, inListed, next
}

// find lists where each of targets is shown, or used, by key and in the order of
// the files. Every target gets an entry.
func (w *screenWalk) find(targets []rnHolder) map[string][]rnPlace {
	out := map[string][]rnPlace{}
	if len(targets) == 0 {
		return out
	}
	byKey := map[string]rnHolder{}
	elementsOnly := true
	for _, t := range targets {
		out[t.key] = nil
		byKey[t.key] = t
		elementsOnly = elementsOnly && t.by == byElement
	}
	names := w.reach(byKey)
	mods := slices.SortedFunc(maps.Keys(names), func(a, b *ts.Module) int { return strings.Compare(a.File, b.File) })
	w.readReferences(mods)
	for _, m := range mods {
		add := func(n *sitter.Node, key string) {
			p := w.place(m, n)
			// Inside itself, or in a declaration that is it under another name.
			if p.in != nil && (p.in.key == key || p.in.of == key) {
				w.inItself[key] = w.inItself[key] || byKey[key].by == byElement
				return
			}
			if !slices.ContainsFunc(out[key], func(q rnPlace) bool { return q.mod == m && q.node.StartByte() == n.StartByte() }) {
				out[key] = append(out[key], p)
			}
		}
		for _, n := range w.refs[m] {
			tag := n.Kind() == "jsx_opening_element" || n.Kind() == "jsx_self_closing_element"
			name := n
			if tag {
				name = n.ChildByFieldName("name")
			} else if elementsOnly {
				continue
			}
			if !names[m].mayMean(m, name, tag) || !tag && declaresName(n) {
				continue
			}
			for _, key := range w.keys(m, name, byKey) {
				by := byKey[key].by
				if tag == (by == byElement) && !(by == byValue && namesTag(n)) {
					add(n, key)
				}
			}
		}
	}
	return out
}

// readReferences fills w.refs for mods, in parallel: it's most of the walk's time.
func (w *screenWalk) readReferences(mods []*ts.Module) {
	mods = slices.DeleteFunc(slices.Clone(mods), func(m *ts.Module) bool { return w.refs[m] != nil })
	refs := make([][]*sitter.Node, len(mods))
	var wg sync.WaitGroup
	limit := make(chan struct{}, runtime.NumCPU())
	for i, m := range mods {
		limit <- struct{}{}
		wg.Go(func() {
			defer func() { <-limit }()
			refs[i] = references(m.Tree.RootNode())
		})
	}
	wg.Wait()
	for i, m := range mods {
		w.refs[m] = refs[i]
	}
}

// references are the elements in a node, and the expressions that can stand for something
// declared elsewhere. Imports and types are left out.
func references(in *sitter.Node) []*sitter.Node {
	out := []*sitter.Node{}
	ts.Walk(in, func(n *sitter.Node) bool {
		switch n.Kind() {
		case "import_statement", "export_clause", "namespace_export", "type_annotation", "type_arguments", "type_query", "type_alias_declaration", "interface_declaration":
			return false
		case "jsx_opening_element", "jsx_self_closing_element":
			if n.ChildByFieldName("name") != nil {
				out = append(out, n)
			}
		case "identifier", "shorthand_property_identifier", "member_expression", "call_expression":
			out = append(out, n)
		}
		return true
	})
	return out
}

// rnLocals is what one file calls the targets of a search.
type rnLocals struct {
	w    *screenWalk
	may  map[string]bool            // its imports and top-level names that can mean one
	from map[string]map[string]bool // file → its exports that lead to one
}

// reach loads the files that can refer to one of targets: their own, those that
// import them, and those that import what such a file passes on, however often.
func (w *screenWalk) reach(targets map[string]rnHolder) map[*ts.Module]rnLocals {
	from := map[string]map[string]bool{}
	reached := map[*ts.Module]rnLocals{}
	var next []*ts.Module
	for _, t := range targets {
		if !slices.Contains(next, t.mod) {
			next = append(next, t.mod)
		}
	}
	for len(next) > 0 {
		w.imports.aim(from)
		needles := map[string][]string{} // importer → what it has to mention, one of them
		for _, m := range next {
			added := w.passesOn(m, targets, from)
			for _, f := range w.imports.of[m.File] {
				needles[f] = append(needles[f], added...)
			}
		}
		// The text only saves parsing: a file has to write out the name it uses,
		// or pass the whole module on.
		byNeed := map[string][]string{}
		need := map[string][]string{}
		for f, names := range needles {
			if len(names) == 0 {
				continue
			}
			if slices.Contains(names, "default") {
				names = []string{"import", "from", "require"}
			}
			names = append(names, "*", "require", "import(", "import (")
			slices.Sort(names)
			names = slices.Compact(names)
			id := strings.Join(names, " ")
			need[id] = names
			byNeed[id] = append(byNeed[id], f)
		}
		next = nil
		for id, files := range byNeed {
			next = append(next, w.x.modulesWith(files, need[id])...)
		}
		for _, m := range next {
			reached[m] = rnLocals{}
		}
	}
	w.imports.aim(from)
	for _, t := range targets {
		reached[t.mod] = rnLocals{}
	}
	for m := range reached {
		if names := w.namesIn(m, targets, from); len(names.may) > 0 || names.loads(m, m.Tree.RootNode()) {
			reached[m] = names
		} else {
			delete(reached, m)
		}
	}
	return reached
}

// passesOn adds to from the exports of m that lead to one of targets, itself or
// inside an object, a class or a whole module, and returns those that are new.
func (w *screenWalk) passesOn(m *ts.Module, targets map[string]rnHolder, from map[string]map[string]bool) []string {
	names := w.namesIn(m, targets, from)
	own := false
	for _, t := range targets {
		own = own || t.mod == m
	}
	var added []string
	add := func(export string) {
		if from[m.File] == nil {
			from[m.File] = map[string]bool{}
		}
		if !from[m.File][export] {
			from[m.File][export] = true
			added = append(added, export)
		}
	}
	for export, e := range m.Exports {
		var may bool
		switch {
		case e.From != nil:
			may = names.imports(m, *e.From)
		case e.Node != nil:
			may = names.holds(m, e.Node)
		default:
			may = names.may[e.Local]
		}
		if (may || own) && !from[m.File][export] && w.leadsTo(m, export, may, targets) {
			add(export)
		}
	}
	for _, spec := range m.StarExports {
		for _, f := range w.imports.resolve(m.File, spec) {
			for export := range from[f] {
				if export != "default" { // `export *` leaves it out
					add(export)
				}
			}
		}
	}
	return added
}

// leadsTo reports whether m's export is one of targets, or, when it may hold
// one, something with members.
func (w *screenWalk) leadsTo(m *ts.Module, export string, may bool, targets map[string]rnHolder) bool {
	leads := false
	w.imports.eachReading(m.File, func() {
		v, ok := w.x.exported(m, export, 0)
		leads = leads || ok && (len(w.keysOf(v, targets)) > 0 || may && (v.Node == nil || v.Node.Kind() == "object" || ts.IsClass(v.Node)))
	})
	return leads
}

// namesIn finds what m calls the targets: the names they're declared under,
// its imports of them, and its variables that mention one, as in
// `import Offer from './Promo'; const Blocked = memo(Offer)`.
func (w *screenWalk) namesIn(m *ts.Module, targets map[string]rnHolder, from map[string]map[string]bool) rnLocals {
	names := rnLocals{w: w, may: map[string]bool{}, from: from}
	for _, t := range targets {
		if t.mod == m {
			for _, n := range t.names {
				names.may[n] = true
			}
		}
	}
	for name, ref := range m.Imports {
		if names.imports(m, ref) {
			names.may[name] = true
		}
	}
	for before := -1; before != len(names.may); { // a variable can mention another
		before = len(names.may)
		for name, d := range m.Decls {
			if !names.may[name] && names.holds(m, d) {
				names.may[name] = true
			}
		}
		for name, d := range m.Destructured {
			if !names.may[name] && names.mentions(m, d.From) {
				names.may[name] = true
			}
		}
	}
	return names
}

// imports reports whether ref, in m, brings in one of the targets.
func (r rnLocals) imports(m *ts.Module, ref ts.ImportRef) bool {
	return slices.ContainsFunc(r.w.imports.resolve(m.File, ref.Spec), func(f string) bool {
		return r.from[f][ref.Name] || ref.Name == "*" && len(r.from[f]) > 0
	})
}

// holds reports whether d, a declaration's value, can stand for a target or have
// one as a member. What a function shows, or a class outside its static fields,
// isn't that.
func (r rnLocals) holds(m *ts.Module, d *sitter.Node) bool {
	switch {
	case ts.IsFunction(d):
		return false
	case ts.IsClass(d):
		body := d.ChildByFieldName("body")
		return body != nil && slices.ContainsFunc(ts.Children(body), func(f *sitter.Node) bool {
			value := f.ChildByFieldName("value")
			return f.Kind() == "public_field_definition" && value != nil && r.holds(m, value)
		})
	}
	return r.mentions(m, d)
}

func (r rnLocals) mentions(m *ts.Module, n *sitter.Node) bool {
	text := m.Src[n.StartByte():n.EndByte()]
	for name := range r.may {
		if bytes.Contains(text, []byte(name)) {
			return true
		}
	}
	return r.loads(m, n)
}

// loads reports whether n loads a target's file in place: `lazy(() => import('.'))`.
func (r rnLocals) loads(m *ts.Module, n *sitter.Node) bool {
	text := m.Src[n.StartByte():n.EndByte()]
	if !bytes.Contains(text, []byte("import")) && !bytes.Contains(text, []byte("require")) {
		return false
	}
	return slices.ContainsFunc(rnImport.FindAllSubmatch(text, -1), func(s [][]byte) bool {
		return r.imports(m, ts.ImportRef{Spec: string(s[1]), Name: "*"})
	})
}

// mayMean is a quick check on n, before it's followed. A tag can also be a
// variable of the function around it; a use of one is found where it's set.
func (r rnLocals) mayMean(m *ts.Module, n *sitter.Node, tag bool) bool {
	loaded := func(n *sitter.Node) bool {
		spec := ts.RequireSpec(n, m.Src) + ts.DynamicImportSpec(n, m.Src)
		return spec != "" && r.imports(m, ts.ImportRef{Spec: spec, Name: "*"})
	}
	switch n.Kind() {
	case "member_expression":
		object := n.ChildByFieldName("object")
		if object == nil {
			return false
		}
		switch object.Kind() {
		case "identifier", "member_expression": // Gates.promo
			return r.mayMean(m, object, tag)
		}
		return loaded(object)
	case "call_expression":
		// An import by another syntax is found through the name it declares.
		if p := n.Parent(); p != nil && (p.Kind() == "variable_declarator" || p.Kind() == "member_expression") {
			return false
		}
		return loaded(n)
	}
	name := m.Text(n)
	_, imported := m.Imports[name]
	_, taken := m.Destructured[name]
	return r.may[name] || tag && !imported && !taken && m.Decls[name] == nil
}

// namesTag reports whether n is the name of an element's tag, or part of it.
func namesTag(n *sitter.Node) bool {
	p := n.Parent()
	for p != nil && p.Kind() == "member_expression" {
		p = p.Parent()
	}
	return p != nil && strings.HasPrefix(p.Kind(), "jsx_") && strings.HasSuffix(p.Kind(), "_element")
}

// declaresName reports whether n is the name a declaration gives, or part of an
// export that only passes a name on.
func declaresName(n *sitter.Node) bool {
	p := n.Parent()
	if p == nil {
		return false
	}
	switch p.Kind() {
	case "export_statement":
		return true
	case "variable_declarator", "function_declaration", "function_expression", "class_declaration", "class":
		name := p.ChildByFieldName("name")
		return name != nil && name.Id() == n.Id()
	}
	return false
}

// keys are the targets n, an expression in m, can stand for.
func (w *screenWalk) keys(m *ts.Module, n *sitter.Node, targets map[string]rnHolder) []string {
	var out []string
	w.imports.eachReading(m.File, func() {
		v, ok := w.x.value(m, n, 0)
		if spec := ts.DynamicImportSpec(n, m.Src); spec != "" {
			v = rnValue{Mod: w.x.module(w.x.file(m.File, spec))}
			ok = v.Mod != nil
		}
		if !ok {
			return
		}
		for _, key := range w.keysOf(v, targets) {
			if !slices.Contains(out, key) {
				out = append(out, key)
			}
		}
	})
	return out
}

// keysOf are the targets v is: the declaration itself, and the component it wraps.
func (w *screenWalk) keysOf(v rnValue, targets map[string]rnHolder) []string {
	var out []string
	if v.Node != nil {
		if key := nodeKey(v.Mod, v.Node); targets[key].key != "" {
			out = append(out, key)
		}
	}
	if c, ok := w.x.componentOf(v, 0); ok {
		if key := nodeKey(c.Mod, c.Node); targets[key].key != "" && !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}

// place reads what n, in m, is in: a listed screen, the app's root, or a
// top-level declaration.
func (w *screenWalk) place(m *ts.Module, n *sitter.Node) rnPlace {
	p := rnPlace{mod: m, node: n}
	for a := n.Parent(); a != nil; a = a.Parent() {
		if ts.IsFunction(a) || ts.IsClass(a) {
			key := nodeKey(m, a)
			p.listed = p.listed || w.listed[key]
			p.root = p.root || key == w.root
		}
	}
	if p.in = w.holder(m, n); p.in != nil {
		p.listed = p.listed || w.listed[p.in.key]
	}
	return p
}

// holder is the top-level declaration n is in, or nil.
func (w *screenWalk) holder(m *ts.Module, n *sitter.Node) *rnHolder {
	holds := func(d *sitter.Node) bool {
		return d != nil && d.StartByte() <= n.StartByte() && n.EndByte() <= d.EndByte()
	}
	name, decl := "", (*sitter.Node)(nil)
	for d, node := range m.Decls {
		if holds(node) {
			name, decl = d, node
		}
	}
	if e := m.Exports["default"]; decl == nil && holds(e.Node) {
		decl = e.Node
	}
	if decl == nil {
		return nil
	}
	w.x.platform = rnPlatforms(m.File)[0]
	h := &rnHolder{key: nodeKey(m, ts.Unwrap(decl)), name: name, mod: m, line: int(decl.StartPosition().Row) + 1}
	if c, ok := w.x.component(m, decl, 0); !ok || !elementName(name) {
		h.by = byName
	} else if c.Mod.File == m.File && holds(c.Node) {
		h.key = nodeKey(m, c.Node)
		if name == "" {
			h.name = c.Name
		}
	} else { // beside it, in what wraps it
		h.of = nodeKey(c.Mod, c.Node)
	}
	if h.name != "" {
		h.names = []string{h.name}
	}
	return h
}
