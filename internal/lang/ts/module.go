package ts

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// ImportRef is what a local name was imported as.
type ImportRef struct {
	Spec string // the module specifier, as written
	Name string // the exported name, "default", or "*" for the whole module
	Type bool   // a type-only import, which has no runtime value
}

// ExportRef is what an exported name stands for: a local name, an expression
// (`export default memo(X)`), or a name in another module (`export { X } from`).
type ExportRef struct {
	Local string
	Node  *sitter.Node
	From  *ImportRef
}

// Module is one source file's top-level names: what it imports, declares and
// exports. It's what following a reference from file to file needs, and it
// holds nodes of Tree, which must stay open while the Module is used.
type Module struct {
	File        string
	Src         []byte
	Tree        *sitter.Tree
	Imports     map[string]ImportRef
	Decls       map[string]*sitter.Node // the initializer of a variable; the declaration itself of a function, class or enum
	Exports     map[string]ExportRef
	StarExports []string // specifiers of `export * from`
	// Destructured are the names taken out of a value other than a module:
	// `const { Screen } = createStackNavigator()`.
	Destructured map[string]Destructured
}

// Destructured is a name's source: Prop of From.
type Destructured struct {
	From *sitter.Node
	Prop string
}

// Text is n's source text.
func (m *Module) Text(n *sitter.Node) string { return n.Utf8Text(m.Src) }

// NewModule reads tree's top-level imports, declarations and exports.
func NewModule(tree *sitter.Tree, src []byte, file string) *Module {
	m := &Module{
		File: file, Src: src, Tree: tree,
		Imports: map[string]ImportRef{}, Decls: map[string]*sitter.Node{}, Exports: map[string]ExportRef{}, Destructured: map[string]Destructured{},
	}
	for _, n := range namedChildren(tree.RootNode()) {
		m.statement(n)
	}
	return m
}

func (m *Module) statement(n *sitter.Node) {
	switch n.Kind() {
	case "import_statement":
		m.importStatement(n)
	case "export_statement":
		m.exportStatement(n)
	case "ambient_declaration": // `declare enum X`, in a .d.ts
		for _, c := range namedChildren(n) {
			m.statement(c)
		}
	case "expression_statement":
		m.commonJSExport(n)
	default:
		m.declare(n)
	}
}

// commonJSExport reads `module.exports = X`, `module.exports.X = Y` and
// `exports.X = Y`. What the module exports itself, its default included, is
// what `module.exports` is assigned; an object's properties are also its names.
func (m *Module) commonJSExport(n *sitter.Node) {
	a := n.NamedChild(0)
	if a == nil || a.Kind() != "assignment_expression" {
		return
	}
	left, right := a.ChildByFieldName("left"), a.ChildByFieldName("right")
	if left == nil || right == nil {
		return
	}
	name, ok := strings.CutPrefix(m.Text(left), "module.exports")
	if !ok {
		if name, ok = strings.CutPrefix(m.Text(left), "exports"); !ok || name == "" {
			return
		}
	}
	if name != "" {
		if name, ok = strings.CutPrefix(name, "."); ok && !strings.ContainsAny(name, ".[") {
			m.Exports[name] = ExportRef{Node: right}
		}
		return
	}
	if spec := requireSpec(right, m.Src); spec != "" {
		m.Exports["default"] = ExportRef{From: &ImportRef{Spec: spec, Name: "default"}}
		m.StarExports = append(m.StarExports, spec)
		return
	}
	m.Exports["default"] = ExportRef{Node: right}
	for _, e := range ObjectEntries(Unwrap(right), m.Src) {
		if e.Key != "" {
			m.Exports[e.Key] = ExportRef{Node: e.Value}
		}
	}
}

// declare records n's names, returning them.
func (m *Module) declare(n *sitter.Node) []string {
	switch n.Kind() {
	case "function_declaration", "generator_function_declaration", "class_declaration", "abstract_class_declaration", "enum_declaration":
		if name := n.ChildByFieldName("name"); name != nil {
			m.Decls[m.Text(name)] = n
			return []string{m.Text(name)}
		}
	case "lexical_declaration", "variable_declaration":
		var names []string
		for _, d := range namedChildren(n) {
			if d.Kind() != "variable_declarator" {
				continue
			}
			name, val := d.ChildByFieldName("name"), d.ChildByFieldName("value")
			if name == nil || val == nil {
				continue
			}
			if name.Kind() == "identifier" {
				m.Decls[m.Text(name)] = val
				names = append(names, m.Text(name))
				if spec := requireSpec(val, m.Src); spec != "" { // const X = require('y')
					m.Imports[m.Text(name)] = ImportRef{Spec: spec, Name: "*"}
					delete(m.Decls, m.Text(name))
				}
				continue
			}
			if name.Kind() == "object_pattern" && requireSpec(val, m.Src) == "" {
				bound, _ := Bindings(name, m.Src)
				for _, b := range bound {
					if b.Prop != "" {
						m.Destructured[b.Name] = Destructured{val, b.Prop}
						names = append(names, b.Name)
					}
				}
				continue
			}
			// const { A, B: C } = require('y')
			if spec := requireSpec(val, m.Src); spec != "" && name.Kind() == "object_pattern" {
				for _, p := range namedChildren(name) {
					switch p.Kind() {
					case "shorthand_property_identifier_pattern":
						m.Imports[m.Text(p)] = ImportRef{Spec: spec, Name: m.Text(p)}
					case "pair_pattern":
						k, v := p.ChildByFieldName("key"), p.ChildByFieldName("value")
						if k != nil && v != nil && v.Kind() == "identifier" {
							m.Imports[m.Text(v)] = ImportRef{Spec: spec, Name: m.Text(k)}
						}
					}
				}
			}
		}
		return names
	}
	return nil
}

func (m *Module) importStatement(n *sitter.Node) {
	source := n.ChildByFieldName("source")
	if source == nil {
		return
	}
	spec := stringText(source, m.Src)
	typeOnly := hasToken(n, "type")
	for _, c := range namedChildren(n) {
		if c.Kind() != "import_clause" {
			continue
		}
		for _, b := range namedChildren(c) {
			switch b.Kind() {
			case "identifier":
				m.Imports[m.Text(b)] = ImportRef{Spec: spec, Name: "default", Type: typeOnly}
			case "namespace_import":
				for _, id := range namedChildren(b) {
					m.Imports[m.Text(id)] = ImportRef{Spec: spec, Name: "*", Type: typeOnly}
				}
			case "named_imports":
				for _, s := range namedChildren(b) {
					name, alias := specifier(s, m.Src)
					if name != "" {
						m.Imports[alias] = ImportRef{Spec: spec, Name: name, Type: typeOnly || hasToken(s, "type")}
					}
				}
			}
		}
	}
}

func (m *Module) exportStatement(n *sitter.Node) {
	source := n.ChildByFieldName("source")
	if source != nil {
		spec := stringText(source, m.Src)
		star := true
		for _, c := range namedChildren(n) {
			switch c.Kind() {
			case "export_clause":
				star = false
				for _, s := range namedChildren(c) {
					if name, alias := specifier(s, m.Src); name != "" {
						m.Exports[alias] = ExportRef{From: &ImportRef{Spec: spec, Name: name}}
					}
				}
			case "namespace_export": // export * as X from
				star = false
				for _, id := range namedChildren(c) {
					m.Exports[m.Text(id)] = ExportRef{From: &ImportRef{Spec: spec, Name: "*"}}
				}
			}
		}
		if star {
			m.StarExports = append(m.StarExports, spec)
		}
		return
	}
	isDefault := hasToken(n, "default")
	if d := n.ChildByFieldName("declaration"); d != nil {
		if d.Kind() == "ambient_declaration" {
			for _, c := range namedChildren(d) {
				for _, name := range m.declare(c) {
					m.Exports[name] = ExportRef{Local: name}
				}
			}
			return
		}
		names := m.declare(d)
		if isDefault {
			if len(names) == 1 {
				m.Exports["default"] = ExportRef{Local: names[0]}
			} else {
				m.Exports["default"] = ExportRef{Node: d} // export default function () {}
			}
			return
		}
		for _, name := range names {
			m.Exports[name] = ExportRef{Local: name}
		}
		return
	}
	if v := n.ChildByFieldName("value"); v != nil { // export default <expression>
		if v.Kind() == "identifier" {
			m.Exports["default"] = ExportRef{Local: m.Text(v)}
		} else {
			m.Exports["default"] = ExportRef{Node: v}
		}
		return
	}
	for _, c := range namedChildren(n) {
		if c.Kind() == "export_clause" {
			for _, s := range namedChildren(c) {
				if name, alias := specifier(s, m.Src); name != "" {
					m.Exports[alias] = ExportRef{Local: name}
				}
			}
		}
	}
}

// specifier reads `X` or `X as Y` in an import or export clause.
func specifier(s *sitter.Node, src []byte) (name, alias string) {
	n := s.ChildByFieldName("name")
	if n == nil {
		return "", ""
	}
	name = n.Utf8Text(src)
	alias = name
	if a := s.ChildByFieldName("alias"); a != nil {
		alias = a.Utf8Text(src)
	}
	return name, alias
}

func hasToken(n *sitter.Node, token string) bool {
	for i := range n.ChildCount() {
		if n.Child(i).Kind() == token {
			return true
		}
	}
	return false
}

func stringText(n *sitter.Node, src []byte) string {
	return strings.Trim(n.Utf8Text(src), "'\"`")
}

// requireSpec is the module n loads when n is `require('x')`, or "".
func requireSpec(n *sitter.Node, src []byte) string { return moduleCallSpec(n, src, "require") }

func moduleCallSpec(n *sitter.Node, src []byte, fn string) string {
	if n == nil || n.Kind() != "call_expression" {
		return ""
	}
	f, args := n.ChildByFieldName("function"), n.ChildByFieldName("arguments")
	if f == nil || args == nil || f.Utf8Text(src) != fn {
		return ""
	}
	if a := namedChildren(args); len(a) >= 1 && a[0].Kind() == "string" {
		return stringText(a[0], src)
	}
	return ""
}

// Unwrap strips the syntax that doesn't change a value: parentheses, `as X`,
// `satisfies X`, `x!`, `await`, and a JSX expression container.
func Unwrap(n *sitter.Node) *sitter.Node {
	for n != nil {
		switch n.Kind() {
		case "parenthesized_expression", "as_expression", "satisfies_expression", "non_null_expression", "jsx_expression", "await_expression", "type_assertion":
			var next *sitter.Node
			for _, c := range namedChildren(n) {
				if c.Kind() != "comment" && c.Kind() != "type_arguments" {
					next = c
					break
				}
			}
			if next == nil {
				return n
			}
			n = next
		default:
			return n
		}
	}
	return n
}

// CallArgs are a call's arguments, without comments.
func CallArgs(call *sitter.Node) []*sitter.Node {
	args := call.ChildByFieldName("arguments")
	if args == nil {
		return nil
	}
	return children(args)
}

// Children are n's named children without comments.
func Children(n *sitter.Node) []*sitter.Node { return children(n) }

// children are n's named children without comments.
func children(n *sitter.Node) []*sitter.Node {
	var out []*sitter.Node
	for _, c := range namedChildren(n) {
		if c.Kind() != "comment" {
			out = append(out, c)
		}
	}
	return out
}

// IsFunction reports whether n is a function value or declaration.
func IsFunction(n *sitter.Node) bool {
	switch n.Kind() {
	case "function_declaration", "arrow_function", "function_expression", "generator_function_declaration", "method_definition":
		return true
	}
	return false
}

// IsClass reports whether n is a class.
func IsClass(n *sitter.Node) bool {
	return n.Kind() == "class_declaration" || n.Kind() == "class" || n.Kind() == "abstract_class_declaration"
}

// IsComponentClass reports whether n is a class that can be a component: one
// that extends another or renders itself.
func IsComponentClass(n *sitter.Node, src []byte) bool {
	if !IsClass(n) {
		return false
	}
	extends := false
	for _, c := range namedChildren(n) {
		if c.Kind() == "class_heritage" {
			extends = !strings.HasPrefix(strings.TrimSpace(c.Utf8Text(src)), "implements")
		}
	}
	return extends || RenderFunc(n, src) != nil
}

// Property finds key's value in an object literal. shorthand is true for
// `{ key }`, whose value is the identifier itself.
func Property(obj *sitter.Node, src []byte, key string) (*sitter.Node, bool) {
	for _, p := range ObjectEntries(obj, src) {
		if p.Key == key {
			return p.Value, true
		}
	}
	return nil, false
}

// ObjectEntry is one property of an object literal. A spread has Key "" and the
// spread expression as Value; a computed key keeps its expression in KeyNode.
type ObjectEntry struct {
	Key     string
	KeyNode *sitter.Node
	Value   *sitter.Node
}

// ObjectEntries lists an object literal's properties, shorthand ones, methods
// and spreads included.
func ObjectEntries(obj *sitter.Node, src []byte) []ObjectEntry {
	if obj == nil || obj.Kind() != "object" {
		return nil
	}
	var out []ObjectEntry
	for _, c := range namedChildren(obj) {
		switch c.Kind() {
		case "pair":
			k, v := c.ChildByFieldName("key"), c.ChildByFieldName("value")
			if k == nil || v == nil {
				continue
			}
			e := ObjectEntry{Key: propertyKeyText(k, src), Value: v}
			if k.Kind() == "computed_property_name" {
				if inner := children(k); len(inner) == 1 {
					e.KeyNode = inner[0]
				}
			}
			out = append(out, e)
		case "shorthand_property_identifier":
			out = append(out, ObjectEntry{Key: c.Utf8Text(src), Value: c})
		case "method_definition":
			if name := c.ChildByFieldName("name"); name != nil {
				out = append(out, ObjectEntry{Key: propertyKeyText(name, src), Value: c})
			}
		case "spread_element":
			if inner := children(c); len(inner) == 1 {
				out = append(out, ObjectEntry{Value: inner[0]})
			}
		}
	}
	return out
}

func propertyKeyText(keyNode *sitter.Node, src []byte) string {
	switch keyNode.Kind() {
	case "property_identifier", "number":
		return keyNode.Utf8Text(src)
	case "string":
		return stringText(keyNode, src)
	}
	return ""
}

// EnumMember is the string value of an enum's member: what it's assigned, or ok
// false when that isn't a plain string (a numeric or computed member).
func EnumMember(enum *sitter.Node, src []byte, member string) (*sitter.Node, bool) {
	body := enum.ChildByFieldName("body")
	if body == nil {
		return nil, false
	}
	for _, c := range namedChildren(body) {
		if c.Kind() != "enum_assignment" {
			continue
		}
		name, val := c.ChildByFieldName("name"), c.ChildByFieldName("value")
		if name != nil && val != nil && propertyKeyText(name, src) == member {
			return val, true
		}
	}
	return nil, false
}

// ClassMember is a class's field value or method named member.
func ClassMember(class *sitter.Node, src []byte, member string) *sitter.Node {
	body := class.ChildByFieldName("body")
	if body == nil {
		return nil
	}
	for _, c := range namedChildren(body) {
		name := c.ChildByFieldName("name")
		if name == nil || name.Utf8Text(src) != member {
			continue
		}
		switch c.Kind() {
		case "public_field_definition":
			return c.ChildByFieldName("value")
		case "method_definition":
			return c
		}
	}
	return nil
}
