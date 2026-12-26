package dart

import (
	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
)

// StringConstants returns the file's constant strings: a top-level
// `const x = '...'` (or `final`) as "x", and a class's `static const x =
// '...'` (or `static final`) as "Class.x". Only plain string literals count:
// an interpolated or non-string initializer isn't a constant name.
func StringConstants(tree *sitter.Tree, src []byte) map[string]string {
	out := map[string]string{}
	lr := LiteralReader{}
	add := func(list *sitter.Node, prefix string) {
		for _, decl := range namedChildren(list) {
			if decl.Kind() != "static_final_declaration" {
				continue
			}
			named := namedChildren(decl)
			if len(named) != 2 || named[0].Kind() != "identifier" {
				continue
			}
			if v, ok := lr.StringLiteral(named[1], src); ok {
				out[prefix+named[0].Utf8Text(src)] = v
			}
		}
	}
	root := tree.RootNode()
	children := namedChildren(root)
	for i, c := range children {
		switch c.Kind() {
		case "static_final_declaration_list":
			// A top-level declaration: `const`/`final` is its previous
			// sibling, or the one before when a type is given
			// (`const String x = ...`).
			for j := i - 1; j >= 0 && j >= i-2; j-- {
				if k := children[j].Kind(); k == "const_builtin" || k == "final_builtin" {
					add(c, "")
					break
				}
			}
		case "class_definition":
			name := c.ChildByFieldName("name")
			body := findChildKind(c, "class_body")
			if name == nil || body == nil {
				continue
			}
			for _, d := range namedChildren(body) {
				if d.Kind() != "declaration" || !hasStaticKeyword(d, src) {
					continue
				}
				if list := findChildKind(d, "static_final_declaration_list"); list != nil {
					add(list, name.Utf8Text(src)+".")
				}
			}
		}
	}
	return out
}

func hasStaticKeyword(decl *sitter.Node, src []byte) bool {
	for i := range decl.ChildCount() {
		if decl.Child(i).Utf8Text(src) == "static" {
			return true
		}
	}
	return false
}

// Param is one formal parameter of a function or method.
type Param struct {
	Name  string
	Named bool // declared inside {...}: passed by name
}

// FunctionParams returns the parameters of each top-level function ("fn") and
// method ("Class.method"), keyed the way call sites' Enclosing names them.
func FunctionParams(tree *sitter.Tree, src []byte) map[string][]Param {
	out := map[string][]Param{}
	read := func(sig *sitter.Node) (string, []Param) {
		name := sig.ChildByFieldName("name")
		list := findChildKind(sig, "formal_parameter_list")
		if name == nil || list == nil {
			return "", nil
		}
		var params []Param
		var collect func(n *sitter.Node, named bool)
		collect = func(n *sitter.Node, named bool) {
			for _, p := range namedChildren(n) {
				switch p.Kind() {
				case "formal_parameter":
					if id := lastIdentifier(p, src); id != "" {
						params = append(params, Param{Name: id, Named: named})
					}
				case "optional_formal_parameters":
					collect(p, len(p.Utf8Text(src)) > 0 && p.Utf8Text(src)[0] == '{')
				}
			}
		}
		collect(list, false)
		return name.Utf8Text(src), params
	}
	for _, c := range namedChildren(tree.RootNode()) {
		switch c.Kind() {
		case "function_signature":
			if name, params := read(c); name != "" {
				out[name] = params
			}
		case "class_definition":
			cls := c.ChildByFieldName("name")
			body := findChildKind(c, "class_body")
			if cls == nil || body == nil {
				continue
			}
			for _, m := range namedChildren(body) {
				if m.Kind() != "method_signature" {
					continue
				}
				if sig := findChildKind(m, "function_signature"); sig != nil {
					if name, params := read(sig); name != "" {
						out[cls.Utf8Text(src)+"."+name] = params
					}
				}
			}
		}
	}
	return out
}

func lastIdentifier(n *sitter.Node, src []byte) string {
	named := namedChildren(n)
	for i := len(named) - 1; i >= 0; i-- {
		if named[i].Kind() == "identifier" {
			return named[i].Utf8Text(src)
		}
	}
	return ""
}

// SuperCall is one constructor's `: super(...)` initializer.
type SuperCall struct {
	Class      string
	Superclass string
	Params     []Param       // the constructor's own parameters
	Args       []extract.Arg // the arguments it passes to super
	Line       int
}

// SuperCalls returns every constructor in the file that calls its superclass
// constructor with arguments, including a primary constructor's `this :
// super(...)` part, for following names that subclasses pass up.
func SuperCalls(tree *sitter.Tree, src []byte) []SuperCall {
	var out []SuperCall
	for _, c := range namedChildren(tree.RootNode()) {
		if c.Kind() != "class_definition" {
			continue
		}
		name := c.ChildByFieldName("name")
		superNode := c.ChildByFieldName("superclass")
		body := findChildKind(c, "class_body")
		if name == nil || superNode == nil || body == nil {
			continue
		}
		superType := findChildKind(superNode, "type_identifier")
		if superType == nil {
			continue
		}
		for _, d := range namedChildren(body) {
			// A constructor with a { } body is a method_signature.
			if d.Kind() != "declaration" && d.Kind() != "method_signature" {
				continue
			}
			sig := findChildKind(d, "constructor_signature")
			if sig == nil {
				sig = findChildKind(d, "constant_constructor_signature")
			}
			inits := findChildKind(d, "initializers")
			if part := findChildKind(d, "primary_constructor_body_signature"); part != nil {
				// `this : super(...)`: the parameters are in the class header.
				sig = findChildKind(c, "primary_constructor")
				inits = findChildKind(part, "initializers")
			}
			if sig == nil || inits == nil {
				continue
			}
			for _, e := range namedChildren(inits) {
				if e.Kind() != "initializer_list_entry" || findChildKind(e, "super") == nil {
					continue
				}
				args := findChildKind(e, "arguments")
				if args == nil {
					continue
				}
				sc := SuperCall{
					Class: name.Utf8Text(src), Superclass: superType.Utf8Text(src),
					Args: resolveArgs(args, src), Line: int(e.StartPosition().Row) + 1,
				}
				if list := findChildKind(sig, "formal_parameter_list"); list != nil {
					sc.Params = paramsOf(list, src)
				}
				out = append(out, sc)
			}
		}
	}
	return out
}

func paramsOf(list *sitter.Node, src []byte) []Param {
	var params []Param
	var collect func(n *sitter.Node, named bool)
	collect = func(n *sitter.Node, named bool) {
		for _, p := range namedChildren(n) {
			switch p.Kind() {
			case "formal_parameter":
				if id := lastIdentifier(p, src); id != "" {
					params = append(params, Param{Name: id, Named: named})
				}
			case "optional_formal_parameters":
				t := p.Utf8Text(src)
				collect(p, len(t) > 0 && t[0] == '{')
			}
		}
	}
	collect(list, false)
	return params
}
