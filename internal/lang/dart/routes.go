package dart

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
)

// RunAppWidget finds runApp(X) and resolves X to a widget name, whether
// X is a bare identifier or a constructor call (X()).
func RunAppWidget(tree *sitter.Tree, src []byte) (string, bool) {
	for _, call := range Extract(tree, src) {
		if len(call.Parts) != 1 || call.Parts[0] != "runApp" || len(call.Args) == 0 {
			continue
		}
		if arg := call.Args[0].Node; arg != nil && arg.Kind() == "identifier" {
			return arg.Utf8Text(src), true
		}
	}
	return "", false
}

// Route is one place the app shows a screen: a route-table entry
// (MaterialAppRoutes, GoRoutes), a page route built anywhere (PageRoutes), or
// a class marked as a screen (RoutePageClasses).
type Route struct {
	Path string
	// WidgetName is the screen widget. The readers set it to the outermost
	// widget the builder returns; the inventory then picks the first class
	// the project defines along Chain (framework wrappers such as FocusScope
	// or MaterialPage aren't screens). "" if no widget could be read.
	WidgetName string
	Line       int
	// File is the file the route is registered in; the inventory fills it in.
	File string
	// ExprStart and ExprEnd are the byte range of WidgetName's expression,
	// for wrapping it in place. Zero when it can't be wrapped where the route
	// is (a page route pushed from many places): the screen is then wrapped
	// in its own build method instead.
	ExprStart, ExprEnd int
	// Wrapped is the screen name when the route already wraps the screen in
	// AppStorysScreen(name: '...', child: Widget()).
	Wrapped string
	// Chain is every widget along the builder's result, outermost first,
	// following `child:` arguments.
	Chain []WidgetRef
	// Table is true for a route-table entry (GoRoute, MaterialApp routes),
	// whose builder is the one place the screen is shown.
	Table bool
}

// WidgetRef is one widget constructor in a builder's result.
type WidgetRef struct {
	Name       string
	Start, End int
	// Wrapped is the screen name when this is AppStorysScreen(name: ...).
	Wrapped string
}

// Use points r at chain element i: its widget, range and wrapping.
func (r *Route) Use(i int) {
	w := r.Chain[i]
	r.WidgetName, r.ExprStart, r.ExprEnd = w.Name, w.Start, w.End
	if !r.Table {
		r.ExprStart, r.ExprEnd = 0, 0
	}
	r.Wrapped = ""
	for j := i - 1; j >= 0; j-- {
		if r.Chain[j].Name == ScreenWrapper {
			r.Wrapped = r.Chain[j].Wrapped
			break
		}
	}
}

// ScreenWrapper is the widget integrate generates to track a screen and host
// its campaigns from the route that shows it.
const ScreenWrapper = "AppStorysScreen"

// MaterialAppRoutes finds every route registered via
// MaterialApp(routes: { 'path': (context) => Widget(), ... }).
// onGenerateRoute, MaterialPageRoute(builder:) and Navigator.push aren't
// matched — documented gap, not a silent miss: doctor and integrate
// simply won't see routes registered those ways, rather than guessing.
// go_router's GoRoute is matched separately, by GoRoutes.
func MaterialAppRoutes(tree *sitter.Tree, src []byte) []Route {
	var routes []Route
	for _, call := range Extract(tree, src) {
		if len(call.Parts) != 1 || call.Parts[0] != "MaterialApp" {
			continue
		}
		for _, arg := range call.Args {
			if arg.Name == "routes" {
				routes = append(routes, routesFromMapLiteral(arg.Node, src)...)
			}
		}
	}
	return routes
}

func routesFromMapLiteral(n *sitter.Node, src []byte) []Route {
	if n == nil || n.Kind() != "set_or_map_literal" {
		return nil
	}
	lr := LiteralReader{}
	var routes []Route
	for _, item := range namedChildren(n) {
		if item.Kind() != "pair" {
			continue
		}
		keyNode := item.ChildByFieldName("key")
		valNode := item.ChildByFieldName("value")
		if keyNode == nil || valNode == nil {
			continue
		}
		path, ok := lr.StringLiteral(keyNode, src)
		if !ok {
			// A constant key (`static const routeName`, `CraneApp.defaultRoute`)
			// spans an identifier and its selectors: its source text stands in
			// for the path.
			path, ok = mapKeyText(item, src)
		}
		if !ok {
			continue
		}
		route := Route{Path: path, Line: int(item.StartPosition().Row) + 1, Table: true}
		route.readBuilder(valNode, src)
		routes = append(routes, route)
	}
	return routes
}

// GoRoutes finds every `GoRoute(path: '...', builder: (context, state)
// => Widget())` call, from the go_router package. Extract already walks
// the whole tree and matches call/constructor shapes generically, so a
// GoRoute call is found the same way regardless of how deep it's
// nested — including as a sub-route in another GoRoute's own `routes:`
// list, which is how go_router expresses nested navigation. That means
// nested routes are picked up for free, with no special-casing.
//
// A GoRoute whose builder isn't the simple `(context, state) =>
// Widget()` shape (for example ShellRoute, or a builder with a
// conditional body) resolves to an empty WidgetName and is skipped by
// callers the same way an unresolved MaterialApp route builder is.
func GoRoutes(tree *sitter.Tree, src []byte) []Route {
	var routes []Route
	for _, call := range Extract(tree, src) {
		if len(call.Parts) != 1 || call.Parts[0] != "GoRoute" {
			continue
		}
		route := Route{Table: true}
		var hasPath bool
		lr := LiteralReader{}
		for _, arg := range call.Args {
			switch arg.Name {
			case "path":
				if text, ok := lr.StringLiteral(arg.Node, src); ok {
					route.Path = text
					hasPath = true
				} else if arg.Text != "" {
					// A constant (`MobileHomeSettingPage.routeName`): its
					// source text stands in for the path.
					route.Path = arg.Text
					hasPath = true
				}
			case "builder", "pageBuilder":
				if route.WidgetName == "" {
					route.readBuilder(arg.Node, src)
				}
			}
		}
		if !hasPath {
			continue
		}
		if call.Node != nil {
			route.Line = int(call.Node.StartPosition().Row) + 1
		}
		routes = append(routes, route)
	}
	return routes
}

// StackChildrenInsertPoint finds a `Stack(children: [...])` call
// anywhere in tree and returns the byte offset right before its
// children list's closing "]", so callers can append
// `...AppStorys.overlayElements(),`. This only looks for an
// already-present Stack — per the spec, wrapping a screen's body in a
// new Stack when one is absent is "diff only, never auto-apply", and
// generating that transformation isn't attempted at all here rather
// than half-implementing the "diff but refuse apply" distinction: a
// screen with no Stack simply gets no overlay-host suggestion, left to
// doctor's report instead.
func StackChildrenInsertPoint(tree *sitter.Tree, src []byte) (insertAt int, found bool) {
	for _, call := range Extract(tree, src) {
		if len(call.Parts) != 1 || call.Parts[0] != "Stack" {
			continue
		}
		for _, arg := range call.Args {
			if arg.Name == "children" && arg.Node != nil && arg.Node.Kind() == "list_literal" {
				return int(arg.Node.EndByte()) - 1, true
			}
		}
	}
	return 0, false
}

// readBuilder reads the widgets a builder function returns: an arrow body
// (`(context, state) => const MyLogin()`) or a block whose one top-level
// return gives the result (`{ ...; return X(); }`), with or without
// `const`/`new`, through `child:` wrappers.
func (r *Route) readBuilder(n *sitter.Node, src []byte) {
	r.Chain = widgetChain(resultOf(n), src)
	if len(r.Chain) > 0 {
		r.Use(0)
		if r.Chain[0].Name == ScreenWrapper && len(r.Chain) > 1 {
			r.Use(1)
		}
	}
}

// resultOf is the expression a function expression returns, as its named
// nodes: an arrow body's expression, or a block's single top-level return.
func resultOf(fn *sitter.Node) []*sitter.Node {
	if fn == nil || fn.Kind() != "function_expression" {
		return nil
	}
	body := fn.ChildByFieldName("body")
	if body == nil || body.Kind() != "function_expression_body" {
		return nil
	}
	if block := findChildKind(body, "block"); block != nil {
		return singleReturn(block)
	}
	return namedChildren(body)
}

// singleReturn is the expression of a block's only top-level return
// statement, or nil when there are none or several (a loading state and a
// loaded state are different results, not one screen).
func singleReturn(block *sitter.Node) []*sitter.Node {
	var ret *sitter.Node
	for _, st := range namedChildren(block) {
		if st.Kind() == "return_statement" {
			if ret != nil {
				return nil
			}
			ret = st
		}
	}
	if ret == nil {
		return nil
	}
	return namedChildren(ret)
}

// widgetChain reads a widget expression and the widgets nested in it through
// `child:`, outermost first.
func widgetChain(named []*sitter.Node, src []byte) []WidgetRef {
	var out []WidgetRef
	for depth := 0; len(named) > 0 && depth < 8; depth++ {
		name, args := widgetExpr(named, src)
		if name == "" {
			break
		}
		ref := WidgetRef{Name: name, Start: int(named[0].StartByte()), End: int(named[len(named)-1].EndByte())}
		var child []*sitter.Node
		lr := LiteralReader{}
		for _, a := range resolveArgs(args, src) {
			switch a.Name {
			case "name":
				if name == ScreenWrapper {
					if text, ok := lr.StringLiteral(a.Node, src); ok {
						ref.Wrapped = text
					}
				}
			case "child":
				child = argNodes(a.Node)
			}
		}
		out = append(out, ref)
		named = child
	}
	return out
}

// argNodes is an argument value's nodes: its leading node and, for a call,
// the selector that follows it.
func argNodes(n *sitter.Node) []*sitter.Node {
	if n == nil {
		return nil
	}
	nodes := []*sitter.Node{n}
	if next := n.NextNamedSibling(); next != nil && next.Kind() == "selector" {
		nodes = append(nodes, next)
	}
	return nodes
}

// widgetExpr reads a widget expression given as an expression's named
// children: `Widget(...)` (an identifier and a selector) or `const Widget(...)`
// / `new Widget(...)` (one node). It returns the widget's name and its
// arguments node.
func widgetExpr(named []*sitter.Node, src []byte) (string, *sitter.Node) {
	first := named[0]
	switch first.Kind() {
	case "const_object_expression", "new_expression":
		t := findChildKind(first, "type_identifier")
		if t == nil {
			return "", nil
		}
		return t.Utf8Text(src), findChildKind(first, "arguments")
	case "identifier":
		if len(named) != 2 || named[1].Kind() != "selector" {
			return "", nil
		}
		part := firstDescendantKind(named[1], "arguments")
		if part == nil {
			return "", nil
		}
		return first.Utf8Text(src), part
	}
	return "", nil
}

// RouteHelper is a call whose argument is the screen widget (or a function
// returning it): `buildScreenRoute(screen: X())`, `context.push(() => X())`.
type RouteHelper struct {
	Call string // the call's last name part, or its full dotted name
	Arg  extract.Arg
	Pos  *int
	Name string
}

// PageRoutes finds the page routes a file builds: any `...PageRoute(builder:)`
// (MaterialPageRoute, CupertinoPageRoute and the app's own subclasses),
// `PageRouteBuilder(pageBuilder:)`, and calls to the app's route helpers.
// Their screens are pushed from wherever the route is used, so they're
// tracked in the screen's own build method, not here.
func PageRoutes(tree *sitter.Tree, src []byte, helpers []RouteHelper) []Route {
	var routes []Route
	for _, call := range Extract(tree, src) {
		last := call.Parts[len(call.Parts)-1]
		var result []*sitter.Node
		switch {
		case strings.HasSuffix(last, "PageRoute") || last == "PageRouteBuilder":
			for _, a := range call.Args {
				if a.Name == "builder" || a.Name == "pageBuilder" {
					result = resultOf(a.Node)
				}
			}
		default:
			for _, h := range helpers {
				if h.Call != last && h.Call != strings.Join(call.Parts, ".") {
					continue
				}
				n := 0
				for _, a := range call.Args {
					hit := (h.Name != "" && a.Name == h.Name) || (h.Pos != nil && a.Name == "" && n == *h.Pos)
					if a.Name == "" {
						n++
					}
					if !hit {
						continue
					}
					if a.Node != nil && a.Node.Kind() == "function_expression" {
						result = resultOf(a.Node)
					} else {
						result = argNodes(a.Node)
					}
				}
			}
		}
		if chain := widgetChain(result, src); len(chain) > 0 {
			r := Route{Chain: chain, Line: int(call.Node.StartPosition().Row) + 1}
			r.Use(0)
			routes = append(routes, r)
		}
	}
	return routes
}

// AnnotatedClasses returns the classes carrying the annotation (`RoutePage`
// for auto_route's `@RoutePage()`), with their lines.
func AnnotatedClasses(tree *sitter.Tree, src []byte, annotation string) []Route {
	var out []Route
	for _, c := range namedChildren(tree.RootNode()) {
		if c.Kind() != "class_definition" {
			continue
		}
		name := c.ChildByFieldName("name")
		for _, a := range namedChildren(c) {
			if a.Kind() != "annotation" || name == nil {
				continue
			}
			t := strings.TrimPrefix(a.Utf8Text(src), "@")
			if t == annotation || strings.HasPrefix(t, annotation+"(") {
				out = append(out, Route{WidgetName: name.Utf8Text(src), Line: int(c.StartPosition().Row) + 1})
			}
		}
	}
	return out
}

// LocateBuildResult finds the widget className's build method returns: an
// arrow body, or a block's single top-level return. It returns the result's
// byte range, for wrapping the screen in place.
func LocateBuildResult(tree *sitter.Tree, src []byte, className string) (start, end int, ok bool) {
	cls := findClassNode(tree, src, className)
	if cls == nil {
		return 0, 0, false
	}
	body := findChildKind(cls, "class_body")
	if body == nil {
		return 0, 0, false
	}
	members := namedChildren(body)
	for i, m := range members {
		if m.Kind() != "method_signature" || methodSignatureName(m, src) != "build" || i+1 >= len(members) {
			continue
		}
		fb := members[i+1]
		if fb.Kind() != "function_body" {
			return 0, 0, false
		}
		var result []*sitter.Node
		if block := findChildKind(fb, "block"); block != nil {
			result = singleReturn(block)
		} else {
			result = namedChildren(fb)
		}
		if len(result) == 0 {
			return 0, 0, false
		}
		return int(result[0].StartByte()), int(result[len(result)-1].EndByte()), true
	}
	return 0, 0, false
}

// mapKeyText is the source text of a map pair's key when it is an identifier,
// optionally followed by member selectors (`homeRoute`, `CraneApp.defaultRoute`).
func mapKeyText(pair *sitter.Node, src []byte) (string, bool) {
	var first, last *sitter.Node
	for i := range pair.NamedChildCount() {
		if pair.FieldNameForNamedChild(uint32(i)) != "key" {
			continue
		}
		c := pair.NamedChild(i)
		if first == nil {
			if c.Kind() != "identifier" {
				return "", false
			}
			first = c
		} else if c.Kind() != "selector" {
			return "", false
		}
		last = c
	}
	if first == nil {
		return "", false
	}
	return string(src[first.StartByte():last.EndByte()]), true
}
