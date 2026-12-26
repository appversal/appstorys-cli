package swift

import (
	"fmt"
	"strings"
	"testing"
)

func presentedIn(t *testing.T, src string, wrappers ...string) string {
	t.Helper()
	tree, _ := parse(t, src)
	in := map[string]bool{}
	for _, w := range wrappers {
		in[w] = true
	}
	var out []string
	for _, p := range Presentations(tree, []byte(src), "A.swift", in) {
		s := p.By + ":"
		if p.Outer != "" {
			s += p.Outer + "."
		}
		s += p.Type
		if p.Label != "" {
			s += " label=" + p.Label
		}
		if p.Title != "" {
			s += " title=" + p.Title
		}
		for _, w := range p.Within {
			s += fmt.Sprintf(" within=%d", w.Col)
		}
		out = append(out, s)
	}
	return strings.Join(out, "; ")
}

// A view is presented by the calls that navigate to it or cover the screen with
// it, whatever it is wrapped in. What a link shows as its label isn't.
func TestPresentations(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"link argument":        {"NavigationLink(destination: AboutView()) { RowView() }", "NavigationLink:AboutView"},
		"link with a title":    {"NavigationLink(\"About\", destination: AboutView())", "NavigationLink:AboutView"},
		"link closure":         {"NavigationLink { AboutView() } label: { RowView() }", "NavigationLink:AboutView"},
		"title and closure":    {"NavigationLink(\"About\") { AboutView() }", "NavigationLink:AboutView"},
		"link by value":        {"NavigationLink(value: 1) { RowView() }", ""},
		"link by value, label": {"NavigationLink(value: 1, label: { RowView() })", ""},
		"active link":          {"NavigationLink(isActive: $on, destination: { AboutView() }) { RowView() }", "NavigationLink:AboutView"},
		"destination":          {"List { }.navigationDestination(for: Int.self) { id in DetailView(id: id) }", "navigationDestination:DetailView"},
		"destination argument": {"List { }.navigationDestination(isPresented: $on, destination: { DetailView() })", "navigationDestination:DetailView"},
		"on self":              {"navigationDestination(for: Int.self) { id in DetailView(id: id) }", "navigationDestination:DetailView"},
		"sheet":                {"List { }.sheet(isPresented: $on) { EditView() }", "sheet:EditView"},
		"sheet, dismissed":     {"List { }.sheet(isPresented: $on, onDismiss: { Helper() }) { EditView() }", "sheet:EditView"},
		"sheet, as init":       {"List { }.sheet(isPresented: $on, content: EditView.init)", "sheet:EditView"},
		"cover":                {"List { }.fullScreenCover(item: $x) { x in EditView(x) }", "fullScreenCover:EditView"},
		"a popover":            {"List { }.popover(isPresented: $on) { EditView() }", ""},
		"tab children":         {"TabView { HomeView().tabItem { Label(\"Home\", systemImage: \"house\") }\n MoreView() }", "TabView:HomeView label=Home; TabView:MoreView"},
		"tab text":             {"TabView(selection: $s) { HomeView().tabItem { Image(\"x\")\n Text(\"Home\") }.tag(1) }", "TabView:HomeView label=Home"},
		"computed tab text":    {"TabView { HomeView().tabItem { Text(L10n.home) } }", "TabView:HomeView"},
		"Tab":                  {"TabView { Tab(\"Home\", systemImage: \"house\") { HomeView() } }", "TabView:HomeView label=Home within=12"},
		"Tab in a section":     {"TabView { TabSection(\"Lib\") { Tab(\"Home\", systemImage: \"house\") { HomeView() } } }", "TabView:HomeView label=Home within=12 within=32"},
		"pages":                {"TabView { PageOne()\n PageTwo() }.tabViewStyle(.page)", ""},
		"pages, more":          {"TabView { PageOne() }.frame(height: 9).tabViewStyle(PageTabViewStyle()).padding()", ""},
		"tabs beside pages":    {"VStack { TabView { HomeView() }\n TabView { PageOne() }.tabViewStyle(.page(indexDisplayMode: .never)) }", "TabView:HomeView"},
		"group":                {"List { }.sheet(isPresented: $on) { Group { EditView() } }", "sheet:EditView within=37"},
		"conditions":           {"List { }.sheet(isPresented: $on) { if a { EditView() } else if b { NewView() } else { OldView() } }", "sheet:EditView; sheet:NewView; sheet:OldView"},
		"optional":             {"List { }.sheet(isPresented: $on) { if let a { EditView(a) } }", "sheet:EditView"},
		"switch":               {"List { }.navigationDestination(for: R.self) { r in switch r { case .a: AView()\n case .b(let id): BView(id).padding()\n default: EmptyView() } }", "navigationDestination:AView; navigationDestination:BView; navigationDestination:EmptyView"},
		"returned":             {"List { }.sheet(isPresented: $on) { let m = Model()\n return EditView(m) }", "sheet:EditView"},
		"a stack":              {"List { }.sheet(isPresented: $on) { NavigationStack { EditView() }.padding() }", "sheet:EditView within=37"},
		"a loop of tabs":       {"TabView { ForEach(tabs) { t in HomeView(t) } }", "TabView:HomeView within=12"},
		"a wrapper":            {"List { }.sheet(isPresented: $on) { Sheet { EditView() } }", "sheet:EditView within=37"},
		"layout":               {"List { }.sheet(isPresented: $on) { VStack { EditView() } }", "sheet:VStack"},
		"nested type":          {"List { }.sheet(isPresented: $on) { Editor.MainView() }", "sheet:Editor.MainView"},
		"title on it":          {"NavigationLink(destination: AboutView().navigationTitle(\"About us\")) { RowView() }", "NavigationLink:AboutView title=About us"},
		"tracked":              {"List { }.sheet(isPresented: $on) { EditView().trackAppStorysScreen(\"Edit\").padding() }", "sheet:EditView"},
		"inside another":       {"List { NavigationLink { AboutView().sheet(isPresented: $on) { EditView() } } label: { RowView() } }", "NavigationLink:AboutView; sheet:EditView"},
		"not a view":           {"List { }.sheet(isPresented: $on) { helper() }", ""},
		"a value's method":     {"List { }.sheet(isPresented: $on) { router.makeView() }", ""},
	} {
		src := "struct A: View {\n var body: some View {\n " + tc.body + "\n }\n}\n"
		if got := presentedIn(t, src, "Sheet"); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A closure often calls the type's own builder: what that returns is presented.
func TestPresentationsFollowOwnBuilders(t *testing.T) {
	src := `struct A: View {
  var body: some View {
    List { }
      .navigationDestination(for: R.self) { destination($0) }
      .sheet(isPresented: $on) { editor }
      .fullScreenCover(isPresented: $on) { self.cover() }
  }
  @ViewBuilder private func destination(_ r: R) -> some View {
    switch r {
    case .a: AView()
    case .b: BView()
    }
  }
  private var editor: some View { EditView() }
  func cover() -> some View { return CoverView() }
  var unused: some View { UnusedView() }
}
struct B: View { var body: some View { List { }.sheet(isPresented: $on) { editor } } }
`
	want := "navigationDestination:AView within=45; navigationDestination:BView within=45; sheet:EditView; fullScreenCover:CoverView within=44"
	if got := presentedIn(t, src); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestPresentationsSkipPreviews(t *testing.T) {
	src := `#Preview {
  Text("x").sheet(isPresented: .constant(true)) { EditView() }
}
struct A_Previews: PreviewProvider {
  static var previews: some View { TabView { HomeView() } }
}
`
	if got := presentedIn(t, src); got != "" {
		t.Errorf("%q, want none", got)
	}
}

// End is where a modifier on the whole expression goes, and -1 where none can.
func TestPresentationEnd(t *testing.T) {
	src := `struct A: View {
  var body: some View {
    List { }.sheet(isPresented: $on) {
      if a {
        EditView(x)
          .padding()
      } else {
        NewView()
        #if DEBUG
          .border(.red)
        #endif
      }
    }
    .fullScreenCover(isPresented: $on, content: CoverView.init)
  }
}
`
	tree, _ := parse(t, src)
	var got []string
	for _, p := range Presentations(tree, []byte(src), "A.swift", nil) {
		at := "-"
		if p.End >= 0 {
			at = src[p.End-10 : p.End]
		}
		got = append(got, fmt.Sprintf("%s:%d:%s:%s", p.Type, p.Line, p.In, at))
	}
	want := "EditView:5:A:.padding() NewView:8:A:- CoverView:14:A:-"
	if s := strings.Join(got, " "); s != want {
		t.Errorf("%q, want %q", s, want)
	}
}

func TestClassInfoOfViews(t *testing.T) {
	src := `struct Plain: View { var body: some View { List { }.navigationTitle("Settings") } }
struct Wrapped: View { var body: some View { List { }.navigationTitle(Text("Settings")) } }
struct Computed: View { var body: some View { List { }.navigationTitle(L10n.settings) } }
struct Interpolated: View { var body: some View { List { }.navigationTitle("Hi \(name)") } }
struct Conditional: View { var body: some View { List { }.navigationTitle(on ? "A" : "B") } }
struct Two: View { var body: some View { if on { List { }.navigationTitle("A") } else { List { }.navigationTitle("B") } } }
struct Sheets: View { var body: some View { List { }.sheet(isPresented: $on) { List { }.navigationTitle("Edit") } } }
struct Box<Content: View>: View { let content: () -> Content; var body: some View { NavigationStack { content() } } }
struct BoxW<C>: View where C: View { let c: C; var body: some View { c } }
struct Titled<Row: View>: View { let row: Row; var body: some View { List { row }.navigationTitle(title) } }
struct Typed<Item: Hashable>: View { var body: some View { List { } } }
enum Editor { struct MainView: View { var body: some View { Text("e") } } }
`
	tree, _ := parse(t, src)
	var got []string
	for _, c := range Classes(tree, []byte(src), "A.swift") {
		s := c.Name + "=" + c.Title
		if c.Wrapper {
			s += " wrapper"
		}
		if c.Outer != "" {
			s += " in " + c.Outer
		}
		if c.BodyEnd < 0 {
			s += " noend"
		}
		got = append(got, s)
	}
	want := "Plain=Settings, Wrapped=Settings, Computed=, Interpolated=, Conditional=, Two= noend, Sheets=, Box= wrapper, BoxW= wrapper, Titled=, Typed=, Editor= noend, MainView= in Editor"
	if s := strings.Join(got, ", "); s != want {
		t.Errorf("got  %s\nwant %s", s, want)
	}
}

// ViewAt names the view a chain of modifiers starts from.
func TestViewAt(t *testing.T) {
	src := "struct A: App {\n var body: some Scene {\n  WindowGroup {\n   ContentView()\n    .padding()\n    .trackAppStorysScreen(\"Home\")\n  }\n }\n}\nlet x = make().padding()\n"
	tree, _ := parse(t, src)
	for at, want := range map[Pos]string{{4, 4}: "ContentView", {10, 9}: "", {1, 1}: ""} {
		if got := ViewAt(tree, []byte(src), at); got != want {
			t.Errorf("ViewAt(%v) = %q, want %q", at, got, want)
		}
	}
}
