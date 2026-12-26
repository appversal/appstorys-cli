package swift

import (
	"strings"
	"testing"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// parse is a small helper: every test needs a tree.
func parse(t *testing.T, src string) (*sitter.Tree, []byte) {
	t.Helper()
	p := sitter.NewParser()
	if err := p.SetLanguage(Language()); err != nil {
		t.Fatalf("SetLanguage: %v", err)
	}
	data := []byte(src)
	tree := p.Parse(data, nil)
	if tree == nil {
		t.Fatal("Parse returned nil")
	}
	t.Cleanup(tree.Close)
	return tree, data
}

func TestExtractCallParts(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"static", `AppStorys.initialize(apiKey: "k")`, []string{"AppStorys", "initialize"}},
		{"shared", `AppStorys.shared.trackScreen("Home")`, []string{"AppStorys", "shared", "trackScreen"}},
		{"view modifier", `Text("hi").trackAppStorysScreen("Home")`, []string{"Text", "trackAppStorysScreen"}},
		{"chained modifiers", `Text("x").captureAppStorysTag("t").trackAppStorysScreen("S")`, []string{"Text", "captureAppStorysTag", "trackAppStorysScreen"}},
		{"bare constructor", `Stories()`, []string{"Stories"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, data := parse(t, tc.src)
			calls := Extract(tree, data)
			if len(calls) == 0 {
				t.Fatalf("Extract returned no calls for %q", tc.src)
			}
			got := calls[0].Parts
			if len(got) != len(tc.want) {
				t.Fatalf("Parts = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("Parts = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// A comment between the receiver and its "." is a named child of the
// navigation_expression, which used to shift the receiver/suffix pair and
// drop the call entirely.
func TestExtractSurvivesCommentInChain(t *testing.T) {
	tree, data := parse(t, "Text(\"x\")  // note\n    .captureAppStorysTag(\"t\")")
	calls := Extract(tree, data)
	if len(calls) == 0 {
		t.Fatal("call dropped: comment between receiver and member")
	}
	if got := calls[0].Method(); got != "captureAppStorysTag" {
		t.Fatalf("Method() = %q, want captureAppStorysTag", got)
	}
}

func TestLiteralReader(t *testing.T) {
	lr := LiteralReader{}
	cases := []struct {
		name   string
		src    string
		want   string
		wantOK bool
	}{
		{"plain", `AppStorys.trackScreen("Home")`, "Home", true},
		{"empty", `AppStorys.trackScreen("")`, "", true},
		{"interpolated", `AppStorys.trackScreen("Home \(id)")`, "", false},
		{"multi-line", "AppStorys.trackScreen(\"\"\"\nHome\n\"\"\")", "\nHome\n", true},
		{"raw", `AppStorys.trackScreen(#"Home"#)`, "Home", true},
		{"identifier", `AppStorys.trackScreen(name)`, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, data := parse(t, tc.src)
			calls := Extract(tree, data)
			if len(calls) == 0 || len(calls[0].Args) == 0 {
				t.Fatalf("no args extracted from %q", tc.src)
			}
			got, ok := lr.StringLiteral(calls[0].Args[0].Node, data)
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("StringLiteral = (%q,%v), want (%q,%v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestMapEntriesAndPropTypes(t *testing.T) {
	tree, data := parse(t, `AppStorys.triggerEvent("p", metadata: ["sku": "a", "qty": 2, "ok": true, "x": other])`)
	calls := Extract(tree, data)
	if len(calls) != 1 || len(calls[0].Args) != 2 {
		t.Fatalf("expected one call with two args, got %+v", calls)
	}
	lr := LiteralReader{}
	entries := lr.MapEntries(calls[0].Args[1].Node, data)
	if len(entries) != 4 {
		t.Fatalf("MapEntries returned %d entries, want 4", len(entries))
	}
	want := map[string]extract.PropType{
		"sku": extract.PropString,
		"qty": extract.PropNumber,
		"ok":  extract.PropBool,
		"x":   extract.PropDynamic,
	}
	for _, e := range entries {
		if got := lr.PropType(e.Value); got != want[e.Key] {
			t.Errorf("PropType(%s) = %s, want %s", e.Key, got, want[e.Key])
		}
	}
}

func TestClassesAndSupertypes(t *testing.T) {
	tree, data := parse(t, `
@main
struct MyApp: App {
    var body: some Scene { WindowGroup { ContentView() } }
}
final class CheckoutViewController: UIViewController, UITableViewDataSource {}
`)
	classes := Classes(tree, data, "App.swift")
	if len(classes) != 2 {
		t.Fatalf("Classes returned %d, want 2: %+v", len(classes), classes)
	}
	byName := map[string]ClassInfo{}
	for _, c := range classes {
		byName[c.Name] = c
	}
	if got := byName["MyApp"].Supertypes; len(got) != 1 || got[0] != "App" {
		t.Errorf("MyApp supertypes = %v, want [App]", got)
	}
	got := byName["CheckoutViewController"].Supertypes
	if len(got) != 2 || got[0] != "UIViewController" {
		t.Errorf("CheckoutViewController supertypes = %v, want [UIViewController ...]", got)
	}
}

func TestLocators(t *testing.T) {
	src := `import SwiftUI
@main
struct MyApp: App {
    var body: some Scene {
        WindowGroup {
            ContentView()
        }
    }
}
final class CartViewController: UIViewController {
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        refreshCart()
    }
}
`
	tree, data := parse(t, src)

	if at, ok := LocateClassBody(tree, data, "CartViewController"); !ok {
		t.Error("LocateClassBody(CartViewController) not found")
	} else if data[at-1] != '{' {
		t.Errorf("LocateClassBody insert point not after '{': %q", data[at-1:at+1])
	}

	// The insert point must sit after the leading super call, not before it.
	at, ok := LocateClassMethod(tree, data, "CartViewController", "viewDidAppear")
	if !ok {
		t.Fatal("LocateClassMethod(viewDidAppear) not found")
	}
	if after := string(data[at:]); !strings.HasPrefix(strings.TrimSpace(after), "refreshCart()") {
		t.Errorf("insert point should follow super.viewDidAppear, got %q", after[:min(40, len(after))])
	}

	// The overlay host must land right after the root view expression, not
	// at the closure's closing brace.
	at, ok = LocateWindowGroupContent(tree, data)
	if !ok {
		t.Fatal("LocateWindowGroupContent not found")
	}
	if data[at-1] != ')' {
		t.Errorf("overlay insert point should follow the root view expression, got %q", data[at-1:at+1])
	}
}

// TestSymbolMapMatchesInterface pins the symbols the adapter can produce
// to the ones ios.yaml declares, so a rename on either side fails loudly.
func TestSymbolMapMatchesInterface(t *testing.T) {
	m, err := symbols.LoadPlatform("ios")
	if err != nil {
		t.Fatalf("LoadPlatform(ios): %v", err)
	}
	if m.SDKVersion != "5.0.6" {
		t.Errorf("ios sdk_version = %q, want 5.0.6", m.SDKVersion)
	}

	byConcept := map[string]int{}
	for _, s := range m.Symbols {
		byConcept[s.Concept]++
	}
	for _, want := range []string{"init", "screen", "event", "overlay-host", "placement", "tag"} {
		if byConcept[want] == 0 {
			t.Errorf("ios symbol map has no %s symbol", want)
		}
	}

	// Every symbol the map declares must actually match a real call site
	// the adapter can produce. Wildcards are matched with a stand-in
	// receiver.
	calls := []string{
		`AppStorys.initialize(apiKey: "k")`,
		`AppStorys.shared.appstorys(apiKey: "k", userID: "u")`,
		`AppStorys.shared.trackScreen("Home")`,
		`Text("x").trackAppStorysScreen("Home")`,
		`vc.untrackAppStorysScreen("Home")`,
		`AppStorys.shared.triggerEvent("e", metadata: ["a": "b"])`,
		`AppStorys.triggerEventAsync("e", metadata: ["a": "b"])`,
		`AppStorys.shared.trackEvents(eventType: "e", campaignId: "c", metadata: ["a": "b"])`,
		`HomeView().withAppStorysOverlays()`,
		`AppStorys.attachOverlaysToKeyWindow()`,
		`AppStorys.attachOverlays(to: scene)`,
		`AppStorys.Widget(position: "p")`,
		`AppStorys.Widgets()`,
		`AppStorys.Milestone(position: "p")`,
		`AppStorys.Stories()`,
		`someView.appStorysTag("t")`,
		`someView.appStorysWidgetTag("t")`,
		`someView.captureAppStorysTag("t")`,
		`someView.captureAppStorysWidgetTag("t")`,
	}
	matched := map[string]bool{}
	lr := LiteralReader{}
	for _, src := range calls {
		tree, data := parse(t, src)
		sites := extract.Match(Extract(tree, data), "t.swift", data, project.IOS, m, lr, extract.Options{})
		for _, s := range sites {
			matched[s.Via] = true
		}
	}
	for _, s := range m.Symbols {
		id := s.Call
		if id == "" {
			id = s.Constructor
		}
		if !matched[id] {
			t.Errorf("symbol %q matched no call site in the sample set", id)
		}
	}
}

// A modifier after an #endif (IceCubesApp's settings screens, and what integrate
// writes there) has the directive as its tree-sitter receiver. Dropping the call
// made status report the screen untracked and integrate propose it again.
func TestExtractSeesAModifierAfterEndif(t *testing.T) {
	tree, data := parse(t, "Form {}\n    #if os(iOS)\n      .padding()\n    #endif\n    .trackAppStorysScreen(\"Haptics\")")
	var found bool
	for _, c := range Extract(tree, data) {
		if c.Method() == "trackAppStorysScreen" {
			found = true
		}
	}
	if !found {
		t.Fatal("the trackAppStorysScreen call after #endif was dropped")
	}
}
