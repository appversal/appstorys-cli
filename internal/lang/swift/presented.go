package swift

import (
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Presented is a view the code navigates to or covers the screen with: a
// NavigationLink's or navigationDestination's destination, a sheet's or a
// fullScreenCover's content, or a tab. Its type isn't checked: it can be one of
// SwiftUI's.
type Presented struct {
	Type  string // simple name
	Outer string // what the code writes before it: Editor for Editor.MainView()
	By    string // the call that presents it, e.g. "sheet"
	Label string // its tab's literal label
	Title string // a literal .navigationTitle set on it here
	File  string
	Line  int
	In    string // the type whose code presents it
	// End is where a modifier on the whole expression goes, -1 when it isn't a
	// call or #if blocks continue it.
	End int
	// From and To are where the expression starts and ends, and Within where
	// what it's wrapped in starts: a call that tracks one of those tracks it.
	From, To Pos
	Within   []Pos
}

// Pos is a line and a column, both from 1, as in extract.CallSite.
type Pos struct{ Line, Col int }

func posOf(p sitter.Point) Pos { return Pos{int(p.Row) + 1, int(p.Column) + 1} }

// Before reports whether p comes before q.
func (p Pos) Before(q Pos) bool { return p.Line < q.Line || p.Line == q.Line && p.Col < q.Col }

// Presentations returns what file presents, in source order. wrappers names the
// app's own views that show what a closure returns, which are looked through.
// Previews are left out.
func Presentations(tree *sitter.Tree, src []byte, file string, wrappers map[string]bool) []Presented {
	p := presenter{src: src, file: file, wrappers: wrappers, seen: map[uint]bool{}, pages: map[uint]bool{}}
	p.walk(tree.RootNode())
	slices.SortStableFunc(p.found, func(a, b foundView) int { return int(a.start) - int(b.start) })
	out := make([]Presented, len(p.found))
	for i, f := range p.found {
		out[i] = f.Presented
	}
	return out
}

type foundView struct {
	Presented
	start uint
}

type presenter struct {
	src      []byte
	file     string
	wrappers map[string]bool
	found    []foundView
	seen     map[uint]bool // start of an expression already found
	pages    map[uint]bool // start of a TabView whose children are pages
}

// shown is what is known of a view from around it.
type shown struct {
	by, label, title string
	within           []Pos
	depth            int // builders followed
}

// seeThrough are SwiftUI's views that show what their closure returns as it is.
var seeThrough = map[string]bool{"Group": true, "ForEach": true, "NavigationStack": true, "NavigationView": true}

func (p *presenter) walk(n *sitter.Node) {
	switch n.Kind() {
	case "macro_invocation":
		if name := findChildKind(n, "simple_identifier"); name != nil && name.Utf8Text(p.src) == "Preview" {
			return
		}
	case "class_declaration":
		for _, c := range namedChildren(n) {
			if c.Kind() == "inheritance_specifier" && lastTypeName(c, p.src) == "PreviewProvider" {
				return
			}
		}
	case "call_expression":
		p.call(n)
	}
	for i := range n.ChildCount() {
		p.walk(n.Child(i))
	}
}

func (p *presenter) call(n *sitter.Node) {
	c := readCall(n, p.src)
	in := shown{by: c.name}
	switch c.name {
	case "NavigationLink":
		switch {
		case c.args["destination"] != nil:
			p.view(c.args["destination"], in)
		case c.closures["destination"] != nil:
			p.view(c.closures["destination"], in)
		case c.args["value"] == nil && c.args["label"] == nil:
			p.view(c.closures[""], in)
		}
	case "navigationDestination", "sheet", "fullScreenCover":
		for _, v := range []*sitter.Node{c.closures[""], c.closures["content"], c.args["content"], c.args["destination"]} {
			p.view(v, in)
		}
	case "tabViewStyle":
		if style := findChildKind(n, "call_suffix"); style != nil && pageStyle.Match(p.src[style.StartByte():style.EndByte()]) {
			if base := chainBase(n, p.src); base != nil {
				p.pages[base.StartByte()] = true
			}
		}
	case "TabView":
		if c.recv == nil && !p.pages[n.StartByte()] {
			p.view(c.closures[""], in)
		}
	}
}

var pageStyle = regexp.MustCompile(`\.page\b|PageTabViewStyle`)

// view adds the views that n, an expression or a closure, shows.
func (p *presenter) view(n *sitter.Node, in shown) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "lambda_literal", "computed_property", "function_body":
		p.view(findChildKind(n, "statements"), in)
	case "statements", "if_statement", "switch_statement", "switch_entry", "control_transfer_statement":
		inside := n.Kind() != "if_statement" && n.Kind() != "switch_statement"
		for _, c := range namedChildren(n) {
			switch k := c.Kind(); {
			case inside, k == "statements", k == "if_statement", k == "switch_entry":
				p.view(c, in)
			}
		}
	case "simple_identifier":
		p.builder(n, n.Utf8Text(p.src), in)
	case "navigation_expression":
		parts, kids := resolveParts(n, p.src), namedChildren(n)
		switch {
		case len(kids) == 2 && kids[0].Kind() == "self_expression":
			if m := resolveParts(kids[1], p.src); len(m) == 1 {
				p.builder(n, m[0], in)
			}
		case len(parts) > 1 && parts[len(parts)-1] == "init" && isTypeName(parts[len(parts)-2]):
			p.add(n, parts[:len(parts)-1], -1, in)
		}
	case "call_expression":
		p.expression(n, in)
	}
}

// expression is view for a call: a view's initializer and its modifiers.
func (p *presenter) expression(n *sitter.Node, in shown) {
	c := readCall(n, p.src)
	at := n
	for c.recv != nil && !isTypeName(c.name) && c.recv.Kind() == "call_expression" {
		switch c.name {
		case "navigationTitle":
			if t, ok := titleOf(c, p.src); ok && in.title == "" {
				in.title = t
			}
		case "tabItem":
			if in.label == "" {
				in.label = p.tabLabel(c.closures[""])
			}
		}
		at = c.recv
		c = readCall(at, p.src)
	}
	outer := in
	outer.within = append(slices.Clone(in.within), posOf(n.StartPosition()))
	switch {
	case !isTypeName(c.name):
		if c.recv == nil || c.recv.Kind() == "self_expression" {
			p.builder(at, c.name, outer)
		}
	case c.recv == nil && c.name == "Tab":
		if t, ok := (LiteralReader{}).StringLiteral(c.first, p.src); ok {
			outer.label = t
		}
		p.view(c.closures[""], outer)
		p.view(c.args["content"], outer)
	case c.recv == nil && c.name == "TabSection":
		p.view(c.closures[""], outer)
		p.view(c.closures["content"], outer)
	case c.recv == nil && c.name == "AnyView":
		p.view(c.first, outer)
	case c.recv == nil && (seeThrough[c.name] || p.wrappers[c.name]):
		p.view(c.closures[""], outer)
		for _, a := range []string{"root", "content"} {
			p.view(c.args[a], outer)
		}
	default:
		end := int(n.EndByte())
		if continued(n, p.src) {
			end = -1
		}
		p.add(n, resolveParts(at.Child(0), p.src), end, in)
	}
}

func (p *presenter) add(n *sitter.Node, parts []string, end int, in shown) {
	if len(parts) == 0 || p.seen[n.StartByte()] {
		return
	}
	p.seen[n.StartByte()] = true
	p.found = append(p.found, foundView{Presented{
		Type: parts[len(parts)-1], Outer: strings.Join(parts[:len(parts)-1], "."),
		By: in.by, Label: in.label, Title: in.title, Within: in.within,
		From: posOf(n.StartPosition()), To: posOf(n.EndPosition()),
		File: p.file, Line: int(n.StartPosition().Row) + 1, In: enclosingType(n, p.src), End: end,
	}, n.StartByte()})
}

// builder follows a property or function of the type n is in, which a closure
// calls for the view it returns.
func (p *presenter) builder(n *sitter.Node, name string, in shown) {
	if in.depth == 3 {
		return
	}
	in.depth++
	for cur := n.Parent(); cur != nil; cur = cur.Parent() {
		if cur.Kind() != "class_body" {
			continue
		}
		for _, d := range namedChildren(cur) {
			switch d.Kind() {
			case "function_declaration":
				if declaredName(d, p.src) == name {
					p.view(findChildKind(d, "function_body"), in)
				}
			case "property_declaration":
				if pat := findChildKind(d, "pattern"); pat != nil && strings.TrimSpace(pat.Utf8Text(p.src)) == name {
					p.view(findChildKind(d, "computed_property"), in)
				}
			}
		}
		return
	}
}

// tabLabel is the literal text of a tabItem closure.
func (p *presenter) tabLabel(closure *sitter.Node) string {
	if closure == nil {
		return ""
	}
	for _, s := range namedChildren(closure) {
		for _, v := range namedChildren(s) {
			if v.Kind() != "call_expression" {
				continue
			}
			if c := readCall(v, p.src); c.recv == nil && (c.name == "Label" || c.name == "Text") {
				t, _ := (LiteralReader{}).StringLiteral(c.first, p.src)
				return t
			}
		}
	}
	return ""
}

// call is a call's parts: x in f(x) is first, y in f(b: y) is args["b"], and a
// trailing closure is closures[""], or its label for one after the first.
type call struct {
	name     string
	recv     *sitter.Node
	first    *sitter.Node
	args     map[string]*sitter.Node
	closures map[string]*sitter.Node
}

func readCall(n *sitter.Node, src []byte) call {
	c := call{args: map[string]*sitter.Node{}, closures: map[string]*sitter.Node{}}
	kids := namedChildren(n)
	if len(kids) == 0 {
		return c
	}
	switch callee := kids[0]; callee.Kind() {
	case "simple_identifier":
		c.name = callee.Utf8Text(src)
	case "navigation_expression":
		if parts := namedChildren(callee); len(parts) == 2 {
			c.recv = parts[0]
			if m := resolveParts(parts[1], src); len(m) == 1 {
				c.name = m[0]
			}
		}
	}
	suffix := findChildKind(n, "call_suffix")
	if suffix == nil {
		return c
	}
	label := ""
	for _, s := range namedChildren(suffix) {
		switch s.Kind() {
		case "value_arguments":
			for i, a := range resolveArgs(s, src) {
				if a.Name != "" {
					c.args[a.Name] = a.Node
				} else if i == 0 {
					c.first = a.Node
				}
			}
		case "simple_identifier":
			label = s.Utf8Text(src)
		case "lambda_literal":
			c.closures[label] = s
		}
	}
	return c
}

// ViewAt is the type a chain of modifiers starting at a position starts from,
// "" when there is none.
func ViewAt(tree *sitter.Tree, src []byte, at Pos) string {
	point := sitter.Point{Row: uint(at.Line - 1), Column: uint(at.Col - 1)}
	for n := tree.RootNode().DescendantForPointRange(point, point); n != nil; n = n.Parent() {
		if posOf(n.StartPosition()) != at {
			return ""
		}
		if n.Kind() == "call_expression" {
			if c := readCall(chainBase(n, src), src); isTypeName(c.name) {
				return c.name
			}
		}
	}
	return ""
}

// chainBase is the call a chain of modifiers starts from.
func chainBase(n *sitter.Node, src []byte) *sitter.Node {
	for {
		c := readCall(n, src)
		if c.recv == nil || c.recv.Kind() != "call_expression" {
			return n
		}
		n = c.recv
	}
}

// continued reports whether #if blocks, or a member the grammar split off, carry
// on the chain of n.
func continued(n *sitter.Node, src []byte) bool {
	next := n.NextNamedSibling()
	for next != nil && strings.HasSuffix(next.Kind(), "comment") {
		next = next.NextNamedSibling()
	}
	if next == nil || n.Parent() != nil && n.Parent().Kind() != "statements" {
		return false
	}
	text := strings.TrimSpace(next.Utf8Text(src))
	return strings.HasPrefix(text, "#") || strings.HasPrefix(text, ".")
}

func isTypeName(s string) bool { return s != "" && s[0] >= 'A' && s[0] <= 'Z' }

// enclosingType is the name of the type n is declared in.
func enclosingType(n *sitter.Node, src []byte) string {
	for cur := n.Parent(); cur != nil; cur = cur.Parent() {
		if cur.Kind() == "class_declaration" {
			return declaredName(cur, src)
		}
	}
	return ""
}

// titleOf is the literal a .navigationTitle call sets, given alone or in a Text.
func titleOf(c call, src []byte) (string, bool) {
	arg := c.first
	if arg != nil && arg.Kind() == "call_expression" {
		text := readCall(arg, src)
		if text.recv != nil || text.name != "Text" || len(text.args) > 0 {
			return "", false
		}
		arg = text.first
	}
	return (LiteralReader{}).StringLiteral(arg, src)
}

// ownTitle is ClassInfo.Title for a view with this body: what it presents is
// left out.
func ownTitle(body *sitter.Node, src []byte) string {
	title, several := "", false
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		skip := false
		if n.Kind() == "call_expression" {
			c := readCall(n, src)
			switch {
			case c.name == "navigationTitle" && c.recv != nil:
				t, ok := titleOf(c, src)
				if !ok || title != "" && title != t {
					several = true
				}
				title = t
			case presentations[c.name]:
				skip = true
			}
		}
		for i := range n.ChildCount() {
			if c := n.Child(i); !skip || c.Kind() != "call_suffix" {
				walk(c)
			}
		}
	}
	walk(body)
	if several {
		return ""
	}
	return title
}

// genericOverView reports whether a type has a parameter constrained to View.
func genericOverView(class *sitter.Node, src []byte) bool {
	if params := findChildKind(class, "type_parameters"); params != nil {
		for _, p := range namedChildren(params) {
			if t := findChildKind(p, "user_type"); t != nil && lastTypeName(t, src) == "View" {
				return true
			}
		}
	}
	where := findChildKind(class, "type_constraints")
	return where != nil && viewConstraint.Match(src[where.StartByte():where.EndByte()])
}

var viewConstraint = regexp.MustCompile(`:\s*(?:SwiftUI\.)?View\b`)
