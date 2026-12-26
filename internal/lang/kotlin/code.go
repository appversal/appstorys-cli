package kotlin

import (
	"bytes"
	"regexp"
	"slices"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/lang/code"
)

var (
	// The grammar reads f<Int>(x) as two comparisons, and `: A by b {` as a call
	// of b with a lambda.
	callTypeArgs = regexp.MustCompile(`[\w)]<[\w\s.,?*<>@]*>\s?[({]`)
	delegateBody = regexp.MustCompile(`\bby\s+[\w.]+(?:\([^(){}]*\))?\s*\{`)
	suspended    = regexp.MustCompile(`\bsuspend(\s*\{)`)
	composable   = regexp.MustCompile(`@Composable\s*\((?:\w+\.)?\(`)
	headKeyword  = regexp.MustCompile(`\b(class|object|interface|val|var|fun)\b`)
)

// Readable returns src with what the grammar misreads blanked out, at the same
// length, and the type arguments that went, by where the ( or { after them is.
func Readable(src []byte) ([]byte, map[uint]string) {
	out := src
	types := map[uint]string{}
	blank := func(from, to int) {
		if &out[0] == &src[0] {
			out = bytes.Clone(src)
		}
		for i := from; i < to; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	for at := 0; at < len(src); {
		m := callTypeArgs.FindIndex(src[at:])
		if m == nil {
			break
		}
		from, to := at+m[0]+1, at+m[1]-1
		at = from + 1
		// The regexp takes the longest run; the arguments end where the
		// brackets close.
		depth, end := 0, -1
		for i := from; i <= to && end < 0; i++ {
			switch src[i] {
			case '<':
				depth++
			case '>':
				if depth--; depth == 0 {
					end = i + 1
				}
			}
		}
		if end < 0 || strings.TrimSpace(string(src[end:to])) != "" {
			continue
		}
		types[uint(to)] = strings.TrimSpace(string(src[from+1 : end-1]))
		blank(from, end)
		at = to
	}
	for _, m := range suspended.FindAllIndex(src, -1) {
		blank(m[0], m[0]+len("suspend"))
	}
	for _, m := range composable.FindAllIndex(src, -1) {
		blank(m[0], m[0]+len("@Composable"))
	}
	for _, m := range delegateBody.FindAllIndex(src, -1) {
		if inTypeHead(src[:m[0]]) {
			blank(m[0], m[1]-1)
		}
	}
	return out, types
}

// Separated is for a file the grammar can't read: it wants a line end or a
// semicolon before the brace that closes a body written on one line.
func Separated(src []byte) []byte {
	out := bytes.Clone(src)
	for i, c := range src {
		if c != '}' || i < 2 || src[i-1] != ' ' {
			continue
		}
		j := i - 1
		for j > 0 && src[j-1] == ' ' {
			j--
		}
		if j > 0 && src[j-1] != '\n' && src[j-1] != '{' && src[j-1] != ';' {
			out[j] = ';'
		}
	}
	return out
}

// Parse reads src with the grammar p parses, around what it gets wrong. The tree
// is of clean, which is as long as src.
func Parse(parse func([]byte) (*sitter.Tree, error), src []byte) (tree *sitter.Tree, clean []byte, types map[uint]string, err error) {
	clean, types = Readable(src)
	if tree, err = parse(clean); err != nil || !tree.RootNode().HasError() {
		return tree, clean, types, err
	}
	again := Separated(clean)
	other, err := parse(again)
	if err != nil {
		return tree, clean, types, nil
	}
	if other.RootNode().HasError() {
		other.Close()
		return tree, clean, types, nil
	}
	tree.Close()
	return other, again, types, nil
}

// inTypeHead reports whether what comes after before is in the head of a class
// or object, not in a property.
func inTypeHead(before []byte) bool {
	depth := 0
	for i := len(before) - 1; i >= 0; i-- {
		switch before[i] {
		case ')':
			depth++
		case '(':
			depth--
		case '{', '}', ';', '=':
			if depth == 0 {
				return false
			}
		}
		if depth == 0 && (i == 0 || before[i-1] <= ' ') {
			if m := headKeyword.FindIndex(before[i:min(len(before), i+12)]); m != nil && m[0] == 0 {
				w := string(before[i : i+m[1]])
				return w == "class" || w == "object"
			}
		}
	}
	return false
}

// Code reads a parsed file. types are Readable's.
func Code(tree *sitter.Tree, src []byte, types map[uint]string, path string) *code.File {
	r := &reader{src: src, types: types, file: &code.File{Path: path, Src: src, Aliases: map[string]string{}}}
	for _, c := range kids(tree.RootNode()) {
		switch c.Kind() {
		case "package_header":
			if q := findChildKind(c, "qualified_identifier"); q != nil {
				r.file.Package = squeeze(r.text(q))
			}
		case "import":
			r.imported(c)
		default:
			r.member(c, nil)
		}
	}
	code.AdoptFile(r.file)
	return r.file
}

type reader struct {
	src   []byte
	types map[uint]string
	file  *code.File
}

func (r *reader) text(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	return n.Utf8Text(r.src)
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), "") }

func typeText(s string) string {
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

// kids are n's named children that aren't comments.
func kids(n *sitter.Node) []*sitter.Node {
	return slices.DeleteFunc(namedChildren(n), func(c *sitter.Node) bool {
		return c.Kind() == "line_comment" || c.Kind() == "block_comment"
	})
}

func (r *reader) imported(n *sitter.Node) {
	im := code.Import{Star: strings.HasSuffix(strings.TrimSpace(r.text(n)), "*")}
	for _, c := range kids(n) {
		if c.Kind() == "qualified_identifier" {
			im.Path = squeeze(r.text(c))
		} else {
			im.Alias = r.name(c)
		}
	}
	r.file.Imports = append(r.file.Imports, im)
}

func (r *reader) name(n *sitter.Node) string { return strings.Trim(r.text(n), "`") }

func isType(n *sitter.Node) bool {
	switch n.Kind() {
	case "user_type", "nullable_type", "function_type", "parenthesized_type", "non_nullable_type", "dynamic":
		return true
	}
	return false
}

func (r *reader) modifiers(n *sitter.Node) string {
	return " " + strings.Join(strings.Fields(r.text(findChildKind(n, "modifiers"))), " ") + " "
}

// member adds a declaration to t, or to the file when t is nil.
func (r *reader) member(n *sitter.Node, t *code.Type) {
	switch n.Kind() {
	case "class_declaration", "object_declaration", "companion_object":
		in := r.typ(n)
		if n.Kind() == "companion_object" && t != nil {
			// Its members are used as the class's own.
			for _, f := range in.Funcs {
				f.Static = true
			}
			for _, p := range in.Props {
				p.Static = true
			}
			t.Funcs, t.Props, t.Types = append(t.Funcs, in.Funcs...), append(t.Props, in.Props...), append(t.Types, in.Types...)
			return
		}
		if t != nil {
			t.Types = append(t.Types, in)
		} else {
			r.file.Types = append(r.file.Types, in)
		}
	case "function_declaration":
		f := r.function(n)
		if t != nil {
			t.Funcs = append(t.Funcs, f)
		} else {
			r.file.Funcs = append(r.file.Funcs, f)
		}
	case "property_declaration":
		p := r.property(n)
		if t != nil {
			t.Props = append(t.Props, p...)
		} else {
			r.file.Props = append(r.file.Props, p...)
		}
	case "type_alias":
		name, to := "", ""
		for _, c := range kids(n) {
			if c.Kind() == "identifier" {
				name = r.name(c)
			} else if isType(c) {
				to = typeText(r.text(c))
			}
		}
		r.file.Aliases[name] = to
	case "anonymous_initializer":
		if t != nil && len(kids(n)) > 0 {
			t.Funcs = append(t.Funcs, &code.Func{Name: "init", Body: r.expr(kids(n)[0]), Line: line(n)})
		}
	case "secondary_constructor":
		if t != nil {
			f := &code.Func{Name: t.Name, Ctor: true, Params: r.params(findChildKind(n, "function_value_parameters")), Line: line(n)}
			if d := findChildKind(n, "constructor_delegation_call"); d != nil {
				f.Supers = r.args(findChildKind(d, "value_arguments"))
				f.ToSelf = strings.HasPrefix(r.text(d), "this")
			}
			if b := findChildKind(n, "block"); b != nil {
				f.Body = r.expr(b)
			}
			t.Ctors = append(t.Ctors, f)
		}
	case "ERROR": // read what's whole in it
		for _, c := range kids(n) {
			r.member(c, t)
		}
	}
}

func line(n *sitter.Node) int { return int(n.StartPosition().Row) + 1 }

func (r *reader) typ(n *sitter.Node) *code.Type {
	mods := r.modifiers(n)
	t := &code.Type{Name: r.name(n.ChildByFieldName("name")), Kind: "class", Aliases: map[string]string{}}
	switch {
	case n.Kind() != "class_declaration":
		t.Kind = "object"
	case strings.Contains(mods, " enum "):
		t.Kind = "enum"
	case hasToken(n, "interface"):
		t.Kind, t.Abstract = "interface", true
	case strings.Contains(mods, " abstract ") || strings.Contains(mods, " sealed "):
		t.Abstract = true
	}
	ctor := &code.Func{Name: t.Name, Ctor: true, Line: line(n)}
	if pc := findChildKind(n, "primary_constructor"); pc != nil {
		if ps := findChildKind(pc, "class_parameters"); ps != nil {
			for _, c := range kids(ps) {
				p := code.Param{Prop: hasToken(c, "val") || hasToken(c, "var")}
				p.Vararg = strings.Contains(r.modifiers(c), " vararg ")
				for _, k := range kids(c) {
					switch {
					case k.Kind() == "modifiers":
					case k.Kind() == "identifier" && p.Name == "":
						p.Name = r.name(k)
					case isType(k) && p.Type == "":
						p.Type = typeText(r.text(k))
					default:
						p.Default = r.expr(k)
					}
				}
				p.Label = p.Name
				ctor.Params = append(ctor.Params, p)
			}
		}
	}
	t.Ctors = []*code.Func{ctor}
	r.supers(n, t)
	r.body(n, t)
	return t
}

func (r *reader) supers(n *sitter.Node, t *code.Type) {
	ds := findChildKind(n, "delegation_specifiers")
	if ds == nil {
		return
	}
	for _, d := range kids(ds) {
		for _, c := range kids(d) {
			switch {
			case isType(c):
				t.Supers = append(t.Supers, code.SuperType{Name: typeText(r.text(c))})
			case c.Kind() == "constructor_invocation":
				s := code.SuperType{Args: r.args(findChildKind(c, "value_arguments"))}
				if s.Args == nil {
					s.Args = []code.Arg{}
				}
				for _, k := range kids(c) {
					if isType(k) {
						s.Name = typeText(r.text(k))
					}
				}
				t.Supers = append(t.Supers, s)
			case c.Kind() == "explicit_delegation":
				for _, k := range kids(c) {
					if isType(k) {
						t.Supers = append(t.Supers, code.SuperType{Name: typeText(r.text(k))})
					}
				}
			}
		}
	}
}

func (r *reader) body(n *sitter.Node, t *code.Type) {
	for _, kind := range []string{"class_body", "enum_class_body"} {
		b := findChildKind(n, kind)
		if b == nil {
			continue
		}
		for _, c := range kids(b) {
			if c.Kind() != "enum_entry" {
				r.member(c, t)
				continue
			}
			e := &code.EnumCase{Args: r.args(findChildKind(c, "value_arguments"))}
			if id := findChildKind(c, "identifier"); id != nil {
				e.Name = r.name(id)
			}
			if findChildKind(c, "class_body") != nil {
				e.Body = &code.Type{Name: e.Name, Kind: "object", Aliases: map[string]string{}}
				r.body(c, e.Body)
			}
			t.Cases = append(t.Cases, e)
		}
	}
}

func hasToken(n *sitter.Node, tok string) bool {
	for i := range n.ChildCount() {
		if n.Child(i).Kind() == tok {
			return true
		}
	}
	return false
}

// previewed matches @Preview and an app's own set of them, @PhonePreviews.
var previewed = regexp.MustCompile(`@(?:[\w.]+\.)?\w*Previews?\b`)

func (r *reader) function(n *sitter.Node) *code.Func {
	f := &code.Func{Name: r.name(n.ChildByFieldName("name")), Line: line(n), Preview: previewed.MatchString(r.text(findChildKind(n, "modifiers")))}
	named, seen := n.ChildByFieldName("name"), false
	for _, c := range kids(n) {
		switch {
		case named != nil && c.Id() == named.Id():
			seen = true
		case isType(c) && !seen:
			f.Recv = typeText(r.text(c))
		case isType(c):
			f.Ret = typeText(r.text(c))
		case c.Kind() == "function_value_parameters":
			f.Params = r.params(c)
		case c.Kind() == "function_body":
			f.Body = r.funcBody(c)
		}
	}
	return f
}

func (r *reader) funcBody(n *sitter.Node) *code.Node {
	if ks := kids(n); len(ks) > 0 {
		return r.expr(ks[len(ks)-1])
	}
	return nil
}

func (r *reader) params(n *sitter.Node) []code.Param {
	if n == nil {
		return nil
	}
	var out []code.Param
	vararg := false
	for _, c := range kids(n) {
		switch c.Kind() {
		case "parameter_modifiers":
			vararg = strings.Contains(r.text(c), "vararg")
		case "parameter":
			p := code.Param{Vararg: vararg}
			vararg = false
			for _, k := range kids(c) {
				if k.Kind() == "identifier" {
					p.Name = r.name(k)
				} else if isType(k) {
					p.Type = typeText(r.text(k))
				}
			}
			p.Label = p.Name
			out = append(out, p)
		default:
			if len(out) > 0 {
				out[len(out)-1].Default = r.expr(c)
			}
		}
	}
	return out
}

func (r *reader) property(n *sitter.Node) []*code.Prop {
	mods := r.modifiers(n)
	p := &code.Prop{Mutable: hasToken(n, "var"), Abstract: strings.Contains(mods, " abstract ")}
	var names []string
	for _, c := range kids(n) {
		switch {
		case c.Kind() == "modifiers" || c.Kind() == "type_constraints" || c.Kind() == "type_parameters":
		case c.Kind() == "variable_declaration":
			p.Name, p.Type = r.variable(c)
		case c.Kind() == "multi_variable_declaration":
			for _, v := range kids(c) {
				name, _ := r.variable(v)
				names = append(names, name)
			}
		case isType(c):
			p.Recv = typeText(r.text(c))
		case c.Kind() == "property_delegate":
			if ks := kids(c); len(ks) > 0 {
				p.Value, p.Lazy = r.expr(ks[0]), true
			}
		case c.Kind() == "setter":
			set := &code.Func{Name: p.Name, Line: line(c)}
			for _, k := range kids(c) {
				switch k.Kind() {
				case "identifier":
					set.Params = []code.Param{{Name: r.name(k), Type: p.Type}}
				case "function_body":
					set.Body = r.funcBody(k)
				}
			}
			p.Sets = append(p.Sets, set)
		case c.Kind() == "getter":
			if b := findChildKind(c, "function_body"); b != nil {
				p.Get = &code.Func{Name: p.Name, Body: r.funcBody(b), Ret: p.Type, Recv: p.Recv, Line: line(c)}
			}
		default:
			p.Value = r.expr(c)
		}
	}
	if names == nil {
		return []*code.Prop{p}
	}
	return nil
}

func (r *reader) variable(n *sitter.Node) (name, typ string) {
	for _, c := range kids(n) {
		if c.Kind() == "identifier" {
			name = r.name(c)
		} else if isType(c) {
			typ = typeText(r.text(c))
		}
	}
	return name, typ
}

func (r *reader) args(n *sitter.Node) []code.Arg {
	if n == nil {
		return nil
	}
	var out []code.Arg
	for _, va := range kids(n) {
		if va.Kind() != "value_argument" {
			continue
		}
		ks := slices.DeleteFunc(kids(va), func(c *sitter.Node) bool { return c.Kind() == "annotation" })
		if len(ks) == 0 {
			continue
		}
		a := code.Arg{}
		if len(ks) > 1 && ks[0].Kind() == "identifier" {
			a.Name = r.name(ks[0])
		}
		v := ks[len(ks)-1]
		if v.Kind() == "spread_expression" && len(kids(v)) > 0 {
			a.Spread, v = true, kids(v)[0]
		} else if hasToken(va, "*") {
			a.Spread = true
		}
		a.X = r.expr(v)
		out = append(out, a)
	}
	return out
}

func (r *reader) node(k code.Kind, n *sitter.Node) *code.Node {
	p := n.StartPosition()
	return &code.Node{Kind: k, Start: n.StartByte(), End: n.EndByte(), Line: int(p.Row) + 1, Col: int(p.Column) + 1}
}

func (r *reader) all(ns []*sitter.Node) []*code.Node {
	var out []*code.Node
	for _, n := range ns {
		if x := r.expr(n); x != nil {
			out = append(out, x)
		}
	}
	return out
}

func field(n *sitter.Node, name string) *sitter.Node { return n.ChildByFieldName(name) }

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
	switch n.Kind() {
	case "string_literal", "multiline_string_literal":
		return r.str(n)
	case "character_literal":
		x := r.node(code.Str, n)
		t := r.node(code.Text, n)
		t.Name = unescape(strings.Trim(r.text(n), "'"))
		x.Kids = []*code.Node{t}
		return x
	case "number_literal", "float_literal":
		return r.node(code.Num, n)
	case "identifier":
		x := r.node(code.Ident, n)
		switch x.Name = r.name(n); x.Name {
		case "null":
			x.Kind = code.Null
		case "true", "false":
			x.Kind = code.Bool
		}
		return x
	case "this_expression":
		x := r.node(code.This, n)
		if len(ks) > 0 {
			x.Name = r.name(ks[0])
		}
		return x
	case "super_expression":
		return r.node(code.Super, n)
	case "parenthesized_expression":
		return first()
	case "labeled_expression", "annotated_expression", "annotated_lambda":
		if len(ks) == 0 {
			return nil
		}
		return r.expr(ks[len(ks)-1])
	case "navigation_expression":
		if len(ks) < 2 {
			return first()
		}
		x := r.node(code.Member, n)
		x.Name, x.X = r.name(ks[1]), r.expr(ks[0])
		if hasToken(n, "::") {
			x.Kind = code.Ref
			if x.Name == "class" {
				x.Kind = code.ClassRef
			}
		}
		return x
	case "callable_reference":
		x := r.node(code.Ref, n)
		x.Name = r.name(ks[len(ks)-1])
		if hasToken(n, "class") {
			x.Kind = code.ClassRef
			x.X = r.node(code.Ident, n)
			x.X.Name = squeeze(r.text(ks[0]))
		} else if len(ks) > 1 {
			x.X = r.node(code.Ident, ks[0])
			x.X.Name = squeeze(r.text(ks[0]))
			if t := ks[0]; t.Kind() == "identifier" {
				x.X = r.expr(t)
			}
		}
		return x
	case "call_expression":
		return r.call(n, ks)
	case "index_expression":
		if len(ks) == 0 {
			return nil
		}
		x := r.node(code.Index, n)
		x.X = r.expr(ks[0])
		for _, k := range ks[1:] {
			x.Args = append(x.Args, code.Arg{X: r.expr(k)})
		}
		return x
	case "if_expression":
		x := r.node(code.If, n)
		x.X = r.expr(field(n, "condition"))
		other := false
		for i := range n.ChildCount() {
			c := n.Child(i)
			switch {
			case c.Kind() == "else":
				other = true
			case !c.IsNamed() || c.Kind() == "line_comment" || c.Kind() == "block_comment" || n.FieldNameForChild(uint32(i)) == "condition":
			case other:
				x.Z = r.expr(c)
			default:
				x.Y = r.expr(c)
			}
		}
		return x
	case "when_expression":
		return r.when(n, ks)
	case "binary_expression":
		op := r.text(field(n, "operator"))
		x := r.node(code.Binary, n)
		x.Name, x.X, x.Y = op, r.expr(field(n, "left")), r.expr(field(n, "right"))
		if op == "?:" {
			x.Kind = code.Elvis
		}
		return x
	case "infix_expression":
		if len(ks) == 3 && r.text(ks[1]) == "to" {
			x := r.node(code.Pair, n)
			x.X, x.Y = r.expr(ks[0]), r.expr(ks[2])
			return x
		}
		if len(ks) == 3 { // a.plus(b)
			x := r.node(code.Call, n)
			x.X = r.node(code.Member, ks[1])
			x.X.X, x.X.Name = r.expr(ks[0]), r.name(ks[1])
			x.Args = []code.Arg{{X: r.expr(ks[2])}}
			return x
		}
	case "unary_expression":
		arg, op := r.expr(field(n, "argument")), r.text(field(n, "operator"))
		if op == "!" {
			x := r.node(code.Not, n)
			x.X = arg
			return x
		}
		if arg != nil && arg.Kind == code.Num {
			return r.node(code.Num, n)
		}
		return arg // x!!
	case "as_expression":
		x := r.node(code.Cast, n)
		x.X, x.Type = r.expr(field(n, "left")), typeText(r.text(field(n, "right")))
		return x
	case "is_expression":
		x := r.node(code.IsType, n)
		x.X, x.Type = r.expr(field(n, "left")), typeText(r.text(field(n, "right")))
		if hasToken(n, "!is") {
			y := r.node(code.Not, n)
			y.X = x
			return y
		}
		return x
	case "in_expression":
		x := r.node(code.Binary, n)
		x.Name, x.X, x.Y = "in", r.expr(field(n, "left")), r.expr(field(n, "right"))
		return x
	case "lambda_literal":
		x := r.node(code.Lambda, n)
		f := &code.Func{Lambda: x, Line: line(n)}
		b := r.node(code.Block, n)
		for _, k := range ks {
			if k.Kind() != "lambda_parameters" {
				if s := r.expr(k); s != nil {
					b.Kids = append(b.Kids, s)
				}
				continue
			}
			for _, p := range kids(k) {
				q := code.Param{}
				q.Name, q.Type = r.variable(p)
				if p.Kind() == "multi_variable_declaration" { // { (k, v) -> }
					var names []string
					for _, v := range kids(p) {
						name, _ := r.variable(v)
						names = append(names, name)
					}
					q.Name, q.Type = "("+strings.Join(names, ",")+")", ""
				}
				f.Params = append(f.Params, q)
			}
		}
		f.Body, x.Func = b, f
		return x
	case "anonymous_function":
		x := r.node(code.Lambda, n)
		x.Func = &code.Func{Lambda: x, Params: r.params(findChildKind(n, "function_value_parameters")), Line: line(n)}
		if b := findChildKind(n, "function_body"); b != nil {
			x.Func.Body = r.funcBody(b)
		}
		return x
	case "block":
		x := r.node(code.Block, n)
		x.Kids = r.all(ks)
		return x
	case "property_declaration":
		x := r.node(code.Var, n)
		x.Mutable = hasToken(n, "var")
		for _, c := range ks {
			switch {
			case c.Kind() == "modifiers" || c.Kind() == "getter" || c.Kind() == "setter" || isType(c):
			case c.Kind() == "variable_declaration":
				var name string
				name, x.Type = r.variable(c)
				x.Names = []string{name}
			case c.Kind() == "multi_variable_declaration":
				x.Taken = true
				for _, v := range kids(c) {
					name, _ := r.variable(v)
					x.Names = append(x.Names, name)
				}
			case c.Kind() == "property_delegate":
				if d := kids(c); len(d) > 0 {
					x.X, x.Name = r.expr(d[0]), "by"
				}
			default:
				x.X = r.expr(c)
			}
		}
		return x
	case "assignment":
		x := r.node(code.Assign, n)
		x.Name, x.X, x.Y = r.text(field(n, "operator")), r.expr(field(n, "left")), r.expr(field(n, "right"))
		return x
	case "return_expression":
		x := r.node(code.Return, n)
		if l := field(n, "label"); l != nil {
			x.Name = r.name(l)
			ks = slices.DeleteFunc(ks, func(c *sitter.Node) bool { return c.Id() == l.Id() })
		}
		if len(ks) > 0 {
			x.X = r.expr(ks[len(ks)-1])
		}
		return x
	case "throw_expression":
		x := r.node(code.Other, n)
		x.Name, x.Kids = "throw", r.all(ks)
		return x
	case "for_statement":
		x := r.node(code.For, n)
		for _, c := range ks {
			switch {
			case c.Kind() == "variable_declaration":
				name, _ := r.variable(c)
				x.Names = []string{name}
			case c.Kind() == "multi_variable_declaration":
				x.Taken = true
				for _, v := range kids(c) {
					name, _ := r.variable(v)
					x.Names = append(x.Names, name)
				}
			case c.Kind() == "annotation" || c.Kind() == "label":
			case x.X == nil:
				x.X = r.expr(c)
			default:
				x.Y = r.expr(c)
			}
		}
		return x
	case "object_literal":
		x := r.node(code.Object, n)
		x.T = &code.Type{Name: "object@" + strconv.Itoa(int(n.StartByte())), Kind: "object", Aliases: map[string]string{}}
		r.supers(n, x.T)
		r.body(n, x.T)
		r.file.Locals = append(r.file.Locals, x.T)
		return x
	case "class_declaration", "object_declaration":
		r.file.Locals = append(r.file.Locals, r.typ(n))
		return nil
	case "function_declaration":
		x := r.node(code.LocalFunc, n)
		x.Func = r.function(n)
		x.Func.Lambda = x
		return x
	case "collection_literal":
		x := r.node(code.List, n)
		x.Kids = r.all(ks)
		return x
	case "modifiers", "annotation", "label", "type_arguments", "user_type", "nullable_type", "function_type":
		return nil
	}
	x := r.node(code.Other, n)
	x.Kids = r.all(ks)
	return x
}

func (r *reader) call(n *sitter.Node, ks []*sitter.Node) *code.Node {
	if len(ks) == 0 {
		return nil
	}
	va, lam := findChildKind(n, "value_arguments"), findChildKind(n, "annotated_lambda")
	callee := ks[0]
	var x *code.Node
	if va == nil && lam != nil && callee.Kind() == "call_expression" && findChildKind(callee, "annotated_lambda") == nil {
		x = r.expr(callee) // f(a) { } is one call
	} else {
		x = r.node(code.Call, n)
		x.X, x.Args = r.expr(callee), r.args(va)
		if ta := findChildKind(n, "type_arguments"); ta != nil {
			x.Type = strings.TrimSpace(strings.Trim(r.text(ta), "<>"))
		} else if va != nil {
			x.Type = r.types[va.StartByte()]
		}
	}
	if lam != nil && x != nil {
		if x.Type == "" {
			x.Type = r.types[lam.StartByte()]
		}
		x.Args = append(x.Args, code.Arg{X: r.expr(lam), Trailing: true})
	}
	return x
}

func (r *reader) when(n *sitter.Node, ks []*sitter.Node) *code.Node {
	x := r.node(code.Switch, n)
	for _, k := range ks {
		if k.Kind() == "when_subject" {
			for _, c := range kids(k) {
				if c.Kind() == "variable_declaration" {
					x.Name, _ = r.variable(c)
				} else if c.Kind() != "annotation" {
					x.X = r.expr(c)
				}
			}
			continue
		}
		if k.Kind() != "when_entry" {
			continue
		}
		c := code.Case{}
		for i := range k.ChildCount() {
			p := k.Child(i)
			switch {
			case p.Kind() == "else":
				c.Else = true
			case !p.IsNamed() || p.Kind() == "line_comment" || p.Kind() == "block_comment":
			case k.FieldNameForChild(uint32(i)) != "condition":
				c.Body = r.expr(p)
			case p.Kind() == "type_test":
				t := r.node(code.IsType, p)
				for _, u := range kids(p) {
					t.Type = typeText(r.text(u))
				}
				if hasToken(p, "!is") {
					t.Name = "!"
				}
				c.Pats = append(c.Pats, t)
			default:
				c.Pats = append(c.Pats, r.expr(p))
			}
		}
		x.Cases = append(x.Cases, c)
	}
	return x
}

var simpleName = regexp.MustCompile(`^\$([A-Za-z_][A-Za-z0-9_]*)`)

// str reads a string. The grammar leaves $name in the text, so the text is read
// from the source.
func (r *reader) str(n *sitter.Node) *code.Node {
	x := r.node(code.Str, n)
	raw := n.Kind() == "multiline_string_literal"
	quote := uint(1)
	if raw {
		quote = 3
	}
	add := func(from, to uint) {
		text := string(r.src[from:to])
		for i := 0; i < len(text); {
			if !raw && text[i] == '\\' && i+1 < len(text) {
				i += 2
				continue
			}
			if m := simpleName.FindStringSubmatch(text[i:]); m != nil {
				r.piece(x, n, text[:i], raw)
				id := r.node(code.Ident, n)
				if id.Name = m[1]; id.Name == "this" {
					id.Kind = code.This
				}
				id.Start, id.End = from+uint(i)+1, from+uint(i+len(m[0]))
				x.Kids = append(x.Kids, id)
				text, from = text[i+len(m[0]):], from+uint(i+len(m[0]))
				i = 0
				continue
			}
			i++
		}
		r.piece(x, n, text, raw)
	}
	at := n.StartByte() + quote
	end := max(at, n.EndByte()-quote)
	for _, k := range kids(n) {
		if k.Kind() != "interpolation" {
			continue
		}
		if s := k.StartByte(); s > at {
			add(at, s)
		}
		if ks := kids(k); len(ks) > 0 {
			x.Kids = append(x.Kids, r.expr(ks[0]))
		}
		at = k.EndByte()
	}
	if end > at {
		add(at, end)
	}
	return x
}

func (r *reader) piece(x *code.Node, n *sitter.Node, text string, raw bool) {
	if text == "" {
		return
	}
	t := r.node(code.Text, n)
	if t.Name = text; !raw {
		t.Name = unescape(text)
	}
	x.Kids = append(x.Kids, t)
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
		case 'b':
			b.WriteByte('\b')
		case 'u':
			if i+5 <= len(s) {
				if v, err := strconv.ParseUint(s[i+1:i+5], 16, 32); err == nil {
					b.WriteRune(rune(v))
					i += 4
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
