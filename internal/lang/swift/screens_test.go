package swift

import (
	"strings"
	"testing"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// A View is a screen by what its body calls, not by text that looks like it.
func TestSwiftUIScreenBy(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"a container":              {"NavigationStack {\n List { }\n}", "its body has a NavigationStack (line 3)"},
		"with a path":              {"NavigationStack(path: $path) { List { } }", "its body has a NavigationStack (line 3)"},
		"in full":                  {"SwiftUI.NavigationView { List { } }", "its body has a NavigationView (line 3)"},
		"split view":               {"NavigationSplitView { A() } detail: { B() }", "its body has a NavigationSplitView (line 3)"},
		"a title":                  {"List { }\n .navigationTitle(\"A\")", "its body sets .navigationTitle (line 4)"},
		"under a condition":        {"Group { if x { NavigationStack { A() } } }", "its body has a NavigationStack (line 3)"},
		"in a sheet":               {"Button(\"x\") { }\n .sheet(isPresented: $on) { NavigationStack { A() } }", "its body has a NavigationStack (line 4), inside .sheet"},
		"its own before a sheet's": {"Button(\"x\") { }\n .sheet(isPresented: $on) { NavigationStack { A() } }\n .navigationTitle(\"A\")", "its body sets .navigationTitle (line 5)"},
		"in a link":                {"List { NavigationLink(\"x\") { A().navigationTitle(\"A\") } }", "its body sets .navigationTitle (line 3), inside a NavigationLink"},
		"in a tab":                 {"TabView { NavigationStack { A() } }", "its body has a NavigationStack (line 3), inside a TabView"},
		"in a destination":         {"List { }\n .navigationDestination(for: R.self) { r in NavigationStack { A() } }", "its body has a NavigationStack (line 4), inside .navigationDestination"},
		"a comment":                {"// NavigationStack\n Text(\"x\")", ""},
		"a string":                 {"Text(\"NavigationStack .navigationTitle(\")", ""},
		"another view's name":      {"NavigationStackHeader()", ""},
		"a function's name":        {"videoNavigationView { A() }", ""},
		"the app's own container":  {"ElementNavigationStack { A() }", "its body has an ElementNavigationStack (line 3)"},
		"a model":                  {"Text(NavigationViewModel().text)", ""},
		"another modifier":         {"Text(\"x\").navigationTitleStyle(.large)", ""},
		"another type's":           {"Router.NavigationStack.shared.view()", ""},
	} {
		src := "struct A: View {\n var body: some View {\n " + tc.body + "\n }\n}\n"
		tree, _ := parse(t, src)
		classes := Classes(tree, []byte(src), "A.swift")
		if len(classes) == 0 || classes[0].Name != "A" {
			t.Fatalf("%s: %+v", name, classes)
		}
		if got := classes[0].ScreenBy; got != tc.want {
			t.Errorf("%s: ScreenBy = %q, want %q", name, got, tc.want)
		}
		if got, want := classes[0].ScreenByPresented, strings.Contains(tc.want, ", inside "); got != want {
			t.Errorf("%s: ScreenByPresented = %v, want %v", name, got, want)
		}
	}
}

// Where the grammar can't read a body its calls go missing from the tree, and the
// code's text is read instead, comments and strings left out.
func TestUnreadScreenBy(t *testing.T) {
	for body, want := range map[string]string{
		"Form { }\n .navigationTitle(L10n.title)":                      "its body sets .navigationTitle (line 4)",
		"NavigationStack(path: $p) { A() }":                            "its body has a NavigationStack (line 3)",
		"Form { }\n // .navigationTitle(x)":                            "",
		"/* NavigationStack { */ Text(\"NavigationStack { \\\" } {\")": "",
		"Text(\"\"\"\n NavigationStack {\n \"\"\")":                    "",
		"x.NavigationStackCoordinator { }":                             "",
	} {
		src := "struct A: View {\n var body: some View {\n " + body + "\n }\n}\n"
		tree, _ := parse(t, src)
		var class *sitter.Node
		for _, n := range namedChildren(tree.RootNode()) {
			class = n
		}
		b := viewBody(class, []byte(src))
		if b == nil {
			t.Fatalf("no body in %s", src)
		}
		if got := unreadScreenBy(b, []byte(src)); got != want {
			t.Errorf("%s: %q, want %q", body, got, want)
		}
	}
}
