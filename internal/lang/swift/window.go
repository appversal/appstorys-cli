package swift

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// KeyWindow is a makeKeyAndVisible() call, which puts a UIKit window on screen.
type KeyWindow struct {
	Line int
	// End is where a statement that follows the call goes: the end of the call,
	// or of the comment on its line.
	End int
	// Launch is true in the method that sets up the app's window: a scene
	// delegate's scene(_:willConnectTo:options:), or an app delegate's
	// application(_:didFinishLaunchingWithOptions:).
	Launch bool
	// Safe is true when a statement can follow: the call runs in the method
	// itself, not in a closure, and has its line to itself.
	Safe bool
}

// KeyWindows returns the file's makeKeyAndVisible() calls.
func KeyWindows(tree *sitter.Tree, src []byte) []KeyWindow {
	var out []KeyWindow
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if n.Kind() == "call_expression" {
			if c := readCall(n, src); c.name == "makeKeyAndVisible" && c.recv != nil {
				out = append(out, keyWindow(n, src))
			}
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(tree.RootNode())
	return out
}

func keyWindow(n *sitter.Node, src []byte) KeyWindow {
	w := KeyWindow{Line: int(n.EndPosition().Row) + 1, End: int(n.EndByte())}
	rest, _, _ := strings.Cut(string(src[w.End:]), "\n")
	w.Safe = n.Parent() != nil && n.Parent().Kind() == "statements"
	switch text := strings.TrimSpace(rest); {
	case strings.HasPrefix(text, "//"):
		w.End += len(strings.TrimRight(rest, " \t\r"))
	case text != "":
		w.Safe = false
	}
	for cur := n.Parent(); cur != nil; cur = cur.Parent() {
		switch cur.Kind() {
		case "lambda_literal":
			w.Safe = false
		case "function_declaration":
			label := map[string]string{"scene": "willConnectTo", "application": "didFinishLaunchingWithOptions"}[declaredName(cur, src)]
			for _, p := range namedChildren(cur) {
				if label != "" && p.Kind() == "parameter" && strings.HasPrefix(p.Utf8Text(src), label) {
					w.Launch = true
				}
			}
			return w
		case "class_declaration":
			return w
		}
	}
	return w
}
