package swift

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// LocateClassBody finds className's declaration and returns the byte
// offset just after its class_body's opening "{", for inserting a first
// member. found is false if the type doesn't exist.
func LocateClassBody(tree *sitter.Tree, src []byte, className string) (int, bool) {
	classNode := findClassNode(tree, src, className)
	if classNode == nil {
		return 0, false
	}
	body := findChildKind(classNode, "class_body")
	if body == nil {
		return 0, false
	}
	return int(body.StartByte()) + 1, true
}

// LocateClassMethod finds className's method named methodName and
// returns the byte offset just after its body's opening "{", for
// inserting a first statement. found is false if the type or method
// doesn't exist.
func LocateClassMethod(tree *sitter.Tree, src []byte, className, methodName string) (int, bool) {
	classNode := findClassNode(tree, src, className)
	if classNode == nil {
		return 0, false
	}
	var found int
	ok := false
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if ok {
			return
		}
		if n.Kind() == "function_declaration" && declaredName(n, src) == methodName {
			if at, has := methodInsertPoint(n, src); has {
				found, ok = at, true
				return
			}
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(classNode)
	return found, ok
}

// methodInsertPoint returns where a first statement belongs inside fn:
// right after the opening brace, or after a leading `super.<method>(...)`
// call, which Swift convention keeps first (inserting before it would
// put tracking ahead of the superclass's own setup).
func methodInsertPoint(fn *sitter.Node, src []byte) (int, bool) {
	fb := findChildKind(fn, "function_body")
	if fb == nil {
		if at, has := functionBodyStart(fn); has {
			return at, true
		}
		return 0, false
	}
	if stmts := findChildKind(fb, "statements"); stmts != nil {
		if first := firstStatement(stmts); first != nil && isSuperCall(first, src) {
			return int(first.EndByte()), true
		}
	}
	return int(fb.StartByte()) + 1, true
}

func firstStatement(stmts *sitter.Node) *sitter.Node {
	for i := range stmts.ChildCount() {
		c := stmts.Child(i)
		if c.IsNamed() && c.Kind() != "comment" {
			return c
		}
	}
	return nil
}

func isSuperCall(n *sitter.Node, src []byte) bool {
	return n.Kind() == "call_expression" && strings.HasPrefix(n.Utf8Text(src), "super.")
}

// functionBodyStart returns the byte offset just after a function's
// opening brace. tree-sitter-swift wraps the body in function_body, but
// a protocol requirement or a declaration without a body has none.
func functionBodyStart(fn *sitter.Node) (int, bool) {
	if fb := findChildKind(fn, "function_body"); fb != nil {
		return int(fb.StartByte()) + 1, true
	}
	for i := range fn.ChildCount() {
		c := fn.Child(i)
		if c.Kind() == "{" {
			return int(c.EndByte()), true
		}
	}
	return 0, false
}

// LocateWindowGroupContent returns the byte offset just before the
// closing brace of a SwiftUI `WindowGroup { ... }` closure, so a view
// modifier can be appended to the root view. found is false when there
// is no WindowGroup call, or its content ends in a branch or another
// statement, which takes no modifier.
func LocateWindowGroupContent(tree *sitter.Tree, src []byte) (int, bool) {
	var found int
	ok := false
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if ok {
			return
		}
		if n.Kind() == "call_expression" {
			if callee := n.Child(0); callee != nil && callee.Utf8Text(src) == "WindowGroup" {
				if suffix := findChildKind(n, "call_suffix"); suffix != nil {
					if lam := findChildKind(suffix, "lambda_literal"); lam != nil {
						// Right after the root view expression, so a
						// modifier chain appends cleanly.
						if last := lastExpression(lam); last != nil && !strings.HasSuffix(last.Kind(), "_statement") {
							found, ok = int(last.EndByte()), true
							return
						}
					}
				}
			}
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(tree.RootNode())
	return found, ok
}

// InType reports whether offset is inside the declaration of the type name.
func InType(tree *sitter.Tree, src []byte, name string, offset int) bool {
	n := findClassNode(tree, src, name)
	return n != nil && int(n.StartByte()) <= offset && offset <= int(n.EndByte())
}

// lastExpression returns the end-most expression of a closure body.
// A closure body is a single `statements` node that also spans the
// trailing whitespace up to the closing brace, so it descends one level
// to reach the final statement's real end.
func lastExpression(lam *sitter.Node) *sitter.Node {
	last := lastNamedNonComment(lam)
	if last != nil && last.Kind() == "statements" {
		if inner := lastNamedNonComment(last); inner != nil {
			return inner
		}
	}
	return last
}

func lastNamedNonComment(n *sitter.Node) *sitter.Node {
	var last *sitter.Node
	for i := range n.ChildCount() {
		c := n.Child(i)
		if !c.IsNamed() || c.Kind() == "comment" {
			continue
		}
		last = c
	}
	return last
}

// LocateClassInitializer finds className's `init` declaration and returns
// the byte offset for its first statement. Swift's initializers parse as
// init_declaration, not function_declaration, so LocateClassMethod can't
// see them.
func LocateClassInitializer(tree *sitter.Tree, src []byte, className string) (int, bool) {
	classNode := findClassNode(tree, src, className)
	if classNode == nil {
		return 0, false
	}
	body := findChildKind(classNode, "class_body")
	if body == nil {
		return 0, false
	}
	for _, c := range namedChildren(body) {
		if c.Kind() != "init_declaration" {
			continue
		}
		if at, ok := methodInsertPoint(c, src); ok {
			return at, true
		}
	}
	return 0, false
}

// AppEntryPoint returns the type that should host the init call: the
// @main App type (a type whose supertypes include App), or failing that
// the app delegate. found is false when neither exists.
func AppEntryPoint(classes []ClassInfo) (ClassInfo, bool) {
	for _, c := range classes {
		for _, s := range c.Supertypes {
			if s == "App" {
				return c, true
			}
		}
	}
	for _, c := range classes {
		for _, s := range c.Supertypes {
			if s == "UIApplicationDelegate" {
				return c, true
			}
		}
	}
	return ClassInfo{}, false
}

func findClassNode(tree *sitter.Tree, src []byte, className string) *sitter.Node {
	var found *sitter.Node
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if found != nil {
			return
		}
		if n.Kind() == "class_declaration" && declaredName(n, src) == className {
			found = n
			return
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(tree.RootNode())
	return found
}

// LocateImport says how to make a file import module: present is true when a
// top-level import of it (or of one of its submodules, or with an attribute such
// as @testable or a kind such as `import struct`) is already there. Otherwise
// at and snippet place `import module` after the file's last top-level import —
// or, in a file with none, above its first declaration and below any header
// comment.
//
// Only imports outside any #if block count, both as "already imported" and as
// the place to insert after. tree-sitter gives #if/#elseif/#else/#endif as flat
// sibling directives, so an import that follows `#if !targetEnvironment(...)`
// is conditional even though it is a top-level node: inserting after it would
// put the new import inside the block, and a configuration the condition
// excludes would compile the init call without its module.
func LocateImport(tree *sitter.Tree, src []byte, module string) (at int, snippet string, present bool) {
	root := tree.RootNode()
	var last, firstDecl *sitter.Node
	depth := 0
	for i := range root.ChildCount() {
		c := root.Child(i)
		switch k := c.Kind(); {
		case k == "directive":
			text := strings.TrimSpace(c.Utf8Text(src))
			switch {
			case strings.HasPrefix(text, "#if"):
				if depth == 0 && firstDecl == nil {
					firstDecl = c
				}
				depth++
			case strings.HasPrefix(text, "#endif") && depth > 0:
				depth--
			}
			continue
		case k == "comment" || k == "multiline_comment":
			continue
		case k == "import_declaration" && depth == 0:
			if importedModule(c.Utf8Text(src)) == module {
				return 0, "", true
			}
			last = c
		}
		if depth == 0 && firstDecl == nil {
			firstDecl = c
		}
	}
	if last != nil {
		return int(last.EndByte()), "\nimport " + module, false
	}
	if firstDecl != nil {
		return int(firstDecl.StartByte()), "import " + module + "\n\n", false
	}
	return len(src), "import " + module + "\n", false
}

// importKinds are the declaration kinds `import` can name before the path, as in
// `import struct Foundation.Date`.
var importKinds = map[string]bool{
	"typealias": true, "struct": true, "class": true, "enum": true,
	"protocol": true, "let": true, "var": true, "func": true,
}

// importedModule returns the top-level module an import declaration names, or ""
// when the text is not one.
func importedModule(decl string) string {
	fields := strings.Fields(decl)
	i := 0
	for i < len(fields) && strings.HasPrefix(fields[i], "@") {
		i++ // @testable, @_exported, @preconcurrency, ...
	}
	for i < len(fields) && fields[i] != "import" {
		i++ // access modifiers: public import, internal import
	}
	i++
	if i < len(fields) && importKinds[fields[i]] {
		i++
	}
	if i >= len(fields) {
		return ""
	}
	module, _, _ := strings.Cut(fields[i], ".")
	return module
}

// LocateViewBodyEnd returns the byte offset just after the view expression a
// SwiftUI type's body returns, so a view modifier can be appended to it.
//
// The body may declare local values first (`@Bindable var x = x`), and its
// modifier chain may hold #if blocks (`#if !os(visionOS) .background(...)
// #endif`), which tree-sitter splits into several statements: those still make
// one view, and the modifier goes after the last piece — after an #endif is
// valid Swift. It declines (found false) when the body is anything else —
// several views, an if/switch at the top — because a modifier appended there
// would attach to the wrong thing or not compile.
func LocateViewBodyEnd(tree *sitter.Tree, src []byte, typeName string) (int, bool) {
	classNode := findClassNode(tree, src, typeName)
	if classNode == nil {
		return 0, false
	}
	body := viewBody(classNode, src)
	if body == nil {
		return 0, false
	}
	return viewBodyEnd(body, src)
}

func viewBodyEnd(body *sitter.Node, src []byte) (int, bool) {
	stmts := findChildKind(body, "statements")
	if stmts == nil {
		return 0, false
	}
	parts := namedChildren(stmts)
	// Local declarations before the view.
	for len(parts) > 0 && parts[0].Kind() == "property_declaration" {
		parts = parts[1:]
	}
	if len(parts) == 0 {
		return 0, false
	}
	switch parts[0].Kind() {
	case "call_expression", "navigation_expression", "simple_identifier":
	default:
		return 0, false
	}
	// Everything after the head has to continue its chain.
	for _, p := range parts[1:] {
		text := strings.TrimSpace(p.Utf8Text(src))
		continues := strings.HasPrefix(text, "#if") || strings.HasPrefix(text, "#else") ||
			strings.HasPrefix(text, "#endif") || strings.HasPrefix(text, ".")
		if !continues {
			return 0, false
		}
		switch p.Kind() {
		case "call_expression", "navigation_expression", "directive":
		default:
			return 0, false
		}
	}
	return int(parts[len(parts)-1].EndByte()), true
}

// IndentUnit returns the file's indentation step: a tab when its lines are
// indented with tabs, otherwise two or four spaces, whichever the file uses.
// Code the CLI inserts follows it, so a reviewed diff needs no reformatting.
func IndentUnit(src []byte) string {
	tabs, two, four := 0, 0, 0
	for _, line := range strings.Split(string(src), "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		lead := line[:len(line)-len(trimmed)]
		switch {
		case lead == "":
		case strings.HasPrefix(lead, "\t"):
			tabs++
		case len(lead)%4 == 0:
			four++
		case len(lead)%2 == 0:
			two++
		}
	}
	switch {
	case tabs > two+four:
		return "\t"
	case two > 0:
		return "  "
	default:
		return "    "
	}
}

// LineIndent returns the leading whitespace of the line holding offset.
func LineIndent(src []byte, offset int) string {
	if offset > len(src) {
		offset = len(src)
	}
	start := strings.LastIndexByte(string(src[:offset]), '\n') + 1
	end := start
	for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
		end++
	}
	return string(src[start:end])
}

// ModifierIndent is the indentation for a view modifier appended at offset,
// the end of a view expression: the same as the expression's last line when
// that line is already a modifier (`.padding()`) or closes one that is spread
// over lines (`.task {`), one step deeper than it otherwise.
func ModifierIndent(src []byte, offset int) string {
	if offset > len(src) {
		offset = len(src)
	}
	start := strings.LastIndexByte(string(src[:offset]), '\n') + 1
	line := strings.TrimLeft(string(src[start:offset]), " \t")
	indent := LineIndent(src, offset)
	if strings.HasPrefix(line, ".") || strings.HasPrefix(line, "#endif") || strings.HasPrefix(line, "}") && closesModifier(string(src[:start]), indent) {
		return indent
	}
	return indent + IndentUnit(src)
}

// closesModifier reports whether the block that ends below above, at indent, was
// opened by a modifier: the last line of above at that indent is one.
func closesModifier(above, indent string) bool {
	lines := strings.Split(strings.TrimSuffix(above, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		rest, ok := strings.CutPrefix(lines[i], indent)
		if !ok || rest == "" || strings.ContainsAny(rest[:1], " \t}#/") {
			continue
		}
		return rest[0] == '.'
	}
	return false
}
