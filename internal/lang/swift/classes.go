package swift

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// ClassInfo is one class/struct/enum declaration, with just enough
// structure for doctor's checks: which types extend the AppStorys entry
// points (the @main App, a UIViewController subclass) or the SDK's own
// views.
type ClassInfo struct {
	Name       string
	Supertypes []string // simple names only, e.g. "App", "UIViewController"
	File       string
	Line       int
	// ScreenBy says what makes a SwiftUI view a screen rather than a component,
	// "" for a component: its body creates a navigation container
	// (NavigationStack, NavigationView, NavigationSplitView) — a tab or a
	// window's root — or sets its own .navigationTitle, which only a
	// destination the user navigates to does.
	ScreenBy string
	// ScreenByPresented is true when what ScreenBy names is in something the view
	// shows (a sheet's NavigationStack), not in the view itself.
	ScreenByPresented bool
	// Outer is the type a nested type is declared in, "" for a top-level one.
	Outer string
	// Title is the literal .navigationTitle a view gives itself, "" when it has
	// none, a computed one, or several.
	Title string
	// Wrapper is true for a view that shows what its caller gives it: it is
	// generic over a View, and has no title of its own.
	Wrapper bool
	// BodyEnd is where a modifier on all a view's body returns goes, -1 when
	// there is no such place. See LocateViewBodyEnd.
	BodyEnd int
}

// presentations are the calls whose closures show another view.
var presentations = map[string]bool{"sheet": true, "fullScreenCover": true, "popover": true, "navigationDestination": true, "NavigationLink": true, "TabView": true}

// screenBy is ClassInfo.ScreenBy for a View with this body. What the view itself
// does comes before what it presents, for which inside is true.
func screenBy(body *sitter.Node, src []byte) (by string, inside bool) {
	own, presented := "", ""
	var walk func(n *sitter.Node, in string)
	walk = func(n *sitter.Node, in string) {
		if own != "" {
			return
		}
		inner := in
		if n.Kind() == "call_expression" && n.ChildCount() > 0 {
			parts := resolveParts(n.Child(0), src)
			why, line := "", n.StartPosition().Row+1
			if len(parts) > 0 {
				name := parts[len(parts)-1]
				switch {
				case navigationContainer.MatchString(name) && (len(parts) == 1 || len(parts) == 2 && parts[0] == "SwiftUI") && hasClosure(n):
					why = "has " + article(name)
				case name == "navigationTitle":
					if len(parts) > 1 || n.Child(0).Kind() == "navigation_expression" {
						why = "sets .navigationTitle"
						line = n.Child(0).EndPosition().Row + 1
					}
				}
				if presentations[name] {
					inner = name
				}
			}
			if why != "" {
				why = fmt.Sprintf("its body %s (line %d)", why, line)
				if in == "" {
					own = why
				} else if presented == "" {
					presented = why + ", inside ." + in
					if isTypeName(in) {
						presented = why + ", inside a " + in
					}
				}
			}
		}
		for i := range n.ChildCount() {
			c := n.Child(i)
			if c.Kind() == "call_suffix" {
				walk(c, inner)
			} else {
				walk(c, in)
			}
		}
	}
	walk(body, "")
	switch {
	case own != "":
		return own, false
	case presented != "":
		return presented, true
	case body.HasError():
		return unreadScreenBy(body, src), false
	}
	return "", false
}

// navigationContainer matches SwiftUI's containers and an app's own type named
// after the one it wraps (ElementNavigationStack).
var navigationContainer = regexp.MustCompile(`^(?:[A-Z]\w*)?Navigation(?:Stack|View|SplitView)$`)

func article(name string) string {
	if strings.ContainsRune("AEIOU", rune(name[0])) {
		return "an " + name
	}
	return "a " + name
}

// hasClosure reports whether a call is given a trailing closure.
func hasClosure(call *sitter.Node) bool {
	suffix := findChildKind(call, "call_suffix")
	return suffix != nil && findChildKind(suffix, "lambda_literal") != nil
}

var unreadMarker = regexp.MustCompile(`(?:^|[^\w.])(?:SwiftUI\.)?((?:[A-Z]\w*)?Navigation(?:Stack|View|SplitView))\s*(?:\([^(){}]*\)\s*)?\{|\.(navigationTitle)\s*[({]`)

// unreadScreenBy is screenBy for a body with syntax the grammar can't read,
// where calls go missing from the tree: it reads the code's text, with comments
// and strings blanked.
func unreadScreenBy(body *sitter.Node, src []byte) string {
	start, end := int(body.StartByte()), int(body.EndByte())
	text := bytes.Clone(src[start:end])
	for _, m := range commentOrString.FindAllIndex(text, -1) {
		for i := m[0]; i < m[1]; i++ {
			if text[i] != '\n' {
				text[i] = ' '
			}
		}
	}
	m := unreadMarker.FindSubmatchIndex(text)
	if m == nil {
		return ""
	}
	what, at := "sets .navigationTitle", m[4]
	if m[2] >= 0 {
		what, at = "has "+article(string(text[m[2]:m[3]])), m[2]
	}
	return fmt.Sprintf("its body %s (line %d)", what, bytes.Count(src[:start+at], []byte("\n"))+1)
}

var commentOrString = regexp.MustCompile(`(?s)//[^\n]*|/\*.*?\*/|""".*?"""|"(?:\\.|[^"\\\n])*"`)

// Classes walks tree and returns every type declaration. tree-sitter-swift
// parses class, struct, enum and actor declarations all as
// class_declaration, distinguished by an unnamed keyword child, so one
// case covers them all.
func Classes(tree *sitter.Tree, src []byte, file string) []ClassInfo {
	var out []ClassInfo
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if n.Kind() == "class_declaration" {
			if ci, ok := buildClassInfo(n, src, file); ok {
				out = append(out, ci)
			}
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(tree.RootNode())
	return out
}

func buildClassInfo(n *sitter.Node, src []byte, file string) (ClassInfo, bool) {
	name := declaredName(n, src)
	if name == "" {
		return ClassInfo{}, false
	}
	pos := n.StartPosition()
	ci := ClassInfo{Name: name, File: file, Line: int(pos.Row) + 1, Outer: enclosingType(n, src), BodyEnd: -1}

	for _, spec := range namedChildren(n) {
		if spec.Kind() != "inheritance_specifier" {
			continue
		}
		if t := lastTypeName(spec, src); t != "" {
			ci.Supertypes = append(ci.Supertypes, t)
		}
	}
	for _, t := range ci.Supertypes {
		if t != "View" {
			continue
		}
		if body := viewBody(n, src); body != nil {
			ci.ScreenBy, ci.ScreenByPresented = screenBy(body, src)
			ci.Title = ownTitle(body, src)
			if at, ok := viewBodyEnd(body, src); ok {
				ci.BodyEnd = at
			}
		}
		ci.Wrapper = genericOverView(n, src) && (ci.ScreenByPresented || !strings.Contains(ci.ScreenBy, "sets .navigationTitle"))
	}
	return ci, true
}

// lastTypeName returns the trailing type identifier under n, which is the
// supertype's simple name (`: App`, `: UIViewController`, `: Some.Module.Base`).
func lastTypeName(n *sitter.Node, src []byte) string {
	name := ""
	var walk func(*sitter.Node)
	walk = func(c *sitter.Node) {
		switch c.Kind() {
		case "type_identifier", "simple_identifier":
			name = c.Utf8Text(src)
		}
		for i := range c.ChildCount() {
			walk(c.Child(i))
		}
	}
	walk(n)
	return name
}

// viewBody returns the computed_property node of a type's `body` property, or
// nil when it has none.
func viewBody(classNode *sitter.Node, src []byte) *sitter.Node {
	cb := findChildKind(classNode, "class_body")
	if cb == nil {
		return nil
	}
	for _, c := range namedChildren(cb) {
		if c.Kind() != "property_declaration" {
			continue
		}
		pat := findChildKind(c, "pattern")
		if pat == nil || strings.TrimSpace(pat.Utf8Text(src)) != "body" {
			continue
		}
		if cp := findChildKind(c, "computed_property"); cp != nil {
			return cp
		}
	}
	return nil
}
