package dart

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// LocateClassBody returns the byte offset right after className's
// class_body's opening "{", for inserting a new member.
func LocateClassBody(tree *sitter.Tree, src []byte, className string) (insertAt int, found bool) {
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
// returns the byte offset right after its block body's opening "{", for
// inserting a first statement. found is false if the class or method
// doesn't exist, or the method has no block body (an arrow "=>" method
// like createState() can't host an inserted statement this way).
//
// This grammar splits a method into two sibling nodes within class_body
// — method_signature (with the name) and a separate function_body (the
// block) — rather than nesting the body inside the signature, the same
// split internal/lang/dart's own enclosingName already accounts for at
// the call-site level; this is the class-body-level counterpart.
func LocateClassMethod(tree *sitter.Tree, src []byte, className, methodName string) (insertAt int, found bool) {
	classNode := findClassNode(tree, src, className)
	if classNode == nil {
		return 0, false
	}
	body := findChildKind(classNode, "class_body")
	if body == nil {
		return 0, false
	}

	pendingName := ""
	for _, child := range namedChildren(body) {
		switch child.Kind() {
		case "method_signature":
			pendingName = methodSignatureName(child, src)
		case "function_body":
			if pendingName == methodName {
				if block := findChildKind(child, "block"); block != nil {
					return int(block.StartByte()) + 1, true
				}
				return 0, false
			}
			pendingName = ""
		}
	}
	return 0, false
}

// LocateTopLevelFunction finds a top-level function (e.g. main) by name
// and returns the byte offset right after its block body's opening
// "{". Top-level functions have the same signature/body sibling split
// as class methods, just directly under the source file's root instead
// of a class_body.
func LocateTopLevelFunction(tree *sitter.Tree, src []byte, name string) (insertAt int, found bool) {
	pendingName := ""
	for _, child := range namedChildren(tree.RootNode()) {
		switch child.Kind() {
		case "function_signature":
			if n := child.ChildByFieldName("name"); n != nil {
				pendingName = n.Utf8Text(src)
			}
		case "function_body":
			if pendingName == name {
				if block := findChildKind(child, "block"); block != nil {
					return int(block.StartByte()) + 1, true
				}
				return 0, false
			}
			pendingName = ""
		}
	}
	return 0, false
}

func methodSignatureName(methodSig *sitter.Node, src []byte) string {
	fnSig := findChildKind(methodSig, "function_signature")
	if fnSig == nil {
		return ""
	}
	if name := fnSig.ChildByFieldName("name"); name != nil {
		return name.Utf8Text(src)
	}
	return ""
}

// LocateImport reports where a new `import 'uri';` directive goes and whether
// uri is already imported. The insert point is the end of the file's last
// directive (import, export, part or library); with no directive it is the
// start of the file. snippet is the directive text to insert there, with the
// line breaks that position needs.
func LocateImport(tree *sitter.Tree, src []byte, uri string) (insertAt int, snippet string, present bool) {
	directive := "import '" + uri + "';"
	last := -1
	for _, child := range namedChildren(tree.RootNode()) {
		switch child.Kind() {
		case "import_or_export":
			if imp := findChildKind(child, "library_import"); imp != nil {
				if u := firstDescendantKind(imp, "configurable_uri"); u != nil && unquoteDart(u.Utf8Text(src)) == uri {
					return 0, "", true
				}
			}
			last = int(child.EndByte())
		case "library_name", "part_directive", "part_of_directive":
			last = int(child.EndByte())
		}
	}
	if last < 0 {
		return 0, directive + "\n\n", false
	}
	return last, "\n" + directive, false
}

// LocateMainStatementAfter returns where a new statement goes in the top-level
// function name: right after its first top-level statement whose text contains
// marker (a statement or a variable declaration), or, with no such statement,
// right after the body's opening "{". indent is the indentation of the
// statement it follows, or of the body's first statement ("  " for an empty
// body).
func LocateMainStatementAfter(tree *sitter.Tree, src []byte, name, marker string) (insertAt int, indent string, found bool) {
	block := topLevelFunctionBlock(tree, src, name)
	if block == nil {
		return 0, "", false
	}
	indent = "  "
	stmts := namedChildren(block)
	for i, st := range stmts {
		if i == 0 {
			indent = lineIndentAt(src, int(st.StartByte()))
		}
		if st.Kind() == "comment" {
			continue
		}
		if marker != "" && strings.Contains(st.Utf8Text(src), marker) {
			return int(st.EndByte()), lineIndentAt(src, int(st.StartByte())), true
		}
	}
	return int(block.StartByte()) + 1, indent, true
}

func topLevelFunctionBlock(tree *sitter.Tree, src []byte, name string) *sitter.Node {
	pendingName := ""
	for _, child := range namedChildren(tree.RootNode()) {
		switch child.Kind() {
		case "function_signature":
			if n := child.ChildByFieldName("name"); n != nil {
				pendingName = n.Utf8Text(src)
			}
		case "function_body":
			if pendingName == name {
				return findChildKind(child, "block")
			}
			pendingName = ""
		}
	}
	return nil
}

func firstDescendantKind(n *sitter.Node, kind string) *sitter.Node {
	if n.Kind() == kind {
		return n
	}
	for i := range n.NamedChildCount() {
		if d := firstDescendantKind(n.NamedChild(i), kind); d != nil {
			return d
		}
	}
	return nil
}

func unquoteDart(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// lineIndentAt returns the spaces and tabs that start the line holding offset.
func lineIndentAt(src []byte, offset int) string {
	start := offset
	for start > 0 && src[start-1] != '\n' {
		start--
	}
	end := start
	for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
		end++
	}
	return string(src[start:end])
}

// ImportURIs returns the URIs of the file's import directives, as written.
func ImportURIs(tree *sitter.Tree, src []byte) []string {
	var uris []string
	for _, child := range namedChildren(tree.RootNode()) {
		if child.Kind() != "import_or_export" {
			continue
		}
		if imp := findChildKind(child, "library_import"); imp != nil {
			if u := firstDescendantKind(imp, "configurable_uri"); u != nil {
				uris = append(uris, unquoteDart(u.Utf8Text(src)))
			}
		}
	}
	return uris
}

// FunctionBlock returns the body block of a top-level function ("bootstrap")
// or a method ("AppBootstrap.run").
func FunctionBlock(tree *sitter.Tree, src []byte, key string) *sitter.Node {
	cls, method, isMethod := strings.Cut(key, ".")
	if !isMethod {
		return topLevelFunctionBlock(tree, src, key)
	}
	node := findClassNode(tree, src, cls)
	if node == nil {
		return nil
	}
	body := findChildKind(node, "class_body")
	if body == nil {
		return nil
	}
	members := namedChildren(body)
	for i, m := range members {
		if m.Kind() == "method_signature" && methodSignatureName(m, src) == method && i+1 < len(members) && members[i+1].Kind() == "function_body" {
			return findChildKind(members[i+1], "block")
		}
	}
	return nil
}

// LocateInitPoint finds where an init call goes in function key: right after
// the first statement match accepts, searched depth-first so a statement
// inside a closure (runZonedGuarded(() async { ...ensureInitialized(); }))
// wins over the statement that contains the closure. With no such statement
// it is the start of a runZonedGuarded closure in the function (so the call
// runs in the app's zone), else the start of the function. indent is the
// indentation of the statement it follows or precedes.
func LocateInitPoint(tree *sitter.Tree, src []byte, key string, match func(stmt string) bool) (insertAt int, indent string, found bool) {
	block := FunctionBlock(tree, src, key)
	if block == nil {
		return 0, "", false
	}
	var search func(b *sitter.Node) (int, string, bool)
	search = func(b *sitter.Node) (int, string, bool) {
		for _, st := range namedChildren(b) {
			if st.Kind() == "comment" {
				continue
			}
			for _, inner := range nestedBlocks(st) {
				if at, ind, ok := search(inner); ok {
					return at, ind, true
				}
			}
			if match != nil && match(st.Utf8Text(src)) {
				return int(st.EndByte()), lineIndentAt(src, int(st.StartByte())), true
			}
		}
		return 0, "", false
	}
	if at, ind, ok := search(block); ok {
		return at, ind, true
	}
	start := block
	for _, st := range namedChildren(block) {
		if strings.Contains(st.Utf8Text(src), "runZonedGuarded") {
			if inner := nestedBlocks(st); len(inner) > 0 {
				start = inner[0]
			}
			break
		}
	}
	indent = "  "
	if first := namedChildren(start); len(first) > 0 {
		indent = lineIndentAt(src, int(first[0].StartByte()))
	} else if start != block {
		indent = lineIndentAt(src, int(start.StartByte())) + "  "
	}
	return int(start.StartByte()) + 1, indent, true
}

// nestedBlocks returns the blocks directly nested in n (closure bodies),
// not those nested inside them.
func nestedBlocks(n *sitter.Node) []*sitter.Node {
	var out []*sitter.Node
	var walk func(x *sitter.Node)
	walk = func(x *sitter.Node) {
		for _, c := range namedChildren(x) {
			if c.Kind() == "block" {
				out = append(out, c)
				continue
			}
			walk(c)
		}
	}
	walk(n)
	return out
}
