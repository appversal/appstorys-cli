package swift

import (
	"bytes"
	"regexp"
	"slices"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/lang/code"
)

// Code reads a parsed file.
func Code(tree *sitter.Tree, src []byte, path string) *code.File {
	r := &reader{src: src, closed: map[*code.Node]bool{}, file: &code.File{Path: path, Src: src, Swift: true, Aliases: map[string]string{}}}
	for _, c := range kids(tree.RootNode()) {
		r.member(c, nil)
	}
	code.AdoptFile(r.file)
	return r.file
}

var (
	unread      = regexp.MustCompile(`\bawait[ \t]|\bnonisolated\(unsafe\)|\bisolated[ \t]|[ \t]*=[ \t]*#isolation\b`)
	selfParam   = regexp.MustCompile(`\{\s*(?:\[[^\]\n]*\]\s*)?\((s)elf\s*:`)
	onMain      = regexp.MustCompile(`(?m)^[ \t]*(@MainActor)\s+(?:\w+\s+)*func\b`) // in a switch
	conditional = regexp.MustCompile(`(?m)^[ \t]*(#)(?:if|elseif|else|endif)\b`)
)

// Readable is src for the parser, without what the grammar can't read where it
// is: every byte stays at its offset. It takes "if let x = try? await f() {"
// for a call given a closure.
func Readable(src []byte) []byte {
	out := unread.ReplaceAllFunc(src, func(m []byte) []byte { return bytes.Repeat([]byte(" "), len(m)) })
	for _, m := range selfParam.FindAllSubmatchIndex(out, -1) {
		out[m[2]] = '_' // { (self: Self, _) in
	}
	for _, m := range onMain.FindAllSubmatchIndex(out, -1) {
		copy(out[m[2]:m[3]], "          ")
	}
	for _, m := range conditional.FindAllSubmatchIndex(out, -1) {
		out[m[2]], out[m[2]+1] = '/', '/' // #if to a comment, which can be anywhere
	}
	return out
}

type reader struct {
	src  []byte
	file *code.File
	// view is the chain a modifier after #if goes on.
	view *code.Node
	// joined is set when called added a closure to a call r already read.
	joined bool
	// closed are the expressions written in parentheses.
	closed map[*code.Node]bool
}

func (r *reader) text(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	return n.Utf8Text(r.src)
}

func typeText(s string) string { return strings.Join(strings.Fields(s), " ") }

// kids are n's children that say something: not the punctuation or comments.
func kids(n *sitter.Node) []*sitter.Node {
	return slices.DeleteFunc(children(n), func(c *sitter.Node) bool { return !said(c) })
}

// said reports whether c isn't punctuation. The grammar gives nil no name.
func said(c *sitter.Node) bool { return c.IsNamed() || c.Kind() == "nil" }

func comment(c *sitter.Node) bool {
	return c.Kind() == "comment" || c.Kind() == "multiline_comment"
}

func (r *reader) name(n *sitter.Node) string { return strings.Trim(r.text(n), "`") }

func isType(n *sitter.Node) bool {
	switch n.Kind() {
	case "user_type", "optional_type", "dictionary_type", "array_type", "function_type", "tuple_type", "opaque_type",
		"existential_type", "protocol_composition_type", "metatype", "type_pack_expansion", "type_parameter_pack":
		return true
	}
	return false
}

func hasToken(n *sitter.Node, tok string) bool {
	for i := range n.ChildCount() {
		if n.Child(i).Kind() == tok {
			return true
		}
	}
	return false
}

func field(n *sitter.Node, name string) *sitter.Node { return n.ChildByFieldName(name) }

func line(n *sitter.Node) int { return int(n.StartPosition().Row) + 1 }

func (r *reader) modifiers(n *sitter.Node) string {
	return " " + typeText(r.text(findChildKind(n, "modifiers"))) + " "
}

func (r *reader) static(n *sitter.Node) bool {
	m := findChildKind(n, "modifiers")
	if m == nil {
		return false
	}
	return slices.ContainsFunc(kids(m), func(c *sitter.Node) bool {
		t := r.text(c)
		return t == "static" || t == "class"
	})
}

// member adds a declaration to t, or to the file when t is nil.
func (r *reader) member(n *sitter.Node, t *code.Type) {
	switch n.Kind() {
	case "import_declaration":
		if id := findChildKind(n, "identifier"); id != nil {
			r.file.Imports = append(r.file.Imports, code.Import{Path: r.text(id), Star: true})
		}
	case "class_declaration", "protocol_declaration":
		in := r.typ(n)
		if t != nil {
			t.Types = append(t.Types, in)
		} else {
			r.file.Types = append(r.file.Types, in)
		}
	case "function_declaration", "protocol_function_declaration", "subscript_declaration", "deinit_declaration":
		f := r.function(n)
		if t != nil {
			t.Funcs = append(t.Funcs, f)
		} else {
			r.file.Funcs = append(r.file.Funcs, f)
		}
	case "init_declaration":
		if t != nil {
			f := r.function(n)
			f.Name, f.Ctor = t.Name[strings.LastIndexByte(t.Name, '.')+1:], true
			t.Ctors = append(t.Ctors, f)
		}
	case "property_declaration", "protocol_property_declaration":
		ps := r.props(n)
		if t != nil {
			t.Props = withAlts(t.Props, ps)
		} else {
			r.file.Props = withAlts(r.file.Props, ps)
		}
	case "typealias_declaration":
		name, to := "", ""
		for _, c := range kids(n) {
			switch {
			case c.Kind() == "type_identifier" && name == "":
				name = r.name(c)
			case isType(c):
				to = typeText(r.text(c))
			}
		}
		if t != nil {
			t.Aliases[name] = to
		} else {
			r.file.Aliases[name] = to
		}
	case "enum_entry":
		if t != nil {
			r.entry(n, t)
		}
	case "ERROR": // read what's whole in it
		for _, c := range kids(n) {
			r.member(c, t)
		}
	case "statements":
		for _, c := range kids(n) {
			r.member(c, t)
		}
	default:
		if t != nil || isType(n) || n.Kind() == "macro_invocation" && strings.HasPrefix(r.text(n), "#Preview") || !strings.HasSuffix(n.Kind(), "_expression") && n.Kind() != "macro_invocation" && n.Kind() != "assignment" && !strings.HasSuffix(n.Kind(), "_statement") {
			return
		}
		if x := r.expr(n); x != nil { // code outside a function: a script
			r.file.Funcs = append(r.file.Funcs, &code.Func{Body: x, Line: line(n)})
		}
	}
}

// withAlts adds ps to have. One that's there already is in another branch of an
// #if, and stands for the same property.
func withAlts(have, ps []*code.Prop) []*code.Prop {
	for _, p := range ps {
		if i := slices.IndexFunc(have, func(q *code.Prop) bool { return q.Name == p.Name && q.Static == p.Static }); i >= 0 && p.Name != "" {
			have[i].Alts = append(have[i].Alts, p)
			continue
		}
		have = append(have, p)
	}
	return have
}

func (r *reader) typ(n *sitter.Node) *code.Type {
	t := &code.Type{Name: r.typeName(n), Kind: "class", Aliases: map[string]string{}}
	switch {
	case n.Kind() == "protocol_declaration":
		t.Kind, t.Abstract = "interface", true
	case hasToken(n, "extension"):
		t.Kind = "extension"
	case hasToken(n, "enum"):
		t.Kind = "enum"
	case hasToken(n, "struct"):
		t.Kind = "struct"
	}
	for _, c := range kids(n) {
		if c.Kind() == "inheritance_specifier" {
			for _, s := range kids(c) {
				t.Supers = append(t.Supers, code.SuperType{Name: typeText(r.text(s))})
			}
		}
	}
	// A type parameter stands for what it has to be: <A: Analytics>.
	if ps := findChildKind(n, "type_parameters"); ps != nil {
		r.generics(ps, t.Aliases)
	}
	r.body(n, t)
	mods := r.modifiers(n)
	if t.Private = strings.Contains(mods, "private "); t.Private && t.Kind == "extension" {
		for _, in := range t.Types {
			in.Private = true
		}
	}
	if (t.Kind == "struct" || t.Kind == "class") && len(t.Ctors) == 0 {
		t.Ctors = []*code.Func{r.memberwise(n, t)}
	}
	return t
}

func (r *reader) generics(ps *sitter.Node, to map[string]string) {
	for _, p := range kids(ps) {
		ks := kids(p)
		if len(ks) == 2 && isType(ks[1]) {
			to[r.name(ks[0])] = typeText(r.text(ks[1]))
		}
	}
}

func (r *reader) typeName(n *sitter.Node) string {
	c := field(n, "name")
	if c == nil {
		return ""
	}
	name := strings.Join(strings.Fields(strings.ReplaceAll(r.text(c), "`", "")), "")
	if i := strings.IndexByte(name, '<'); i >= 0 {
		name = name[:i]
	}
	return name
}

// memberwise is the constructor of a type that doesn't write one: a struct's
// takes its stored properties, a class's nothing.
func (r *reader) memberwise(n *sitter.Node, t *code.Type) *code.Func {
	f := &code.Func{Name: t.Name, Ctor: true, Memberwise: true, Line: line(n)}
	if t.Kind != "struct" {
		return f
	}
	for _, p := range t.Props {
		if p.Static || p.Get != nil || p.Lazy || !p.Mutable && p.Value != nil {
			continue
		}
		if p.Wrapper != "" && p.Type == "" {
			continue // @Environment(\.x) var x
		}
		q := code.Param{Name: p.Name, Label: p.Name, Type: p.Type, Prop: true}
		if p.Value != nil {
			q.Default = p.Value
		} else if p.Mutable && strings.HasSuffix(p.Type, "?") {
			q.Default = &code.Node{Kind: code.Null, Line: f.Line}
		}
		f.Params = append(f.Params, q)
	}
	return f
}

func (r *reader) body(n *sitter.Node, t *code.Type) {
	for _, kind := range []string{"class_body", "enum_class_body", "protocol_body"} {
		if b := findChildKind(n, kind); b != nil {
			for _, c := range kids(b) {
				r.member(c, t)
			}
		}
	}
}

func (r *reader) entry(n *sitter.Node, t *code.Type) {
	var e *code.EnumCase
	for i := range n.ChildCount() {
		c := n.Child(i)
		switch {
		case c.Kind() == "enum_type_parameters" && e != nil:
			var p *code.Param
			for j := range c.ChildCount() {
				k := c.Child(j)
				switch {
				case k.Kind() == "simple_identifier" || k.Kind() == "wildcard_pattern":
					if p == nil {
						p = &code.Param{}
					}
					p.Name = r.name(k)
					p.Label = p.Name
				case isType(k):
					if p == nil {
						p = &code.Param{Label: "_"}
					}
					p.Type = typeText(r.text(k))
					e.Params = append(e.Params, *p)
					p = nil
				case said(k) && !comment(k) && len(e.Params) > 0:
					e.Params[len(e.Params)-1].Default = r.expr(k)
				}
			}
		case n.FieldNameForChild(uint32(i)) == "raw_value" && said(c) && e != nil:
			e.Raw = r.expr(c)
		case c.Kind() == "simple_identifier":
			e = &code.EnumCase{Name: r.name(c)}
			t.Cases = append(t.Cases, e)
		}
	}
}

func (r *reader) function(n *sitter.Node) *code.Func {
	f := &code.Func{Line: line(n), Static: r.static(n)}
	switch n.Kind() {
	case "init_declaration", "subscript_declaration", "deinit_declaration":
		f.Name = strings.TrimSuffix(n.Kind(), "_declaration")
	default:
		f.Name = r.name(field(n, "name"))
	}
	bounds := map[string]string{}
	for i := range n.ChildCount() {
		c := n.Child(i)
		switch {
		case !said(c):
			if c.Kind() == "..." && len(f.Params) > 0 {
				f.Params[len(f.Params)-1].Vararg = true
			}
		case c.Kind() == "type_parameters":
			r.generics(c, bounds)
		case c.Kind() == "parameter":
			f.Params = append(f.Params, r.param(c))
		case n.FieldNameForChild(uint32(i)) == "default_value":
			if len(f.Params) > 0 {
				f.Params[len(f.Params)-1].Default = r.expr(c)
			}
		case isType(c):
			f.Ret = typeText(r.text(c))
		case c.Kind() == "function_body":
			f.Body = r.funcBody(c)
		case c.Kind() == "computed_property":
			f.Body = r.getter(c)
		}
	}
	for i, p := range f.Params { // <E: Event>(_ e: E)
		if to, ok := bounds[strings.Trim(p.Type, "?!")]; ok {
			f.Params[i].Type = to
		}
	}
	return f
}

func (r *reader) param(n *sitter.Node) code.Param {
	p := code.Param{}
	for _, c := range kids(n) {
		switch {
		case c.Kind() == "simple_identifier" && p.Name == "":
			p.Name, p.Label = r.name(c), r.name(c)
		case c.Kind() == "simple_identifier":
			p.Name = r.name(c)
		case isType(c):
			p.Type = typeText(r.text(c))
		}
	}
	p.Vararg = hasToken(n, "...") || strings.HasSuffix(strings.TrimSpace(r.text(n)), "...")
	return p
}

func (r *reader) funcBody(n *sitter.Node) *code.Node {
	x := r.node(code.Block, n)
	if s := findChildKind(n, "statements"); s != nil {
		x.Kids = r.block(s)
	}
	return x
}

func (r *reader) statements(n *sitter.Node) *code.Node {
	if s := findChildKind(n, "statements"); s != nil {
		x := r.node(code.Block, s)
		x.Kids = r.block(s)
		return x
	}
	return r.node(code.Block, n)
}

// block reads what's in n one after the other.
func (r *reader) block(n *sitter.Node) []*code.Node {
	var out []*code.Node
	for _, c := range kids(n) {
		if c.Kind() == "directive" {
			continue
		}
		if n := len(out); n > 0 && onDirective(c) {
			r.view, out = out[n-1], out[:n-1]
		}
		out = append(out, r.statement(c)...)
		if r.view != nil { // it wasn't taken
			out, r.view = append(out, r.view), nil
		}
	}
	return out
}

// onDirective reports whether n is a chain the grammar begins at an #if in it.
func onDirective(n *sitter.Node) bool {
	for n != nil {
		switch n.Kind() {
		case "directive":
			return true
		case "call_expression", "navigation_expression":
			n = n.Child(0)
		default:
			return false
		}
	}
	return false
}

func (r *reader) statement(n *sitter.Node) []*code.Node {
	switch n.Kind() {
	case "property_declaration":
		var out []*code.Node
		for _, p := range r.bindings(n) {
			x := r.node(code.Var, n)
			x.Names, x.Taken, x.Type, x.X, x.Mutable = p.names, p.taken, p.typ, p.value, p.mutable
			if p.start != nil {
				x.Start = p.start.StartByte()
			}
			if x.X == nil && p.get != nil {
				x.X = r.last(p.get)
			}
			out = append(out, x)
		}
		return out
	case "class_declaration", "protocol_declaration":
		r.file.Locals = append(r.file.Locals, r.typ(n))
		return nil
	case "typealias_declaration":
		r.member(n, nil)
		return nil
	case "ERROR":
		var out []*code.Node
		for _, c := range kids(n) {
			out = append(out, r.statement(c)...)
		}
		return out
	}
	if x := r.expr(n); x != nil {
		return []*code.Node{x}
	}
	return nil
}

// last is what b gives when it's one expression.
func (r *reader) last(b *code.Node) *code.Node {
	if b.Kind == code.Block && len(b.Kids) == 1 {
		if k := b.Kids[0]; k.Kind == code.Return {
			return k.X
		} else {
			return k
		}
	}
	return b
}

// binding is one of let a = 1, b: Int { 2 }.
type binding struct {
	names   []string
	taken   bool
	typ     string
	value   *code.Node
	get     *code.Node
	sets    []*code.Func
	mutable bool
	start   *sitter.Node
}

func (r *reader) bindings(n *sitter.Node) []*binding {
	var out []*binding
	mutable := strings.Contains(r.text(findChildKind(n, "value_binding_pattern")), "var") || n.Kind() == "protocol_property_declaration"
	for i := range n.ChildCount() {
		c := n.Child(i)
		if !said(c) || comment(c) || c.Kind() == "modifiers" || c.Kind() == "value_binding_pattern" {
			continue
		}
		if c.Kind() == "pattern" && n.FieldNameForChild(uint32(i)) == "name" {
			b := &binding{mutable: mutable, start: c}
			if id := field(c, "bound_identifier"); id != nil {
				b.names = []string{r.name(id)}
			} else {
				b.taken = true
				for _, p := range kids(c) {
					b.names = append(b.names, r.bound(p))
				}
			}
			out = append(out, b)
			continue
		}
		if len(out) == 0 {
			continue
		}
		b := out[len(out)-1]
		switch {
		case c.Kind() == "type_annotation":
			for _, t := range kids(c) {
				if isType(t) {
					b.typ = typeText(r.text(t))
				}
			}
			for _, o := range out[:len(out)-1] { // let a, b: Int
				if o.typ == "" && o.value == nil {
					o.typ = b.typ
				}
			}
		case c.Kind() == "computed_property":
			b.get = r.getter(c)
			for _, s := range kids(c) {
				if s.Kind() == "computed_setter" {
					b.sets = append(b.sets, r.setter(s, b, "newValue"))
				}
			}
		case c.Kind() == "willset_didset_block":
			for _, s := range kids(c) {
				name := "oldValue"
				if s.Kind() == "willset_clause" {
					name = "newValue"
				}
				b.sets = append(b.sets, r.setter(s, b, name))
			}
		case c.Kind() == "type_constraints" || c.Kind() == "protocol_property_requirements" || c.Kind() == "ERROR":
		default:
			b.value = r.expr(c)
		}
	}
	return out
}

func (r *reader) getter(n *sitter.Node) *code.Node {
	if g := findChildKind(n, "computed_getter"); g != nil {
		return r.statements(g)
	}
	return r.statements(n)
}

func (r *reader) setter(n *sitter.Node, b *binding, param string) *code.Func {
	f := &code.Func{Line: line(n), Body: r.statements(n)}
	if len(b.names) > 0 {
		f.Name = b.names[0]
	}
	if id := findChildKind(n, "simple_identifier"); id != nil {
		param = r.name(id)
	}
	f.Params = []code.Param{{Name: param, Type: b.typ}}
	return f
}

func (r *reader) props(n *sitter.Node) []*code.Prop {
	var out []*code.Prop
	wrapper, args := r.wrapper(n)
	static, lazy := r.static(n), strings.Contains(r.modifiers(n), " lazy ")
	abstract := n.Kind() == "protocol_property_declaration"
	for _, b := range r.bindings(n) {
		for i, name := range b.names {
			p := &code.Prop{Name: name, Type: b.typ, Value: b.value, Lazy: lazy, Static: static, Mutable: b.mutable, Sets: b.sets, Abstract: abstract, Wrapper: wrapper, Attr: args}
			if b.get != nil {
				p.Get = &code.Func{Name: name, Body: b.get, Ret: b.typ, Line: line(n), Static: static}
			}
			if b.taken { // let (a, b) = pair
				p.Value = nil
				if b.value != nil {
					p.Value = &code.Node{Kind: code.Member, Name: strconv.Itoa(i), X: b.value, Start: b.value.Start, End: b.value.End, Line: b.value.Line, Col: b.value.Col}
				}
			}
			out = append(out, p)
		}
	}
	return out
}

// wrapper is a property's wrapper with an argument, @Environment(\.analytics),
// or one that stands for a value of the property's type, @Injected.
func (r *reader) wrapper(n *sitter.Node) (string, *code.Node) {
	m := findChildKind(n, "modifiers")
	if m == nil {
		return "", nil
	}
	name := ""
	for _, a := range kids(m) {
		if a.Kind() != "attribute" {
			continue
		}
		ks := kids(a)
		if len(ks) == 0 {
			continue
		}
		name = r.text(ks[0])
		for _, k := range ks[1:] {
			if x := r.expr(k); x != nil {
				return name, x
			}
		}
	}
	return name, nil
}

func (r *reader) node(k code.Kind, n *sitter.Node) *code.Node {
	p := n.StartPosition()
	return &code.Node{Kind: k, Start: n.StartByte(), End: n.EndByte(), Line: int(p.Row) + 1, Col: int(p.Column) + 1}
}

func (r *reader) ident(n *sitter.Node, name string) *code.Node {
	x := r.node(code.Ident, n)
	x.Name = name
	return x
}

func (r *reader) all(ns []*sitter.Node) []*code.Node {
	var out []*code.Node
	for _, n := range ns {
		out = append(out, r.statement(n)...)
	}
	return out
}

func (r *reader) args(n *sitter.Node) []code.Arg {
	var out []code.Arg
	for _, va := range kids(n) {
		if va.Kind() != "value_argument" {
			continue
		}
		a := code.Arg{}
		for _, c := range kids(va) {
			if c.Kind() == "value_argument_label" {
				a.Name = strings.Trim(labelName(c, r.src), "`")
			} else {
				a.X = r.expr(c)
			}
		}
		if a.X != nil {
			out = append(out, a)
		}
	}
	return out
}

func (r *reader) call(n *sitter.Node) *code.Node {
	x := r.called(n)
	if x == nil || x.X == nil || x.Kind != code.Call && x.Kind != code.Index {
		return x
	}
	if r.joined {
		r.joined = false
		return x
	}
	return r.onLast(x.X, x)
}

func (r *reader) called(n *sitter.Node) *code.Node {
	ks := kids(n)
	if len(ks) == 0 {
		return nil
	}
	x := r.node(code.Call, n)
	suffix := findChildKind(n, "call_suffix")
	switch {
	case n.Kind() == "constructor_expression":
		suffix = findChildKind(n, "constructor_suffix")
		x.X = r.typeRef(ks[0])
	case n.Kind() == "macro_invocation":
		x.X = r.expr(ks[0])
	case ks[0].Kind() == "dictionary_literal" || ks[0].Kind() == "array_literal": // [String: Any]()
		if suffix != nil && r.text(suffix) == "()" {
			if ks[0].Kind() == "array_literal" {
				x.Kind = code.List
			} else {
				x.Kind = code.Map
			}
			return x
		}
		x.X = r.expr(ks[0])
	default:
		x.X = r.expr(ks[0])
	}
	if suffix == nil {
		return x
	}
	va := findChildKind(suffix, "value_arguments")
	if va != nil {
		x.Args = r.args(va)
		if va.ChildCount() > 0 && va.Child(0).Kind() == "[" {
			x.Kind = code.Index
			return x
		}
	}
	out, joined := x, false
	if on := x.X; va == nil && on != nil && ks[0].Kind() == "call_expression" { // f(x) { }
		if f := *r.tail(&on, x.End); f.Kind == code.Call {
			f.End, out, x, joined = x.End, on, f, true
		}
	}
	label := ""
	for _, c := range kids(suffix) {
		switch c.Kind() {
		case "simple_identifier":
			label = r.name(c)
		case "lambda_literal":
			x.Args = append(x.Args, code.Arg{Name: label, X: r.expr(c), Trailing: true})
			label = ""
		}
	}
	r.joined = joined
	return out
}

// typeRef is a type written where a value is: Foo.Bar<Int>.
func (r *reader) typeRef(n *sitter.Node) *code.Node {
	name := strings.Join(strings.Fields(r.text(n)), "")
	typ := ""
	if i := strings.IndexByte(name, '<'); i >= 0 {
		if j := strings.LastIndexByte(name, '>'); j > i {
			name, typ = name[:i]+name[j+1:], name[i+1:j]
		}
	}
	var x *code.Node
	for _, part := range strings.Split(name, ".") {
		if x == nil {
			x = r.ident(n, part)
			continue
		}
		m := r.node(code.Member, n)
		m.Name, m.X = part, x
		x = m
	}
	x.Type = typ
	return x
}

// expr reads an expression or statement.
func (r *reader) expr(n *sitter.Node) *code.Node {
	if n == nil {
		return nil
	}
	ks := kids(n)
	first := func() *code.Node {
		if len(ks) == 0 {
			return nil
		}
		return r.expr(ks[0])
	}
	lastKid := func() *code.Node {
		if len(ks) == 0 {
			return nil
		}
		return r.expr(ks[len(ks)-1])
	}
	switch n.Kind() {
	case "line_string_literal", "multi_line_string_literal", "raw_string_literal":
		return r.str(n)
	case "integer_literal", "real_literal", "hex_literal", "oct_literal", "bin_literal":
		return r.node(code.Num, n)
	case "boolean_literal":
		x := r.node(code.Bool, n)
		x.Name = r.text(n)
		return x
	case "nil":
		return r.node(code.Null, n)
	case "simple_identifier":
		if r.text(n) == "nil" {
			return r.node(code.Null, n)
		}
		return r.ident(n, r.name(n))
	case "self_expression":
		return r.node(code.This, n)
	case "super_expression":
		return r.node(code.Super, n)
	case "directive":
		x := r.view
		r.view = nil
		return x
	case "user_type", "type_identifier", "optional_type", "array_type", "dictionary_type":
		return r.typeRef(n)
	case "try_expression", "await_expression":
		return lastKid()
	case "postfix_expression":
		return first() // x!
	case "directly_assignable_expression":
		return first()
	case "prefix_expression":
		if len(ks) == 0 {
			return nil
		}
		target := ks[len(ks)-1]
		switch op := r.text(n.Child(0)); op {
		case ".":
			x := r.node(code.Member, n)
			x.Name = r.name(target)
			return x
		case "!":
			x := r.node(code.Not, n)
			x.X = r.expr(target)
			return x
		}
		return r.expr(target) // -1, &x
	case "navigation_expression":
		return r.navigation(n)
	case "call_expression", "constructor_expression", "macro_invocation":
		return r.call(n)
	case "nil_coalescing_expression":
		x := r.node(code.Elvis, n)
		x.X, x.Y = r.expr(field(n, "value")), r.expr(field(n, "if_nil"))
		return x
	case "ternary_expression":
		x := r.node(code.If, n)
		x.X, x.Y, x.Z = r.expr(field(n, "condition")), r.expr(field(n, "if_true")), r.expr(field(n, "if_false"))
		return x
	case "as_expression":
		x := r.node(code.Cast, n)
		x.X = first()
		for _, c := range ks[1:] {
			if isType(c) {
				x.Type = typeText(r.text(c))
			}
		}
		return x
	case "check_expression":
		x := r.node(code.IsType, n)
		x.X = first()
		x.Type = typeText(r.text(ks[len(ks)-1]))
		return x
	case "additive_expression", "multiplicative_expression", "comparison_expression", "equality_expression",
		"conjunction_expression", "disjunction_expression", "infix_expression", "bitwise_operation":
		if len(ks) < 2 {
			return first()
		}
		x := r.node(code.Binary, n)
		l, rr := ks[0], ks[len(ks)-1]
		x.Name = strings.TrimSpace(string(r.src[l.EndByte():rr.StartByte()]))
		x.X, x.Y = r.expr(l), r.expr(rr)
		return x
	case "array_literal":
		x := r.node(code.List, n)
		x.Kids = r.all(ks)
		return x
	case "dictionary_literal":
		x := r.node(code.Map, n)
		for i := 0; i+1 < len(ks); i += 2 {
			p := r.node(code.Pair, ks[i])
			p.X, p.Y = r.expr(ks[i]), r.expr(ks[i+1])
			if p.X != nil && p.Y != nil {
				x.Kids = append(x.Kids, p)
			}
		}
		return x
	case "tuple_expression":
		return r.tuple(n)
	case "lambda_literal":
		x := r.node(code.Lambda, n)
		f := &code.Func{Lambda: x, Line: line(n), Body: r.statements(n)}
		if t := findChildKind(n, "lambda_function_type"); t != nil {
			if ps := findChildKind(t, "lambda_function_type_parameters"); ps != nil {
				for _, p := range kids(ps) {
					f.Params = append(f.Params, r.param(p))
				}
			}
			for _, c := range kids(t) {
				if isType(c) {
					f.Ret = typeText(r.text(c))
				}
			}
		}
		x.Func = f
		return x
	case "function_declaration":
		x := r.node(code.LocalFunc, n)
		x.Func = r.function(n)
		x.Func.Lambda = x
		return x
	case "assignment":
		x := r.node(code.Assign, n)
		t, v := field(n, "target"), field(n, "result")
		if t == nil || v == nil {
			x.Kind, x.Kids = code.Other, r.all(ks)
			return x
		}
		x.Name = strings.TrimSpace(string(r.src[t.EndByte():v.StartByte()]))
		x.X, x.Y = r.expr(t), r.expr(v)
		return x
	case "control_transfer_statement":
		switch head := r.text(n.Child(0)); {
		case head == "return":
			x := r.node(code.Return, n)
			x.X = r.expr(field(n, "result"))
			return x
		case strings.HasPrefix(head, "throw"):
			x := r.node(code.Other, n)
			x.Name, x.Kids = "throw", r.all(ks[1:])
			return x
		}
		return nil
	case "if_statement":
		return r.ifStatement(n)
	case "guard_statement":
		x := r.condition(n)
		if s := findChildKind(n, "statements"); s != nil {
			x.Z = r.statements(n)
		}
		return x
	case "while_statement":
		x := r.node(code.If, n)
		x.X, x.Y = r.condition(n), r.statements(n)
		return x
	case "switch_statement":
		return r.switchStatement(n)
	case "for_statement":
		x := r.node(code.For, n)
		if p := field(n, "item"); p != nil {
			if id := field(p, "bound_identifier"); id != nil {
				x.Names = []string{r.name(id)}
			} else if ks := kids(p); len(ks) > 1 {
				x.Taken = true
				for _, k := range ks {
					x.Names = append(x.Names, r.bound(k))
				}
			} else {
				x.Names = []string{r.bound(p)}
			}
		}
		x.X, x.Y = r.expr(field(n, "collection")), r.statements(n)
		return x
	case "do_statement", "repeat_while_statement", "catch_block":
		x := r.node(code.Block, n)
		for _, c := range ks {
			switch c.Kind() {
			case "statements":
				b := r.node(code.Block, c)
				b.Kids = r.block(c)
				x.Kids = append(x.Kids, b)
			case "catch_block":
				x.Kids = append(x.Kids, r.expr(c))
			}
		}
		return x
	case "statements":
		x := r.node(code.Block, n)
		x.Kids = r.block(n)
		return x
	case "comment", "multiline_comment", "type_annotation", "type_arguments", "capture_list", "wildcard_pattern", "attribute":
		return nil
	}
	x := r.node(code.Other, n)
	x.Kids = r.all(ks)
	return x
}

func (r *reader) navigation(n *sitter.Node) *code.Node {
	ks := kids(n)
	if len(ks) < 2 {
		if len(ks) == 0 {
			return nil
		}
		return r.expr(ks[0])
	}
	name := r.text(ks[len(ks)-1])
	if sk := kids(ks[len(ks)-1]); len(sk) > 0 {
		name = r.name(sk[len(sk)-1])
	}
	names := []string{name}
	for at := ks[0]; ; at = at.Child(0) {
		if at.Kind() == "key_path_expression" { // \.a.b
			x := r.node(code.KeyPath, n)
			x.Name, x.Names = name, names
			return x
		}
		if at.Kind() != "navigation_expression" || at.ChildCount() < 2 {
			break
		}
		names = append([]string{strings.Trim(r.text(at.Child(at.ChildCount()-1)), ".?!`")}, names...)
	}
	if name == "self" { // Event.self
		return r.expr(ks[0])
	}
	x := r.node(code.Member, n)
	x.Name = name
	return r.onLast(r.expr(ks[0]), x)
}

// tail is the last operand of the operators on is made of, which now ends at end.
func (r *reader) tail(on **code.Node, end uint) **code.Node {
	last := on
	for !r.closed[*last] {
		var next **code.Node
		switch n := *last; n.Kind {
		case code.Binary, code.Elvis:
			next = &n.Y
		case code.If:
			next = &n.Z
		case code.Not:
			next = &n.X
		}
		if next == nil || *next == nil {
			break
		}
		(*last).End = end
		last = next
	}
	return last
}

// onLast puts x on the expression on. The grammar reads "a" + b.c as
// ("a" + b).c, so when on is an operator's, x goes on its last operand.
func (r *reader) onLast(on, x *code.Node) *code.Node {
	if on == nil {
		return x
	}
	last := r.tail(&on, x.End)
	if *last != on {
		x.Start, x.Line, x.Col = (*last).Start, (*last).Line, (*last).Col
	}
	x.X = *last
	if last == &on {
		return x
	}
	*last = x
	return on
}

func (r *reader) tuple(n *sitter.Node) *code.Node {
	var xs []*code.Node
	var names []string
	named := false
	name := ""
	for i := range n.ChildCount() {
		c := n.Child(i)
		if !said(c) || comment(c) {
			continue
		}
		if n.FieldNameForChild(uint32(i)) == "name" {
			name, named = r.name(c), true
			continue
		}
		if x := r.expr(c); x != nil {
			xs, names = append(xs, x), append(names, name)
		}
		name = ""
	}
	if len(xs) == 1 && !named {
		r.closed[xs[0]] = true
		return xs[0]
	}
	x := r.node(code.Tuple, n)
	x.Kids, x.Names = xs, names
	return x
}

// bound is the name a pattern gives the value it matches, "" for none.
func (r *reader) bound(n *sitter.Node) string {
	if n.Kind() == "simple_identifier" {
		return r.name(n)
	}
	if id := field(n, "bound_identifier"); id != nil {
		return r.name(id)
	}
	if ks := kids(n); len(ks) == 1 && ks[0].Kind() == "simple_identifier" && !hasToken(n, ".") {
		return r.name(ks[0])
	}
	return ""
}

// pattern reads what a case or `if case` matches, given as the nodes it's
// written with. It's nil for one that takes anything.
func (r *reader) pattern(at *sitter.Node, ns []*sitter.Node) *code.Node {
	for len(ns) > 0 && ns[0].Kind() == "value_binding_pattern" {
		ns = ns[1:]
	}
	if len(ns) == 0 {
		return nil
	}
	if ns[0].Kind() == "is" {
		x := r.node(code.IsType, at)
		x.Type = typeText(r.text(ns[len(ns)-1]))
		return x
	}
	if len(ns) == 1 && ns[0].Kind() == "pattern" {
		return r.pattern(at, children(ns[0]))
	}
	if ns[0].Kind() == "(" { // (.a, let b)
		x := r.node(code.Tuple, at)
		some := false
		for _, n := range ns {
			if n.Kind() != "pattern" {
				continue
			}
			p := r.pattern(n, children(n))
			if p == nil {
				p = r.node(code.Ident, n)
				p.Name = "_"
				x.Names = append(x.Names, r.bound(n))
			} else {
				some = true
				x.Names = append(x.Names, "")
			}
			x.Kids = append(x.Kids, p)
		}
		if !some && !slices.ContainsFunc(x.Names, func(n string) bool { return n != "" }) {
			return nil
		}
		return x
	}
	dot := slices.IndexFunc(ns, func(n *sitter.Node) bool { return n.Kind() == "." })
	if nav := ns[0]; nav.Kind() == "navigation_expression" { // E.open
		x := r.node(code.CasePattern, at)
		ks := kids(nav)
		x.Name = strings.TrimPrefix(r.text(ks[len(ks)-1]), ".")
		return x
	}
	if dot < 0 || dot+1 >= len(ns) || ns[dot+1].Kind() != "simple_identifier" {
		switch k := ns[0].Kind(); {
		case k == "simple_identifier" && len(ns) == 1 && field(at, "bound_identifier") == nil:
			return r.expr(ns[0])
		case k == "simple_identifier" || k == "wildcard_pattern" || k == "(" || k == "pattern":
			return nil
		}
		if !ns[0].IsNamed() {
			if r.text(ns[0]) == "nil" {
				return r.node(code.Null, ns[0])
			}
			return nil
		}
		return r.expr(ns[0])
	}
	x := r.node(code.CasePattern, at)
	x.Name = r.name(ns[dot+1])
	depth := 0
	for _, n := range ns[dot+2:] {
		switch n.Kind() {
		case "(":
			if depth++; depth == 1 {
				x.Names = append(x.Names, "")
			}
		case ")":
			depth--
		case ",":
			if depth == 1 {
				x.Names = append(x.Names, "")
			}
		case "pattern":
			if len(x.Names) > 0 {
				x.Names[len(x.Names)-1] = r.bound(n)
			}
		}
	}
	return x
}

func children(n *sitter.Node) []*sitter.Node {
	var out []*sitter.Node
	for i := range n.ChildCount() {
		if c := n.Child(i); !comment(c) {
			out = append(out, c)
		}
	}
	return out
}

// condition reads what has to hold for an if, guard or while.
func (r *reader) condition(n *sitter.Node) *code.Node {
	x := r.node(code.Cond, n)
	var part []*sitter.Node
	depth := 0
	flush := func() {
		if k := r.clause(part); k != nil {
			x.Kids = append(x.Kids, k)
		}
		part = nil
	}
	for i := range n.ChildCount() {
		c := n.Child(i)
		if i == 0 || comment(c) {
			continue
		}
		k := c.Kind()
		if k == "{" || k == "else" || k == "statements" {
			break
		}
		switch k {
		case "(":
			depth++
		case ")":
			depth--
		case ",":
			if depth == 0 {
				flush()
				continue
			}
		}
		part = append(part, c)
	}
	flush()
	return x
}

func (r *reader) clause(ns []*sitter.Node) *code.Node {
	if len(ns) == 0 {
		return nil
	}
	eq := slices.IndexFunc(ns, func(n *sitter.Node) bool { return n.Kind() == "=" })
	switch {
	case ns[0].Kind() == "case":
		if eq < 0 || eq+1 >= len(ns) {
			return nil
		}
		x := r.pattern(ns[0], ns[1:eq])
		if x == nil {
			return r.expr(ns[eq+1])
		}
		if x.Kind != code.CasePattern {
			y := r.node(code.Binary, ns[0])
			y.Name, y.X, y.Y = "==", r.expr(ns[eq+1]), x
			return y
		}
		x.X = r.expr(ns[eq+1])
		return x
	case ns[0].Kind() == "value_binding_pattern":
		x := r.node(code.Bind, ns[0])
		for _, n := range ns[1:] {
			if n.Kind() == "simple_identifier" {
				x.Names = []string{r.name(n)}
				if eq < 0 { // if let e
					x.X = r.expr(n)
				}
				break
			}
		}
		if eq >= 0 && eq+1 < len(ns) {
			x.X = r.expr(ns[eq+1])
		}
		if x.X == nil {
			return nil
		}
		return x
	}
	for _, n := range ns {
		if said(n) {
			return r.expr(n)
		}
	}
	return nil
}

func (r *reader) ifStatement(n *sitter.Node) *code.Node {
	x := r.node(code.If, n)
	x.X = r.condition(n)
	if len(x.X.Kids) == 1 && x.X.Kids[0].Kind != code.Bind && x.X.Kids[0].Kind != code.CasePattern {
		x.X = x.X.Kids[0]
	}
	other := false
	x.Y = r.node(code.Block, n)
	for _, c := range children(n) {
		switch {
		case c.Kind() == "else":
			other = true
			x.Z = r.node(code.Block, c)
		case c.Kind() == "statements":
			b := r.expr(c)
			if other {
				x.Z = b
			} else {
				x.Y = b
			}
		case c.Kind() == "if_statement" && other:
			x.Z = r.expr(c)
		}
	}
	return x
}

func (r *reader) switchStatement(n *sitter.Node) *code.Node {
	x := r.node(code.Switch, n)
	x.X = r.expr(field(n, "expr"))
	for _, e := range kids(n) {
		if e.Kind() != "switch_entry" {
			continue
		}
		c := code.Case{Body: r.statements(e)}
		where := false
		for _, k := range kids(e) {
			if where {
				c.If, where = r.expr(k), false
				continue
			}
			switch k.Kind() {
			case "where_keyword":
				where = true
			case "default_keyword":
				c.Else = true
			case "switch_pattern":
				p := r.pattern(k, children(k))
				if p == nil {
					c.Else = true
					continue
				}
				c.Pats = append(c.Pats, p)
			}
		}
		x.Cases = append(x.Cases, c)
	}
	return x
}

// str reads a string.
func (r *reader) str(n *sitter.Node) *code.Node {
	x := r.node(code.Str, n)
	text := r.text(n)
	hashes := len(text) - len(strings.TrimLeft(text, "#"))
	quote := hashes + 1
	lines := strings.HasPrefix(text[hashes:], `"""`) && len(text) >= 2*hashes+6
	if lines {
		quote = hashes + 3
	}
	if len(text) < 2*quote {
		return x
	}
	indent := ""
	if lines {
		body := text[:len(text)-quote]
		indent = body[strings.LastIndexByte(body, '\n')+1:]
	}
	add := func(from, to uint) {
		s := string(r.src[from:to])
		if lines {
			if from == n.StartByte()+uint(quote) {
				s = strings.TrimPrefix(s[strings.IndexByte(s, '\n')+1:], indent)
			}
			if to == n.EndByte()-uint(quote) {
				if i := strings.LastIndexByte(s, '\n'); i >= 0 {
					s = s[:i]
				} else {
					s = ""
				}
			}
			s = strings.ReplaceAll(s, "\n"+indent, "\n")
		}
		if hashes == 0 {
			s = unescape(s)
		}
		if s != "" {
			t := r.node(code.Text, n)
			t.Name = s
			x.Kids = append(x.Kids, t)
		}
	}
	at, end := n.StartByte()+uint(quote), n.EndByte()-uint(quote)
	for i := range n.ChildCount() {
		c := n.Child(i)
		if c.Kind() == "raw_str_interpolation" {
			if e := findChildKind(c, "interpolated_expression"); e != nil {
				if c.StartByte() > at {
					add(at, c.StartByte())
				}
				x.Kids = append(x.Kids, r.interpolated(e))
				at = c.EndByte()
			}
			continue
		}
		if c.Kind() != "interpolated_expression" {
			continue
		}
		// The grammar has `\(` and `)` around it as tokens.
		if from := c.StartByte() - 2; from > at {
			add(at, from)
		}
		x.Kids = append(x.Kids, r.interpolated(c))
		at = c.EndByte() + 1
	}
	if end > at {
		add(at, end)
	}
	x.Kids = slices.DeleteFunc(x.Kids, func(k *code.Node) bool { return k == nil })
	return x
}

func (r *reader) interpolated(n *sitter.Node) *code.Node {
	if v := field(n, "value"); v != nil {
		return r.expr(v)
	}
	x := r.node(code.Other, n)
	x.Kids = r.all(kids(n))
	return x
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '0':
			b.WriteByte(0)
		case '\n': // the line goes on
		case 'u':
			if j := strings.IndexByte(s[i:], '}'); j > 2 && s[i+1] == '{' {
				if v, err := strconv.ParseUint(s[i+2:i+j], 16, 32); err == nil {
					b.WriteRune(rune(v))
					i += j
					continue
				}
			}
			b.WriteByte('u')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
