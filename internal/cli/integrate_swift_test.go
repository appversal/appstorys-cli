package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// planAndApplySwiftIntegrate runs integrate's iOS planner on root, applies what
// it proposes and returns the suggestions.
func planAndApplySwiftIntegrate(t *testing.T, root string) []string {
	t.Helper()
	app := testApp(t, root)
	info, ok := mustDetect(t, app, project.IOS)
	if !ok {
		t.Fatal("ios not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}
	suggestions, err := planIntegrateSwift(app, sites)
	if err != nil {
		t.Fatalf("planIntegrateSwift() error = %v", err)
	}
	if err := applySuggestions(root, suggestions); err != nil {
		t.Fatalf("applySuggestions() error = %v", err)
	}
	var files []string
	for _, s := range suggestions {
		files = append(files, s.File+":"+s.Kind)
	}
	return files
}

func readRootFile(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A SwiftUI app's screens are Views, not view controllers. A tab root (it holds
// a NavigationStack) and a destination (it sets its own .navigationTitle) are
// screens; a component is not. Each screen gets .trackAppStorysScreen on the
// view its body returns, at the file's own indentation, and its file gets the
// import the modifier needs — IceCubesApp's views are indented by two spaces.
func TestPlanIntegrateSwiftTracksSwiftUIScreens(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Package.swift": "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n",
		"Sources/T/App.swift": `import SwiftUI
import AppStorys_iOS

@main
struct MyApp: App {
  init() {
    AppStorys.initialize(apiKey: "k", userID: "")
  }

  var body: some Scene {
    WindowGroup {
      SettingsTab()
        .withAppStorysOverlays()
    }
  }
}
`,
		"Sources/T/SettingsTab.swift": `import SwiftUI

struct SettingsTab: View {
  var body: some View {
    NavigationStack {
      List {
        AboutRow()
      }
    }
    .tint(.blue)
  }
}
`,
		"Sources/T/AboutView.swift": `import SwiftUI

struct AboutView: View {
  var body: some View {
    List {
      Text("About")
    }
    .navigationTitle("About")
  }
}

struct AboutRow: View {
  var body: some View {
    Text("Row")
  }
}
`,
		// IceCubesApp's settings screens: a local declaration before the view,
		// and #if blocks inside the modifier chain, ending on #endif.
		"Sources/T/HapticSettingsView.swift": `import SwiftUI

struct HapticSettingsView: View {
  var body: some View {
    @Bindable var prefs = prefs
    Form {
      Text("x")
    }
    .navigationTitle("Haptics")
    #if !os(visionOS)
      .scrollContentBackground(.hidden)
    #endif
  }
}
`,
		"Sources/T/Branching.swift": `import SwiftUI

struct BranchingView: View {
  var flag = false
  var body: some View {
    if flag {
      Text("a").navigationTitle("A")
    } else {
      Text("b")
    }
  }
}
`,
	})

	planAndApplySwiftIntegrate(t, root)

	settings := readRootFile(t, root, "Sources/T/SettingsTab.swift")
	wantSettings := `import SwiftUI
import AppStorys_iOS

struct SettingsTab: View {
  var body: some View {
    NavigationStack {
      List {
        AboutRow()
      }
    }
    .tint(.blue)
    .trackAppStorysScreen("Settings")
  }
}
`
	if settings != wantSettings {
		t.Errorf("SettingsTab.swift =\n%s\nwant\n%s", settings, wantSettings)
	}

	about := readRootFile(t, root, "Sources/T/AboutView.swift")
	if !strings.Contains(about, "    .navigationTitle(\"About\")\n    .trackAppStorysScreen(\"About\")\n  }") {
		t.Errorf("AboutView is not tracked at the end of its body:\n%s", about)
	}
	if strings.Count(about, "trackAppStorysScreen") != 1 {
		t.Errorf("AboutRow, a component, was tracked too:\n%s", about)
	}
	if strings.Count(about, "import AppStorys_iOS") != 1 {
		t.Errorf("AboutView.swift should get exactly one import:\n%s", about)
	}

	haptic := readRootFile(t, root, "Sources/T/HapticSettingsView.swift")
	if !strings.Contains(haptic, "    #endif\n    .trackAppStorysScreen(\"Haptic Settings\")\n  }") {
		t.Errorf("a chain with an #if block is not tracked after its #endif:\n%s", haptic)
	}

	// A body that is not one expression gets no edit: a modifier after an
	// if/else does not attach to a view.
	if b := readRootFile(t, root, "Sources/T/Branching.swift"); strings.Contains(b, "trackAppStorysScreen") || strings.Contains(b, "import AppStorys_iOS") {
		t.Errorf("a branching body was edited:\n%s", b)
	}

	// Applied once, a second plan has nothing left to add for these screens.
	again := planAndApplySwiftIntegrate(t, root)
	for _, s := range again {
		if strings.Contains(s, "SettingsTab") || strings.Contains(s, "AboutView") {
			t.Errorf("a second plan proposed %s again", s)
		}
	}
}

// A UIKit view controller in a file that does not import the SDK gets the
// import with the tracking call, and the call follows the file's two-space
// indentation instead of a fixed eight spaces.
func TestPlanIntegrateSwiftImportsAndIndentsForAViewController(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Package.swift": "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n",
		"Sources/T/App.swift": `import SwiftUI
import AppStorys_iOS

@main
struct MyApp: App {
  init() {
    AppStorys.initialize(apiKey: "k", userID: "")
  }

  var body: some Scene {
    WindowGroup {
      Text("x")
        .withAppStorysOverlays()
    }
  }
}
`,
		"Sources/T/HomeViewController.swift": `import UIKit

final class HomeViewController: UIViewController {
  override func viewDidAppear(_ animated: Bool) {
    super.viewDidAppear(animated)
  }
}

final class DetailViewController: UIViewController {
  let x = 1
}
`,
	})

	planAndApplySwiftIntegrate(t, root)
	got := readRootFile(t, root, "Sources/T/HomeViewController.swift")
	want := `import UIKit
import AppStorys_iOS

final class HomeViewController: UIViewController {
  override func viewDidAppear(_ animated: Bool) {
    super.viewDidAppear(animated)
    trackAppStorysScreen("Home")
  }
}

final class DetailViewController: UIViewController {
  override func viewDidAppear(_ animated: Bool) {
    super.viewDidAppear(animated)
    trackAppStorysScreen("Detail")
  }

  let x = 1
}
`
	if got != want {
		t.Errorf("HomeViewController.swift =\n%s\nwant\n%s", got, want)
	}
}

// IceCubesApp's two broken edits, as one project: a view controller an
// exception set adds to the share extension, and one in a local Swift package.
// Neither can see the SDK, so integrate must not touch them, and status must
// not list them as screens.
func TestPlanIntegrateSwiftLeavesExtensionsAndPackagesAlone(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"App.xcodeproj/project.pbxproj": `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		X1 /* Exceptions for "Share" folder in "Share" target */ = {
			isa = PBXFileSystemSynchronizedBuildFileExceptionSet;
			membershipExceptions = (
				ShareViewController.swift,
			);
			target = T2 /* Share */;
		};
		Y1 /* App */ = {isa = PBXFileSystemSynchronizedRootGroup; path = App; sourceTree = "<group>"; };
		Y2 /* Share */ = {isa = PBXFileSystemSynchronizedRootGroup; exceptions = (X1); path = Share; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (Y1, Y2); sourceTree = "<group>"; };
		T1 /* App */ = {isa = PBXNativeTarget; buildPhases = (S1); fileSystemSynchronizedGroups = (Y1); name = App; productType = "com.apple.product-type.application"; };
		T2 /* Share */ = {isa = PBXNativeTarget; buildPhases = (S2); name = Share; productType = "com.apple.product-type.app-extension"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		S2 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1, T2); };
	};
	rootObject = P1;
}
`,
		"App/App.swift": `import SwiftUI
import AppStorys_iOS

@main
struct MyApp: App {
  init() {
    AppStorys.initialize(apiKey: "k", userID: "")
  }

  var body: some Scene {
    WindowGroup {
      Text("x")
        .withAppStorysOverlays()
    }
  }
}
`,
		"Share/ShareViewController.swift":                   "import UIKit\n\nclass ShareViewController: UIViewController {\n}\n",
		"Packages/Kit/Package.swift":                        "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"Kit\")\n",
		"Packages/Kit/Sources/Kit/TextViewController.swift": "import UIKit\n\nfinal class TextViewController: UIViewController {\n}\n",
	})

	planned := planAndApplySwiftIntegrate(t, root)
	for _, s := range planned {
		if strings.HasPrefix(s, "Share/") || strings.HasPrefix(s, "Packages/") {
			t.Errorf("integrate proposed an edit outside the app target: %s", s)
		}
	}
	for _, f := range []string{"Share/ShareViewController.swift", "Packages/Kit/Sources/Kit/TextViewController.swift"} {
		if strings.Contains(readRootFile(t, root, f), "AppStorys") {
			t.Errorf("%s was edited", f)
		}
	}

	r, err := runStatusJSON(t, root)
	_ = err
	for _, c := range r.Checks {
		if strings.Contains(c.ID, "ShareViewController") || strings.Contains(c.ID, "TextViewController") {
			t.Errorf("status lists %s, a file outside the app target", c.ID)
		}
	}
}

// What integrate writes after an #endif, the scanner must read back: otherwise
// status calls the screen untracked and integrate proposes a second call.
func TestPlanIntegrateSwiftSeesItsOwnCallAfterEndif(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Package.swift":                      "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n",
		"Sources/T/App.swift":                "import SwiftUI\nimport AppStorys_iOS\n\n@main\nstruct MyApp: App {\n  init() {\n    AppStorys.initialize(apiKey: \"k\", userID: \"\")\n  }\n\n  var body: some Scene {\n    WindowGroup {\n      Text(\"x\")\n        .withAppStorysOverlays()\n    }\n  }\n}\n",
		"Sources/T/HapticSettingsView.swift": "import SwiftUI\n\nstruct HapticSettingsView: View {\n  var body: some View {\n    Form {\n      Text(\"x\")\n    }\n    .navigationTitle(\"Haptics\")\n    #if !os(visionOS)\n      .scrollContentBackground(.hidden)\n    #endif\n  }\n}\n",
	})
	first := planAndApplySwiftIntegrate(t, root)
	if len(first) == 0 {
		t.Fatal("nothing planned for the screen")
	}
	if again := planAndApplySwiftIntegrate(t, root); len(again) != 0 {
		t.Errorf("a second plan proposed %v: the call written after #endif is not seen", again)
	}
	if n := strings.Count(readRootFile(t, root, "Sources/T/HapticSettingsView.swift"), "trackAppStorysScreen"); n != 1 {
		t.Errorf("the screen has %d tracking calls, want 1", n)
	}
}
