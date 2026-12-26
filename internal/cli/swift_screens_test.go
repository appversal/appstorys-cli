package cli

import (
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

// iosTargetApp is an app with an Xcode project: App/ is the app target's, Watch/
// a watch app's, and Packages/Kit a local Swift package.
func iosTargetApp(files map[string]string) map[string]string {
	return with(map[string]string{
		"App.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		Y1 = {isa = PBXFileSystemSynchronizedRootGroup; path = App; sourceTree = "<group>"; };
		Y2 = {isa = PBXFileSystemSynchronizedRootGroup; path = Watch; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (Y1, Y2); sourceTree = "<group>"; };
		T1 = {isa = PBXNativeTarget; buildPhases = (); fileSystemSynchronizedGroups = (Y1); name = App; productType = "com.apple.product-type.application"; };
		T2 = {isa = PBXNativeTarget; buildPhases = (); fileSystemSynchronizedGroups = (Y2); name = Watch; productType = "com.apple.product-type.application.watchapp2"; };
		P1 = {isa = PBXProject; mainGroup = G0; targets = (T1, T2); };
	};
	rootObject = P1;
}
`,
		"Packages/Kit/Package.swift": "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"Kit\")\n",
	}, files)
}

func swiftPlan(t *testing.T, root string) []suggest.Suggestion {
	t.Helper()
	app := testApp(t, root)
	info, ok := mustDetect(t, app, project.IOS)
	if !ok {
		t.Fatal("ios not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	s, err := planIntegrateSwift(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// screenRowsOf is "Type=TrackedAs status" for each screen doctor finds.
func screenRowsOf(t *testing.T, root string) string {
	t.Helper()
	var out []string
	for _, r := range swiftDoctorResults(t, root) {
		if r.Check == "screen" {
			s := r.Screen
			if r.TrackedAs != "-" {
				s += "=" + r.TrackedAs
			}
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

// plannedNames is "Type=Name" for each screen integrate would track.
func plannedNames(t *testing.T, root string) string {
	t.Helper()
	var out []string
	for _, s := range swiftPlan(t, root) {
		if m := screenNameInSnippet.FindStringSubmatch(s.Snippet); m != nil {
			out = append(out, s.Anchor+"="+m[1])
		}
	}
	return strings.Join(out, " ")
}

func view(name, body string) string {
	return "import SwiftUI\n\nstruct " + name + ": View {\n    var body: some View {\n        " + body + "\n    }\n}\n"
}

// What the app navigates to or shows over the screen is a screen. Rows, helpers,
// SwiftUI's own views and UIKit wrappers aren't.
func TestSwiftScreensFromPresentations(t *testing.T) {
	root := writeFiles(t, iosTargetApp(map[string]string{
		"App/Root.swift": view("Root", `TabView {
            Tab("Home", systemImage: "house") { Feed() }
        }
        .sheet(isPresented: $a) { Editor() }
        .sheet(isPresented: $b) { ShareSheet() }
        .sheet(isPresented: $c) { VStack { Row() } }
        .fullScreenCover(isPresented: $d) { Card { Player() } }`),
		"App/Feed.swift":   view("Feed", `List { NavigationLink { Detail() } label: { Row() } }`),
		"App/Editor.swift": view("Editor", `Text("e")`),
		"App/Detail.swift": view("Detail", `Text("d")`),
		"App/Player.swift": view("Player", `Text("p")`),
		"App/Row.swift":    view("Row", `Text("r")`),
		"App/P.swift":      "import SwiftUI\nstruct Row_Previews: PreviewProvider {\n  struct Host: View { var body: some View { NavigationStack { Row() } } }\n}\n",
		"App/Card.swift":   "import SwiftUI\nstruct Card<Content: View>: View {\n  @ViewBuilder let content: () -> Content\n  var body: some View { NavigationStack { content() } }\n}\n",
		"App/Share.swift":  "import SwiftUI\nstruct ShareSheet: UIViewControllerRepresentable { }\n",
		"Watch/W.swift":    view("WatchList", `NavigationStack { Text("w") }.sheet(isPresented: $a) { Row() }`),
	}))
	if got, want := screenRowsOf(t, root), "Detail Editor Feed Player"; got != want {
		t.Errorf("screens = %q, want %q", got, want)
	}
	for _, r := range swiftDoctorResults(t, root) {
		if r.Screen == "Editor" && r.ScreenBy != "it's shown by .sheet (App/Root.swift:8)" {
			t.Errorf("Editor's reason = %q", r.ScreenBy)
		}
		if r.Screen == "Feed" && r.ScreenBy != "it's a TabView's tab (App/Root.swift:6)" {
			t.Errorf("Feed's reason = %q", r.ScreenBy)
		}
	}
}

// Every screen counts on its own: one tracked in a file doesn't hide the others.
func TestSwiftScreensTrackedByType(t *testing.T) {
	root := writeFiles(t, iosTargetApp(map[string]string{
		"App/Screens.swift": view("One", `NavigationStack { Text("1") }
            .trackAppStorysScreen("One")`) + view("Two", `NavigationStack { Text("2") }`),
	}))
	if got, want := screenRowsOf(t, root), "One=One Two"; got != want {
		t.Errorf("screens = %q, want %q", got, want)
	}
	if got, want := plannedNames(t, root), "Two=Two"; got != want {
		t.Errorf("planned = %q, want %q", got, want)
	}
}

// A screen tracked where it's shown is tracked: a second call in its body would
// count every visit twice.
func TestSwiftScreensTrackedWhereShown(t *testing.T) {
	root := writeFiles(t, iosTargetApp(map[string]string{
		"App/Root.swift": `import SwiftUI
import AppStorys_iOS
@main struct MyApp: App {
    var body: some Scene { WindowGroup { Content().trackAppStorysScreen("Start") } }
}
struct Content: View {
    var body: some View {
        TabView {
            Feed().trackAppStorysScreen("Home Feed").tabItem { Text("Feed") }
            NavigationStack { More() }.trackAppStorysScreen("More")
            Help().onAppear { AppStorys.trackScreen("Help Center") }
        }
        .navigationTitle("x y")
    }
}
`,
		"App/Feed.swift": view("Feed", `Text("f")`),
		"App/More.swift": view("More", `Text("m")`),
		"App/Help.swift": view("Help", `Text("h")`),
	}))
	if got, want := screenRowsOf(t, root), "Feed=Home Feed Help=Help Center More=More Content=Start"; got != want {
		t.Errorf("screens = %q, want %q", got, want)
	}
	if got := plannedNames(t, root); got != "" {
		t.Errorf("planned = %q, want none", got)
	}
}

// Shown in two places and tracked in one, the other gets the same name.
func TestSwiftScreenTrackedInOnePlace(t *testing.T) {
	root := writeFiles(t, iosTargetApp(map[string]string{
		"App/Root.swift": view("Root", `Text("")
            .sheet(isPresented: $a) { Help().trackAppStorysScreen("Help Center") }
            .sheet(isPresented: $b) { Help() }`),
		"App/Help.swift": view("Help", `Text("h")`),
	}))
	if got, want := plannedNames(t, root), "Help=Help Center"; got != want {
		t.Errorf("planned = %q, want %q", got, want)
	}
	r, _ := runStatusJSON(t, root)
	if c := findCheck(r, "screen.tracked:Help"); c == nil || c.Status != CheckFail || !strings.Contains(c.Reason, "App/Root.swift:7") || c.Next == "" {
		t.Errorf("status = %+v", c)
	}
	planAndApplySwiftIntegrate(t, root)
	if got := readRootFile(t, root, "App/Root.swift"); !strings.Contains(got, "$b) { Help().trackAppStorysScreen(\"Help Center\") }") {
		t.Errorf("Root.swift =\n%s", got)
	}
	if got := plannedNames(t, root); got != "" {
		t.Errorf("a second run plans %q", got)
	}
}

// A body that is a condition has no one view to put a modifier on, so the call
// goes on what shows the screen, everywhere it's shown.
func TestSwiftScreenWithABranchingBody(t *testing.T) {
	root := writeFiles(t, iosTargetApp(map[string]string{
		"App/Root.swift": view("Root", `List { NavigationLink("p") { Profile() } }
            .sheet(isPresented: $a) { Profile() }`),
		"App/Profile.swift": view("Profile", `if on { Text("a") } else { Text("b") }`),
	}))
	plan := swiftPlan(t, root)
	ids := map[string]int{}
	for _, s := range plan {
		if s.Anchor == "Profile" {
			ids[s.ID]++
			if s.File != "App/Root.swift" {
				t.Errorf("edit in %s", s.File)
			}
		}
	}
	if len(ids) != 1 || ids[plan[0].ID] != 2 {
		t.Errorf("edits by ID = %v, want one ID with 2", ids)
	}
}

func TestSwiftScreenNames(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"its title": {map[string]string{
			"App/A.swift": view("AboutView", `List { }.navigationTitle("About us")`),
		}, "AboutView=About us"},
		"its tab, without a title": {map[string]string{
			"App/A.swift": view("Root", `TabView { FeedView().tabItem { Text("Latest news") } }`),
			"App/F.swift": view("FeedView", `Text("")`),
		}, "FeedView=Latest news"},
		"its title before its tab": {map[string]string{
			"App/A.swift": view("Root", `TabView { FeedView().tabItem { Text("News") } }`),
			"App/F.swift": view("FeedView", `Text("").navigationTitle("Latest news")`),
		}, "FeedView=Latest news"},
		"a title where it's shown": {map[string]string{
			"App/A.swift": view("Root", `List { NavigationLink("x") { FeedView().navigationTitle("Latest news") } }`),
			"App/F.swift": view("FeedView", `Text("")`),
		}, "FeedView=Latest news"},
		"two tab labels": {map[string]string{
			"App/A.swift": view("Root", `TabView { FeedView().tabItem { Text("News") }
 FeedView().tabItem { Text("Old") } }`),
			"App/F.swift": view("FeedView", `Text("")`),
		}, "FeedView=Feed"},
		"a localisation key": {map[string]string{
			"App/A.swift": view("AboutView", `List { }.navigationTitle("settings.about.title")`),
			"App/B.swift": view("HelpView", `List { }.navigationTitle("HELP_TITLE")`),
			"App/C.swift": view("MoreView", `List { }.navigationTitle("moreTitle")`),
			"App/D.swift": view("NextView", `List { }.navigationTitle("Next %@")`),
		}, "AboutView=About HelpView=Help MoreView=More NextView=Next"},
		"a computed title": {map[string]string{
			"App/A.swift": view("AboutView", `List { }.navigationTitle(L10n.about)`),
		}, "AboutView=About"},
		"the same title twice": {map[string]string{
			"App/A.swift": view("UserDetail", `List { }.navigationTitle("Details")`),
			"App/B.swift": view("OrderDetail", `List { }.navigationTitle("Details")`),
		}, "UserDetail=User Detail OrderDetail=Order Detail"},
		"a title another screen is tracked as": {map[string]string{
			"App/A.swift": view("UserDetail", `List { }.navigationTitle("Details")`),
			"App/B.swift": view("OrderDetail", `NavigationStack { }.trackAppStorysScreen("Details")`),
		}, "UserDetail=User Detail"},
		"types a suffix apart": {map[string]string{
			"App/A.swift": view("TimelineTab", `NavigationStack { }`),
			"App/B.swift": view("TimelineView", `NavigationStack { }`),
			"App/C.swift": view("HomeTab", `NavigationStack { }`),
		}, "TimelineTab=Timeline Tab TimelineView=Timeline View HomeTab=Home"},
		"nested types of one name": {map[string]string{
			"App/A.swift": view("Root", `List { }.sheet(isPresented: $a) { Login.Main() }.sheet(isPresented: $b) { Signup.Main() }`),
			"App/B.swift": "import SwiftUI\nenum Login { struct Main: View { var body: some View { Text(\"l\") } } }\nenum Signup { struct Main: View { var body: some View { Text(\"s\") } } }\n",
		}, "Main=Login Main Main=Signup Main"},
	} {
		root := writeFiles(t, iosTargetApp(tc.files))
		if got := plannedNames(t, root); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// Names that differ by case, a plural or a letter are easy to mix up on the
// dashboard: they are pointed out, and nothing is renamed.
func TestSwiftScreenNamesPointsOutSimilarOnes(t *testing.T) {
	root := writeFiles(t, iosTargetApp(map[string]string{
		"App/A.swift": view("SettingView", `NavigationStack { }`),
		"App/B.swift": view("Settings", `NavigationStack { }.trackAppStorysScreen("Settings")`),
		"App/C.swift": view("OrderView", `NavigationStack { }`),
		"App/D.swift": view("HomeView", `NavigationStack { }`),
	}))
	for _, s := range swiftPlan(t, root) {
		if s.Kind != "screen" || strings.HasPrefix(s.Anchor, "import-") {
			continue
		}
		similar := strings.Contains(s.Reason, `similar to "Settings"`)
		if want := s.Anchor == "SettingView"; similar != want {
			t.Errorf("%s: %q", s.Anchor, s.Reason)
		}
	}
	if got, want := plannedNames(t, root), "SettingView=Setting OrderView=Order HomeView=Home"; got != want {
		t.Errorf("planned = %q, want %q", got, want)
	}
}

// A screen in a local package can't see the SDK. It's tracked where the app
// target shows it, and one only the package's code shows is reported.
func TestSwiftPackageScreens(t *testing.T) {
	root := writeFiles(t, iosTargetApp(map[string]string{
		"App/Root.swift": view("Root", `List { NavigationLink("t") { TimelineView() } }
            .sheet(isPresented: $a) { NavigationStack { TimelineView() } }`),
		"Packages/Kit/Sources/Kit/Timeline.swift": "public " + strings.TrimPrefix(view("TimelineView", `List { NavigationLink("d") { StatusView() } }.navigationTitle("Timeline")`), "import SwiftUI\n\n"),
		"Packages/Kit/Sources/Kit/Status.swift":   view("StatusView", `Text("s")`),
		"Packages/Kit/Sources/Kit/Row.swift":      view("TimelineRow", `Text("r")`),
	}))
	if got, want := screenRowsOf(t, root), "TimelineView"; got != want {
		t.Errorf("screens = %q, want %q", got, want)
	}
	note := findResult(swiftDoctorResults(t, root), "package-screens", "-")
	if note == nil || !strings.HasPrefix(note.Status, "info: ") || !strings.Contains(note.Status, "StatusView") || strings.Contains(note.Status, "TimelineView") {
		t.Errorf("package-screens = %+v", note)
	}
	r, _ := runStatusJSON(t, root)
	if c := findCheck(r, "screens.discovered"); c == nil || !strings.Contains(c.Reason, "StatusView") {
		t.Errorf("screens.discovered = %+v", c)
	}
	if c := findCheck(r, "screen.tracked:TimelineView"); c == nil || c.Next == "" {
		t.Errorf("screen.tracked:TimelineView = %+v", c)
	}
	n := 0
	for _, s := range swiftPlan(t, root) {
		if strings.HasPrefix(s.File, "Packages/") {
			t.Errorf("an edit in the package: %+v", s)
		}
		if s.Anchor == "TimelineView" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d edits for TimelineView, want one where each is shown", n)
	}
	planAndApplySwiftIntegrate(t, root)
	if got, want := screenRowsOf(t, root), "TimelineView=Timeline"; got != want {
		t.Errorf("after: screens = %q, want %q", got, want)
	}
}

// status points each screen at its own edit, also when a file has edits for
// several.
func TestStatusPointsAtTheScreensOwnEdit(t *testing.T) {
	root := writeFiles(t, iosTargetApp(map[string]string{
		"App/Screens.swift": view("One", `NavigationStack { Text("1") }`) + view("Two", `NavigationStack { Text("2") }`),
	}))
	r, _ := runStatusJSON(t, root)
	one, two := findCheck(r, "screen.tracked:One"), findCheck(r, "screen.tracked:Two")
	if one == nil || two == nil || one.Next == "" || one.Next == two.Next {
		t.Errorf("One = %+v\nTwo = %+v", one, two)
	}
}

// A screen shown in two places is one screen in the report, not two.
func TestApplyReportCountsAScreenOnce(t *testing.T) {
	var out strings.Builder
	change := func(file, name, id string) suggest.Suggestion {
		return suggest.Suggestion{ID: id, Kind: "screen", File: file, Snippet: ".trackAppStorysScreen(\"" + name + "\")", Reason: "x; similar to \"Homes\""}
	}
	applyReport{Command: "integrate", Changes: []suggest.Suggestion{change("A.swift", "Home", "1"), change("B.swift", "Home", "1"), change("C.swift", "Help", "2")}}.write(&out)
	for _, want := range []string{"2 tracked", "A.swift and 1 more place(s)", `similar to "Homes"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}
