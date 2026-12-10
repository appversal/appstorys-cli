package swift

import sitter "github.com/tree-sitter/go-tree-sitter"

// ClassInfo is one class/struct/enum declaration, with just enough
// structure for doctor's checks: which types extend the AppStorys entry
// points (the @main App, a UIViewController subclass) or the SDK's own
// views.
type ClassInfo struct {
	Name       string
	Supertypes []string // simple names only, e.g. "App", "UIViewController"
	File       string
	Line       int
}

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
	ci := ClassInfo{Name: name, File: file, Line: int(pos.Row) + 1}

	for _, spec := range namedChildren(n) {
		if spec.Kind() != "inheritance_specifier" {
			continue
		}
		if t := lastTypeName(spec, src); t != "" {
			ci.Supertypes = append(ci.Supertypes, t)
		}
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
