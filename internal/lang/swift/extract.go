package swift

import (
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
)

// Extract walks tree and returns every call_expression as a CallExpr,
// matching the shape internal/lang/kotlin produces so internal/extract's
// matcher is unchanged.
//
// Swift's grammar expresses a call as
//
//	call_expression
//	  <callee>            simple_identifier | navigation_expression | call_expression
//	  call_suffix
//	    value_arguments   ( value_argument, ... )
//
// and a member access as a left-nested navigation_expression whose right
// child is a navigation_suffix holding the member identifier. That is
// close enough to Kotlin's call_expression/navigation_expression pair
// that resolveParts is a direct analogue.
func Extract(tree *sitter.Tree, src []byte) []extract.CallExpr {
	var calls []extract.CallExpr
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if n.Kind() == "call_expression" {
			if ce, ok := buildCallExpr(n, src); ok {
				calls = append(calls, ce)
			}
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(tree.RootNode())
	return calls
}

func buildCallExpr(n *sitter.Node, src []byte) (extract.CallExpr, bool) {
	if n.ChildCount() == 0 {
		return extract.CallExpr{}, false
	}
	parts := resolveParts(n.Child(0), src)
	if parts == nil {
		return extract.CallExpr{}, false
	}
	var args []extract.Arg
	// call_suffix may hold both value_arguments and a trailing
	// lambda_literal (`trackScreen("Home") { campaigns in ... }`).
	if suffix := findChildKind(n, "call_suffix"); suffix != nil {
		if va := findChildKind(suffix, "value_arguments"); va != nil {
			args = resolveArgs(va, src)
		}
	}
	name, isType := enclosingName(n, src)
	return extract.CallExpr{
		Parts:           parts,
		Args:            args,
		Node:            n,
		Enclosing:       name,
		EnclosingIsType: isType,
	}, true
}

// resolveParts turns a callee expression into a dot-separated identifier
// chain, dropping any call parens along the way, so
// `AppStorys.shared.trackScreen` and `AppStorys.trackScreen` resolve their
// receiver prefix the same way.
func resolveParts(n *sitter.Node, src []byte) []string {
	switch n.Kind() {
	case "simple_identifier":
		return []string{n.Utf8Text(src)}
	case "navigation_suffix":
		// children: "." (unnamed) + simple_identifier (named)
		named := namedChildren(n)
		if len(named) != 1 {
			return nil
		}
		return resolveParts(named[0], src)
	case "navigation_expression":
		named := namedChildren(n)
		if len(named) != 2 {
			return nil
		}
		receiver := resolveParts(named[0], src)
		member := resolveParts(named[1], src)
		if receiver == nil || member == nil {
			return nil
		}
		return append(receiver, member...)
	case "call_expression":
		if n.ChildCount() == 0 {
			return nil
		}
		return resolveParts(n.Child(0), src)
	case "directive":
		// A modifier chain can hold #if blocks (`#endif .trackAppStorysScreen("x")`),
		// and tree-sitter makes the directive the receiver of the member that
		// follows it. The real receiver is the view the chain started from, which
		// a wildcard symbol (`*.trackAppStorysScreen`) matches whatever it is.
		return []string{"#if-chain"}
	default:
		return nil
	}
}

func resolveArgs(n *sitter.Node, src []byte) []extract.Arg {
	var args []extract.Arg
	for _, va := range namedChildren(n) {
		if va.Kind() != "value_argument" {
			continue
		}
		// A comment can stand between the label and the value.
		named := slices.DeleteFunc(namedChildren(va), comment)
		switch len(named) {
		case 1:
			// Positional: the value alone. Swift's unlabelled first
			// parameter (`_ screenName:`) lands here.
			args = append(args, extract.Arg{Node: named[0]})
		case 2:
			// Labelled: value_argument_label + value.
			args = append(args, extract.Arg{Name: labelName(named[0], src), Node: named[1]})
		}
	}
	return args
}

// labelName reads the identifier out of a value_argument_label, whose
// text otherwise includes the trailing colon.
func labelName(n *sitter.Node, src []byte) string {
	for _, c := range namedChildren(n) {
		if c.Kind() == "simple_identifier" {
			return c.Utf8Text(src)
		}
	}
	return strings.TrimSuffix(n.Utf8Text(src), ":")
}

// enclosingName returns the nearest enclosing declaration as a display name,
// and whether that name is a type. A bare name is ambiguous — a free function
// and a call in a type that is in none of its functions both produce one — so
// the caller is told which it is rather than left to guess from the name.
func enclosingName(n *sitter.Node, src []byte) (string, bool) {
	var funcName, typeName string
	for cur := n.Parent(); cur != nil; cur = cur.Parent() {
		switch cur.Kind() {
		case "function_declaration", "init_declaration":
			if funcName == "" {
				funcName = declaredName(cur, src)
			}
		case "class_declaration", "protocol_declaration", "extension_declaration":
			if typeName == "" {
				typeName = declaredName(cur, src)
			}
		}
	}
	switch {
	case typeName != "" && funcName != "":
		return typeName + "." + funcName, false
	case funcName != "":
		return funcName, false
	default:
		return typeName, typeName != ""
	}
}

// declaredName reads a declaration's name. tree-sitter-swift names
// classes, structs and enums with type_identifier (they all parse as
// class_declaration) and functions with simple_identifier.
func declaredName(n *sitter.Node, src []byte) string {
	if f := n.ChildByFieldName("name"); f != nil {
		return f.Utf8Text(src)
	}
	for _, c := range namedChildren(n) {
		switch c.Kind() {
		case "type_identifier", "simple_identifier":
			return c.Utf8Text(src)
		}
	}
	return ""
}

// namedChildren returns n's named children, skipping comments. A comment
// between a receiver and its `.` is a named child of the enclosing
// navigation_expression (e.g. `Text("x")  // note` then `.tag("id")`), so
// leaving comments in shifts every positional read — argument counts,
// dictionary key/value alternation, and the receiver/suffix pair.
func namedChildren(n *sitter.Node) []*sitter.Node {
	var out []*sitter.Node
	for i := range n.ChildCount() {
		c := n.Child(i)
		if c.IsNamed() && c.Kind() != "comment" {
			out = append(out, c)
		}
	}
	return out
}

func findChildKind(n *sitter.Node, kind string) *sitter.Node {
	for i := range n.ChildCount() {
		if c := n.Child(i); c.Kind() == kind {
			return c
		}
	}
	return nil
}

// LiteralReader implements extract.LiteralReader for Swift.
type LiteralReader struct{}

// stringKinds are the literal nodes whose text is a plain string. Each
// holds exactly one named text child when it is a plain literal, none
// when empty, and interpolation nodes when it is not extractable.
var stringKinds = map[string]string{
	"line_string_literal":       "line_str_text",
	"multi_line_string_literal": "multi_line_str_text",
	"raw_string_literal":        "raw_str_end_part",
}

func (LiteralReader) StringLiteral(n *sitter.Node, src []byte) (string, bool) {
	if n == nil {
		return "", false
	}
	textKind, ok := stringKinds[n.Kind()]
	if !ok {
		return "", false
	}
	named := namedChildren(n)
	if len(named) == 0 {
		return "", true // ""
	}
	if len(named) == 1 && named[0].Kind() == textKind {
		text := named[0].Utf8Text(src)
		if n.Kind() == "raw_string_literal" {
			// raw_str_end_part keeps its delimiters: #"Home"#, and a
			// raw string may use several #s.
			text = strings.TrimSpace(text)
			if i := strings.Index(text, `"`); i >= 0 {
				text = text[i+1:]
			}
			if i := strings.LastIndex(text, `"`); i >= 0 {
				text = text[:i]
			}
		}
		return text, true
	}
	// Interpolation (`"Home \(id)"`) — not a plain literal.
	return "", false
}

func (LiteralReader) PropType(n *sitter.Node) extract.PropType {
	if n == nil {
		return extract.PropDynamic
	}
	switch n.Kind() {
	case "line_string_literal", "multi_line_string_literal", "raw_string_literal":
		return extract.PropString
	case "boolean_literal", "true", "false":
		return extract.PropBool
	case "integer_literal", "real_literal", "hex_literal", "oct_literal", "bin_literal":
		return extract.PropNumber
	default:
		return extract.PropDynamic
	}
}

// MapEntries reads a Swift dictionary literal `[key: value, ...]`, whose
// named children alternate key and value.
func (lr LiteralReader) MapEntries(n *sitter.Node, src []byte) []extract.MapEntry {
	if n == nil || n.Kind() != "dictionary_literal" {
		return nil
	}
	named := namedChildren(n)
	var entries []extract.MapEntry
	for i := 0; i+1 < len(named); i += 2 {
		key, ok := lr.StringLiteral(named[i], src)
		if !ok {
			continue
		}
		entries = append(entries, extract.MapEntry{Key: key, Value: named[i+1]})
	}
	return entries
}

// ListLiteral reads a Swift array literal `[a, b]`. Android's positions
// list is a listOf(...) call; Swift's is an array literal.
func (lr LiteralReader) ListLiteral(n *sitter.Node, src []byte) []string {
	if n == nil || n.Kind() != "array_literal" {
		return nil
	}
	var items []string
	for _, c := range namedChildren(n) {
		if text, ok := lr.StringLiteral(c, src); ok {
			items = append(items, text)
		}
	}
	return items
}
