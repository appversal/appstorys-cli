package ts

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Route is one screen registration as a file declares it: a name and the
// expression for the component it shows. Neither is resolved here; both can be
// a reference into another file.
type Route struct {
	Name      string       // the name, when written as plain text
	NameNode  *sitter.Node // the name's expression otherwise (`Routes.HOME`); nil with an empty Name when none is given
	Component *sitter.Node
	Line      int
	Via       string // the form that declared it, e.g. "Stack.Screen"
	// Loader is true when Component refers to a function that returns the
	// component (`getComponent={loadHome}`), not to the component itself.
	Loader bool
	// Spread is true when Component is an object holding more entries
	// (`screens: { ...orderScreens }`); the route has no name of its own.
	Spread bool
	// Guess is true when only the shape suggests a registration: it's one if
	// Component turns out to be a component.
	Guess bool
}

// RouteHelper is one of the app's own calls or JSX elements that registers a
// screen. Name and Component point at its arguments: a position, a JSX
// attribute, or a property of an object argument.
type RouteHelper struct {
	Call      string
	Name      ArgPointer
	Component ArgPointer
}

// ArgPointer is an argument by position, by name, or both (a property of the
// object at that position).
type ArgPointer struct {
	Pos  *int
	Name string
}

// RouteTable is an object that maps screen names to components, or to objects
// holding the component under ComponentKey.
type RouteTable struct {
	Object       string
	ComponentKey string
}

// Routes finds every screen registration in m:
//
//   - <X.Screen name component|getComponent> and its render-prop child form;
//   - React Navigation's static API: createXNavigator({ screens, groups });
//   - createXNavigator({ Home: HomeScreen }), as in React Navigation 4 and in
//     apps' own factories;
//   - an object whose every value is { screen: X }, as apps' own routers take;
//   - react-native-navigation: Navigation.registerComponent(name, () => X) and
//     the `case` branches of Navigation.setLazyComponentRegistrator;
//   - the app's own helpers and route tables, from its config.
func Routes(m *Module, helpers []RouteHelper, tables []RouteTable) []Route {
	var out []Route
	Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		switch n.Kind() {
		case "jsx_opening_element", "jsx_self_closing_element":
			name := JSXName(n, m.Src)
			if strings.HasSuffix(name, ".Screen") {
				if r, ok := jsxRoute(m, n, name); ok {
					out = append(out, r)
				}
			}
			for _, h := range helpers {
				if h.Call != name {
					continue
				}
				if c := jsxAttr(n, m.Src, h.Component.Name); c != nil {
					out = append(out, m.route(jsxAttr(n, m.Src, h.Name.Name), c, n, name))
				}
			}
		case "call_expression":
			out = append(out, callRoutes(m, n, helpers)...)
		case "object":
			out = append(out, screenMap(m, n)...)
		}
		return true
	})
	for _, t := range tables {
		obj := Unwrap(m.Decls[t.Object])
		for _, e := range ObjectEntries(obj, m.Src) {
			if e.Key == "" && e.KeyNode == nil {
				continue
			}
			comp := e.Value
			if t.ComponentKey != "" {
				c, ok := Property(Unwrap(e.Value), m.Src, t.ComponentKey)
				if !ok {
					continue
				}
				comp = c
			}
			out = append(out, Route{Name: e.Key, NameNode: e.KeyNode, Component: comp, Line: line(e.Value), Via: t.Object})
		}
	}
	return out
}

func line(n *sitter.Node) int { return int(n.StartPosition().Row) + 1 }

// route builds a Route at site, reading name when it's a plain string.
func (m *Module) route(name, component, site *sitter.Node, via string) Route {
	r := Route{Component: component, Line: line(site), Via: via}
	if name = Unwrap(name); name != nil {
		if text, ok := (LiteralReader{}).StringLiteral(name, m.Src); ok {
			r.Name = text
		} else {
			r.NameNode = name
		}
	}
	return r
}

func jsxRoute(m *Module, n *sitter.Node, via string) (Route, bool) {
	comp := jsxAttr(n, m.Src, "component")
	loader := false
	if comp == nil {
		// getComponent={() => HomeScreen}
		if g := Unwrap(jsxAttr(n, m.Src, "getComponent")); g != nil {
			comp, loader = LazyValue(g, m.Src), !IsFunction(g)
		}
	}
	if comp == nil && n.Kind() == "jsx_opening_element" {
		// <X.Screen name="Home">{props => <Home {...props} />}</X.Screen>
		for _, c := range children(n.Parent()) {
			if c.Kind() == "jsx_expression" {
				if f := Unwrap(c); IsFunction(f) {
					comp = f
				}
			}
		}
	}
	if comp == nil {
		return Route{}, false // expo-router's <Stack.Screen name options>, or children the CLI can't read
	}
	r := m.route(jsxAttr(n, m.Src, "name"), comp, n, via)
	r.Loader = loader
	return r, true
}

// jsxAttr is the value of a JSX attribute, or nil.
func jsxAttr(n *sitter.Node, src []byte, name string) *sitter.Node {
	if name == "" {
		return nil
	}
	for _, a := range namedChildren(n) {
		if a.Kind() != "jsx_attribute" {
			continue
		}
		if c := children(a); len(c) == 2 && c[0].Utf8Text(src) == name {
			return c[1]
		}
	}
	return nil
}

// LazyValue is what a thunk returns: X for `() => X` and `() => { return X }`,
// or, for one that caches it (`() => { X = X || require('./x').default; return
// X; }`), what it stores. Anything else is returned as it is.
func LazyValue(n *sitter.Node, src []byte) *sitter.Node {
	n = Unwrap(n)
	if n == nil || !IsFunction(n) {
		return n
	}
	r := ReturnedExprs(n, src)
	if len(r) == 0 {
		return n
	}
	v := Unwrap(r[len(r)-1])
	if v == nil || IsJSX(v) {
		return n // the function is itself a component
	}
	if v.Kind() != "identifier" {
		return v
	}
	var stored *sitter.Node
	Walk(n, func(a *sitter.Node) bool {
		if a.Kind() == "assignment_expression" || a.Kind() == "augmented_assignment_expression" {
			if left := a.ChildByFieldName("left"); left != nil && left.Utf8Text(src) == v.Utf8Text(src) {
				stored = Unwrap(a.ChildByFieldName("right"))
			}
		}
		return stored == nil
	})
	if stored != nil {
		return stored
	}
	return v
}

func callRoutes(m *Module, n *sitter.Node, helpers []RouteHelper) []Route {
	f := n.ChildByFieldName("function")
	if f == nil {
		return nil
	}
	name := strings.Join(resolveParts(f, m.Src), ".")
	args := CallArgs(n)
	var out []Route
	switch {
	case isNavigatorFactory(name) && len(args) > 0:
		out = staticScreens(m, Unwrap(args[0]), name)
	case (name == "Navigation.registerComponent" || name == "Navigation.registerComponentWithRedux") && len(args) >= 2:
		out = append(out, m.route(args[0], LazyValue(args[1], m.Src), n, name))
	case name == "Navigation.setLazyComponentRegistrator" && len(args) == 1:
		Walk(args[0], func(c *sitter.Node) bool {
			if c.Kind() != "switch_case" {
				return true
			}
			var comp *sitter.Node
			Walk(c, func(a *sitter.Node) bool {
				if a.Kind() == "assignment_expression" && comp == nil {
					if right := a.ChildByFieldName("right"); right != nil && strings.Contains(m.Text(right), "require(") {
						comp = right
					}
				}
				return comp == nil
			})
			if comp != nil {
				out = append(out, m.route(c.ChildByFieldName("value"), comp, c, name))
			}
			return true
		})
	}
	for _, h := range helpers {
		if h.Call != name {
			continue
		}
		// An array argument registers one screen per item.
		items := [][]*sitter.Node{args}
		if len(args) > 0 {
			if a := Unwrap(args[0]); a.Kind() == "array" {
				items = nil
				for _, it := range children(a) {
					items = append(items, []*sitter.Node{it})
				}
			}
		}
		for _, it := range items {
			if c := h.Component.find(it, m.Src); c != nil {
				out = append(out, m.route(h.Name.find(it, m.Src), LazyValue(c, m.Src), it[0], name))
			}
		}
	}
	return out
}

func (p ArgPointer) find(args []*sitter.Node, src []byte) *sitter.Node {
	pos := 0
	if p.Pos != nil {
		pos = *p.Pos
	} else if p.Name == "" {
		return nil
	}
	if p.Pos == nil {
		// A property of whichever argument is an object.
		for _, a := range args {
			if v, ok := Property(Unwrap(a), src, p.Name); ok {
				return v
			}
		}
		return nil
	}
	if pos >= len(args) {
		return nil
	}
	if p.Name == "" {
		return args[pos]
	}
	v, _ := Property(Unwrap(args[pos]), src, p.Name)
	return v
}

// staticScreens reads createXNavigator's config: its screens and those of its
// groups, or a bare map of screens (React Navigation 4).
func staticScreens(m *Module, config *sitter.Node, via string) []Route {
	var out []Route
	screens, hasScreens := Property(config, m.Src, "screens")
	if hasScreens {
		if s := Unwrap(screens); s.Kind() == "object" {
			out = EntryRoutes(m, s, via)
		} else {
			out = append(out, Route{Component: s, Line: line(s), Via: via, Spread: true})
		}
	}
	groups, hasGroups := Property(config, m.Src, "groups")
	if hasGroups {
		for _, g := range ObjectEntries(Unwrap(groups), m.Src) {
			group := Unwrap(g.Value)
			if _, ok := Property(group, m.Src, "screens"); ok {
				out = append(out, staticScreens(m, group, via)...)
			}
		}
	}
	if hasScreens || hasGroups {
		return out
	}
	out = EntryRoutes(m, config, via)
	for i := range out {
		if v := LazyValue(out[i].Component, m.Src); LoadsModule(v, m.Src) {
			out[i].Component = v // `Home: () => require('./home').default`
		} else {
			out[i].Guess = true
		}
	}
	return out
}

// LoadsModule reports whether n holds a require or import() of a module.
func LoadsModule(n *sitter.Node, src []byte) bool {
	found := false
	Walk(n, func(c *sitter.Node) bool {
		found = found || requireSpec(c, src) != "" || moduleCallSpec(c, src, "import") != ""
		return !found
	})
	return found
}

// EntryRoutes reads an object that maps names to screens. A value is a
// component, or an object (bare, or passed to createXScreen) holding it.
func EntryRoutes(m *Module, screens *sitter.Node, via string) []Route {
	var out []Route
	for _, e := range ObjectEntries(screens, m.Src) {
		v := Unwrap(e.Value)
		if e.Key == "" && e.KeyNode == nil {
			out = append(out, Route{Component: v, Line: line(e.Value), Via: via, Spread: true})
			continue
		}
		if v.Kind() == "call_expression" && isScreenFactory(v, m.Src) {
			if args := CallArgs(v); len(args) == 1 {
				v = Unwrap(args[0])
			}
		}
		if v.Kind() == "object" {
			if v = ScreenOf(v, m.Src); v == nil {
				continue
			}
		}
		out = append(out, Route{Name: e.Key, NameNode: e.KeyNode, Component: v, Line: line(e.Value), Via: via})
	}
	return out
}

// ScreenOf is the component a screen's config object holds under `screen` or,
// as a function, `getScreen`; nil when it has neither.
func ScreenOf(obj *sitter.Node, src []byte) *sitter.Node {
	if s, ok := Property(obj, src, "screen"); ok {
		return s
	}
	if s, ok := Property(obj, src, "getScreen"); ok {
		return LazyValue(s, src)
	}
	return nil
}

// ViaScreenMap marks routes read from an object that only looks like a map of
// screens.
const ViaScreenMap = "screen map"

// screenMap reads `{ Notes: { screen: NotesScreen }, ... }`: at least two
// entries, each holding an expression that can be a component.
func screenMap(m *Module, obj *sitter.Node) []Route {
	entries := ObjectEntries(obj, m.Src)
	if len(entries) < 2 {
		return nil
	}
	for _, e := range entries {
		v := Unwrap(e.Value)
		if v.Kind() != "object" {
			return nil
		}
		s, ok := Property(v, m.Src, "screen")
		if !ok {
			return nil
		}
		switch Unwrap(s).Kind() {
		case "identifier", "shorthand_property_identifier", "member_expression", "call_expression", "arrow_function", "function_expression":
		default:
			return nil
		}
	}
	out := EntryRoutes(m, obj, ViaScreenMap)
	for i := range out {
		out[i].Guess = true
	}
	return out
}

func isScreenFactory(call *sitter.Node, src []byte) bool {
	f := call.ChildByFieldName("function")
	if f == nil {
		return false
	}
	name := f.Utf8Text(src)
	return strings.HasPrefix(name, "create") && strings.HasSuffix(name, "Screen")
}

func isNavigatorFactory(name string) bool {
	return strings.HasPrefix(name, "create") && strings.HasSuffix(name, "Navigator")
}

// IsNavigatorValue reports whether n builds a navigator: createXNavigator(...),
// with or without a chained `.with(...)` or `.Navigator`.
func IsNavigatorValue(n *sitter.Node, src []byte) bool {
	for n != nil {
		switch n.Kind() {
		case "call_expression":
			f := n.ChildByFieldName("function")
			if f == nil {
				return false
			}
			if f.Kind() == "identifier" {
				return isNavigatorFactory(f.Utf8Text(src)) || f.Utf8Text(src) == "createStaticNavigation"
			}
			n = f
		case "member_expression":
			n = n.ChildByFieldName("object")
		default:
			return false
		}
	}
	return false
}

// Registration is one place an app hands React Native its root component.
type Registration struct {
	Name      string // the registered app name when it's plain text
	Component *sitter.Node
	Line      int
}

// Registrations finds AppRegistry.registerComponent(name, () => X) and Expo's
// registerRootComponent(X).
func Registrations(m *Module) []Registration {
	var out []Registration
	Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		if n.Kind() != "call_expression" {
			return true
		}
		f, args := n.ChildByFieldName("function"), CallArgs(n)
		if f == nil {
			return true
		}
		switch parts := strings.Join(resolveParts(f, m.Src), "."); {
		case parts == "registerRootComponent" && len(args) >= 1:
			out = append(out, Registration{Component: args[0], Line: line(n)})
		case parts == "AppRegistry.registerComponent" && len(args) >= 2:
			r := Registration{Component: LazyValue(args[1], m.Src), Line: line(n)}
			r.Name, _ = LiteralReader{}.StringLiteral(args[0], m.Src)
			out = append(out, r)
		}
		return true
	})
	return out
}

// LaunchedListener is the callback of react-native-navigation's
// Navigation.events().registerAppLaunchedListener, the entry point of an app
// that has no root component.
func LaunchedListener(m *Module) *sitter.Node {
	var found *sitter.Node
	Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		if n.Kind() == "call_expression" {
			f, args := n.ChildByFieldName("function"), CallArgs(n)
			if f != nil && len(args) == 1 && strings.HasSuffix(m.Text(f), ".registerAppLaunchedListener") {
				found = Unwrap(args[0])
			}
		}
		return found == nil
	})
	return found
}

// ModuleRefs are the modules m loads, by import, require or import().
func ModuleRefs(m *Module) []string {
	var out []string
	Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		switch n.Kind() {
		case "import_statement", "export_statement":
			if s := n.ChildByFieldName("source"); s != nil {
				out = append(out, stringText(s, m.Src))
			}
		case "call_expression":
			if s := requireSpec(n, m.Src); s != "" {
				out = append(out, s)
			} else if s := moduleCallSpec(n, m.Src, "import"); s != "" {
				out = append(out, s)
			}
		}
		return true
	})
	return out
}

// RequireSpec and DynamicImportSpec are the module `require('x')` and
// `import('x')` load, or "".
func RequireSpec(n *sitter.Node, src []byte) string       { return requireSpec(n, src) }
func DynamicImportSpec(n *sitter.Node, src []byte) string { return moduleCallSpec(n, src, "import") }

// RequireContextDir is the directory of a `require.context('./app')` call in m,
// how an app starts Expo Router itself (`<ExpoRoot context={ctx} />`), or "".
func RequireContextDir(m *Module) string {
	dir := ""
	Walk(m.Tree.RootNode(), func(n *sitter.Node) bool {
		if s := moduleCallSpec(n, m.Src, "require.context"); s != "" && dir == "" {
			dir = s
		}
		return dir == ""
	})
	return dir
}
