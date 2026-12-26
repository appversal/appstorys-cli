package ts

import (
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// RenderFunc is the function whose return values are what component shows: the
// component itself, or a class component's render method. nil when there's none.
func RenderFunc(component *sitter.Node, src []byte) *sitter.Node {
	if IsFunction(component) {
		return component
	}
	if IsClass(component) {
		if r := ClassMember(component, src, "render"); r != nil && IsFunction(r) {
			return r
		}
	}
	return nil
}

// ReturnedExprs are the expressions fn returns itself, not those of functions
// nested in it: an arrow function's expression body, or each `return x` at any
// depth of its blocks. A bare `return`, and `return null` / `undefined` /
// `false`, show nothing and are left out.
func ReturnedExprs(fn *sitter.Node, src []byte) []*sitter.Node {
	body := fn.ChildByFieldName("body")
	if body == nil {
		return nil
	}
	var out []*sitter.Node
	add := func(n *sitter.Node) {
		if v := Unwrap(n); v != nil {
			switch v.Utf8Text(src) {
			case "null", "undefined", "false":
				return
			}
			out = append(out, n)
		}
	}
	if body.Kind() != "statement_block" {
		add(body)
		return out
	}
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if IsFunction(n) || IsClass(n) {
			return
		}
		if n.Kind() == "return_statement" {
			if c := children(n); len(c) == 1 {
				add(c[0])
			}
			return
		}
		for _, c := range namedChildren(n) {
			walk(c)
		}
	}
	walk(body)
	return out
}

// IsJSX reports whether n is a JSX element or fragment.
func IsJSX(n *sitter.Node) bool {
	return n.Kind() == "jsx_element" || n.Kind() == "jsx_self_closing_element" || n.Kind() == "jsx_fragment"
}

// JSXName is the dotted name of a JSX element, "" for a fragment.
func JSXName(n *sitter.Node, src []byte) string {
	if n.Kind() == "jsx_element" {
		n = n.ChildByFieldName("open_tag")
		if n == nil {
			return ""
		}
	}
	if name := n.ChildByFieldName("name"); name != nil {
		return name.Utf8Text(src)
	}
	return ""
}

// ShowsJSX reports whether fn returns JSX, which tells a component from a
// function that happens to be passed where one could be.
func ShowsJSX(fn *sitter.Node, src []byte) bool {
	for _, e := range ReturnedExprs(fn, src) {
		found := false
		Walk(Unwrap(e), func(n *sitter.Node) bool {
			found = found || IsJSX(n)
			return !found
		})
		if found {
			return true
		}
	}
	return false
}

// RendersNavigator reports whether n renders a navigator itself:
// `<Stack.Navigator>`, or `<Navigator>` from a static navigator's `.with()`.
func RendersNavigator(n *sitter.Node, src []byte) bool {
	found := false
	Walk(n, func(c *sitter.Node) bool {
		if c.Kind() == "jsx_opening_element" || c.Kind() == "jsx_self_closing_element" {
			name := JSXName(c, src)
			if name == "Navigator" || strings.HasSuffix(name, ".Navigator") {
				found = true
			}
		}
		return !found
	})
	return found
}

// contentElement matches elements that show something to read or fill in, by the
// names React Native and the common UI kits give them.
var contentElement = regexp.MustCompile(`^(Animated\.)?(Image|FlatList|SectionList|FlashList|ScrollView|Button|Switch|\w*(Text|Input|Header|Title|Search[Bb]ar))$`)

// ShowsBesideNavigator reports whether what fn's component returns holds
// content next to a navigator: `<View><Input /><Tab.Navigator>...</View>`. What
// is around the navigator, in its props or in other returns doesn't count.
func ShowsBesideNavigator(component *sitter.Node, src []byte) bool {
	fn := RenderFunc(component, src)
	if fn == nil {
		return false
	}
	var beside func(n *sitter.Node) bool
	beside = func(n *sitter.Node) bool { // n holds the navigator
		if name := jsxName(n, src); name == "Navigator" || strings.HasSuffix(name, ".Navigator") {
			return false
		}
		for _, c := range elementChildren(n) {
			if RendersNavigator(c, src) {
				if beside(c) {
					return true
				}
			} else if showsContent(c, src) {
				return true
			}
		}
		return false
	}
	for _, r := range ReturnedExprs(fn, src) {
		if v := Unwrap(r); RendersNavigator(v, src) && beside(v) {
			return true
		}
	}
	return false
}

func jsxName(n *sitter.Node, src []byte) string {
	if !IsJSX(n) {
		return ""
	}
	return JSXName(n, src)
}

// elementChildren are n's children, without a JSX element's tags and props.
func elementChildren(n *sitter.Node) []*sitter.Node {
	var out []*sitter.Node
	for _, c := range children(n) {
		switch c.Kind() {
		case "jsx_opening_element", "jsx_closing_element", "jsx_attribute":
		default:
			out = append(out, c)
		}
	}
	return out
}

func showsContent(n *sitter.Node, src []byte) bool {
	if n.Kind() == "jsx_text" {
		return strings.TrimSpace(n.Utf8Text(src)) != ""
	}
	if contentElement.MatchString(jsxName(n, src)) {
		return true
	}
	if n.Kind() == "jsx_self_closing_element" {
		return false
	}
	return slices.ContainsFunc(elementChildren(n), func(c *sitter.Node) bool { return showsContent(c, src) })
}

// Walk visits n and its descendants, not descending where visit returns false.
func Walk(n *sitter.Node, visit func(*sitter.Node) bool) {
	if n == nil || !visit(n) {
		return
	}
	for i := range n.ChildCount() {
		Walk(n.Child(i), visit)
	}
}

// Insertion is text to add at a byte offset.
type Insertion struct {
	At   int
	Text string
}

// WrapReturns puts every value fn returns inside open and close tags. All of a
// component's returns are wrapped, not only the last: React keeps one element of
// the same type in the same place mounted across them, so switching from a
// loading state to the content is still one screen.
//
// Returned JSX is wrapped as it is. Any other expression (`ready ? <A/> : <B/>`,
// `renderList()`) goes in braces.
func WrapReturns(fn *sitter.Node, src []byte, open, closing string) []Insertion {
	var out []Insertion
	for _, ret := range ReturnedExprs(fn, src) {
		inner := ret
		for inner.Kind() == "parenthesized_expression" {
			c := children(inner)
			if len(c) != 1 {
				break
			}
			inner = c[0]
		}
		indent := lineIndent(src, int(inner.StartByte()))
		o, c := open, closing
		if !IsJSX(inner) {
			o, c = o+"{", "}"+c
			out = append(out, Insertion{int(inner.StartByte()), o}, Insertion{int(inner.EndByte()), c})
			continue
		}
		if inner.StartPosition().Row == inner.EndPosition().Row {
			out = append(out, Insertion{int(inner.StartByte()), o}, Insertion{int(inner.EndByte()), c})
			continue
		}
		if inner.Id() == ret.Id() {
			// `return <View>` over several lines, with no parentheses: the tag
			// has to stay on the return's own line.
			out = append(out, Insertion{int(inner.StartByte()), "(\n" + indent + o + "\n" + indent}, Insertion{int(inner.EndByte()), "\n" + indent + c + "\n" + indent + ")"})
			continue
		}
		out = append(out, Insertion{int(inner.StartByte()), o + "\n" + indent}, Insertion{int(inner.EndByte()), "\n" + indent + c})
	}
	return out
}

func lineIndent(src []byte, at int) string {
	start := at
	for start > 0 && src[start-1] != '\n' {
		start--
	}
	end := start
	for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
		end++
	}
	return string(src[start:end])
}

// InitPlan is where and how the SDK init call goes into a component.
type InitPlan struct {
	Edits []Insertion
	// NewEffect is true when a useEffect was added, so the file needs one in scope.
	NewEffect bool
	Where     string // for the reason shown to the developer
}

// PlanComponentInit places call (`AppStorys.initialize(...);`) so it runs once
// when component mounts: in its first mount-only useEffect, else in a new one
// at the top of the component; in a class, in componentDidMount. useEffect is
// how the file refers to the hook. ok is false when component has no body the
// call can go in.
func PlanComponentInit(component *sitter.Node, src []byte, call, useEffect string) (InitPlan, bool) {
	if IsClass(component) {
		return planClassInit(component, src, call)
	}
	if !IsFunction(component) {
		return InitPlan{}, false
	}
	body := component.ChildByFieldName("body")
	if body == nil {
		return InitPlan{}, false
	}
	if body.Kind() != "statement_block" {
		// () => <App/>: give it a body.
		indent := lineIndent(src, int(component.StartByte()))
		in := indent + indentUnit(src)
		return InitPlan{
			Edits: []Insertion{
				{int(body.StartByte()), "{\n" + effect(useEffect, call, in, indentUnit(src)) + "\n" + in + "return "},
				{int(body.EndByte()), ";\n" + indent + "}"},
			},
			NewEffect: true, Where: "a new mount-only useEffect",
		}, true
	}
	for _, stmt := range namedChildren(body) {
		if block, ok := mountOnlyUseEffectBody(stmt, src); ok {
			return InitPlan{Edits: []Insertion{atBlockStart(block, src, call)}, Where: "its mount-only useEffect"}, true
		}
	}
	in := firstStatementIndent(body, src)
	return InitPlan{
		Edits:     []Insertion{{int(body.StartByte()) + 1, "\n" + effect(useEffect, call, in, indentUnit(src))}},
		NewEffect: true, Where: "a new mount-only useEffect",
	}, true
}

func effect(useEffect, call, indent, unit string) string {
	return indent + useEffect + "(() => {\n" + indent + unit + call + "\n" + indent + "}, []);\n"
}

func planClassInit(class *sitter.Node, src []byte, call string) (InitPlan, bool) {
	if m := ClassMember(class, src, "componentDidMount"); m != nil && IsFunction(m) {
		if b := m.ChildByFieldName("body"); b != nil && b.Kind() == "statement_block" {
			return InitPlan{Edits: []Insertion{atBlockStart(b, src, call)}, Where: "its componentDidMount"}, true
		}
		return InitPlan{}, false
	}
	body := class.ChildByFieldName("body")
	if body == nil {
		return InitPlan{}, false
	}
	for _, c := range namedChildren(body) {
		name := c.ChildByFieldName("name")
		if c.Kind() != "method_definition" || name == nil || name.Utf8Text(src) != "render" {
			continue
		}
		in := lineIndent(src, int(c.StartByte()))
		return InitPlan{
			Edits: []Insertion{{int(c.StartByte()), "componentDidMount() {\n" + in + indentUnit(src) + call + "\n" + in + "}\n\n" + in}},
			Where: "a new componentDidMount",
		}, true
	}
	return InitPlan{}, false
}

// PlanFunctionInit places call first in a plain function's body, for an entry
// that isn't a component (a listener callback, a `start()` function).
func PlanFunctionInit(fn *sitter.Node, src []byte, call string) (InitPlan, bool) {
	body := fn.ChildByFieldName("body")
	if body == nil || body.Kind() != "statement_block" {
		return InitPlan{}, false
	}
	return InitPlan{Edits: []Insertion{atBlockStart(body, src, call)}, Where: "the start of the function"}, true
}

// PlanInitAfter places call after the innermost statement in n that contains
// text. ok is false when no statement does.
func PlanInitAfter(n *sitter.Node, src []byte, call, text string) (InitPlan, bool) {
	var best *sitter.Node
	Walk(n, func(c *sitter.Node) bool {
		if !strings.Contains(c.Utf8Text(src), text) {
			return false
		}
		if p := c.Parent(); p != nil && p.Kind() == "statement_block" && c.IsNamed() {
			best = c
		}
		return true
	})
	if best == nil {
		return InitPlan{}, false
	}
	return InitPlan{
		Edits: []Insertion{{int(best.EndByte()), "\n" + lineIndent(src, int(best.StartByte())) + call}},
		Where: "after `" + text + "`",
	}, true
}

func atBlockStart(block *sitter.Node, src []byte, call string) Insertion {
	return Insertion{int(block.StartByte()) + 1, "\n" + firstStatementIndent(block, src) + call}
}

func firstStatementIndent(block *sitter.Node, src []byte) string {
	for _, c := range namedChildren(block) {
		if c.StartPosition().Row > block.StartPosition().Row {
			return lineIndent(src, int(c.StartByte()))
		}
	}
	return lineIndent(src, int(block.StartByte())) + indentUnit(src)
}

// indentUnit is one level of the file's indentation: that of its first indented line.
func indentUnit(src []byte) string {
	for line := range strings.SplitSeq(string(src), "\n") {
		t := strings.TrimLeft(line, " \t")
		if t == "" || len(t) == len(line) || strings.HasPrefix(t, "*") {
			continue
		}
		if u := line[:len(line)-len(t)]; u[0] == '\t' {
			return "\t"
		} else if len(u) == 2 || len(u) == 4 {
			return u
		}
		break
	}
	return "  "
}

// mountOnlyUseEffectBody recognizes `useEffect(() => { ... }, [])`, also as
// `React.useEffect`, and returns its callback's block.
func mountOnlyUseEffectBody(stmt *sitter.Node, src []byte) (*sitter.Node, bool) {
	if stmt.Kind() != "expression_statement" {
		return nil, false
	}
	c := children(stmt)
	if len(c) != 1 || c[0].Kind() != "call_expression" {
		return nil, false
	}
	fn := c[0].ChildByFieldName("function")
	if fn == nil {
		return nil, false
	}
	if t := fn.Utf8Text(src); t != "useEffect" && t != "React.useEffect" {
		return nil, false
	}
	args := CallArgs(c[0])
	if len(args) < 2 || args[1].Kind() != "array" || len(children(args[1])) != 0 {
		return nil, false // no array, or dependencies: not mount-only
	}
	if args[0].Kind() != "arrow_function" && args[0].Kind() != "function_expression" {
		return nil, false
	}
	body := args[0].ChildByFieldName("body")
	if body == nil || body.Kind() != "statement_block" {
		return nil, false
	}
	return body, true
}

// NamedImport plans the edit that makes name, exported by pkg, available in m
// under its own name. present is true when it already is.
func (m *Module) NamedImport(pkg, name string) (ins Insertion, present bool) {
	for local, ref := range m.Imports {
		if ref.Spec == pkg && ref.Name == name && !ref.Type && local == name {
			return Insertion{}, true
		}
	}
	var last *sitter.Node
	quote, semi := "'", ";"
	for _, n := range namedChildren(m.Tree.RootNode()) {
		if n.Kind() != "import_statement" {
			continue
		}
		last = n
		src := n.ChildByFieldName("source")
		if src == nil {
			continue
		}
		quote, semi = m.Text(src)[:1], ""
		if strings.HasSuffix(m.Text(n), ";") {
			semi = ";"
		}
		if stringText(src, m.Src) != pkg || hasToken(n, "type") {
			continue
		}
		var added *Insertion
		Walk(n, func(c *sitter.Node) bool {
			if c.Kind() == "named_imports" {
				if specs := children(c); len(specs) > 0 {
					added = &Insertion{int(specs[len(specs)-1].EndByte()), ", " + name}
				}
			}
			return added == nil
		})
		if added != nil {
			return *added, false
		}
	}
	line := "import { " + name + " } from " + quote + pkg + quote + semi
	if last != nil {
		return Insertion{int(last.EndByte()), "\n" + line}, false
	}
	return Insertion{firstCode(m), line + "\n"}, false
}

// DefaultImport is NamedImport for pkg's default export, imported as name.
func (m *Module) DefaultImport(pkg, name string) (ins Insertion, present bool) {
	if ref, ok := m.Imports[name]; ok && ref.Spec == pkg && ref.Name == "default" {
		return Insertion{}, true
	}
	ins, _ = m.NamedImport("\x00", name) // placement and style only
	ins.Text = strings.Replace(ins.Text, "{ "+name+" }", name, 1)
	ins.Text = strings.Replace(ins.Text, "\x00", pkg, 1)
	return ins, false
}

// firstCode is where the first import goes in a file with none: after leading
// comments (a license, `// @ts-check`) and directives ('use client').
func firstCode(m *Module) int {
	for _, n := range namedChildren(m.Tree.RootNode()) {
		if n.Kind() == "comment" || n.Kind() == "hash_bang_line" {
			continue
		}
		if n.Kind() == "expression_statement" {
			if c := children(n); len(c) == 1 && c[0].Kind() == "string" {
				continue
			}
		}
		return int(n.StartByte())
	}
	return len(m.Src)
}
