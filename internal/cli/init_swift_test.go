package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

func planInitForSwift(t *testing.T, root string) []suggest.Suggestion {
	t.Helper()
	return planInitForSwiftApp(t, testApp(t, root))
}

func planInitForSwiftApp(t *testing.T, app *App) []suggest.Suggestion {
	t.Helper()
	info, ok := mustDetect(t, app, project.IOS)
	if !ok {
		t.Fatal("ios not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}
	sugs, err := planInitSwift(app, sites)
	if err != nil {
		t.Fatalf("planInitSwift() error = %v", err)
	}
	return sugs
}

func swiftAppFixture() map[string]string {
	return map[string]string{
		"Package.swift": "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n",
		"Sources/T/App.swift": `import SwiftUI
import AppStorys_iOS

@main
struct MyApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`,
	}
}

// The iOS SDK authenticates with an API key: `initialize(apiKey:userID:)`, and
// `AppStorys.shared.appstorys(apiKey:userID:)` is the async form. Read off the
// released .swiftinterface — every release from 5.0.2 on takes an apiKey. (The
// account/app id pair was the 5.0.0 shape, and the public docs page still
// describes it; the shipped interface is the source of truth.)
func TestPlanInitSwiftProposesTheSDKsCall(t *testing.T) {
	sugs := planInitForSwift(t, writeFiles(t, swiftAppFixture()))
	if len(sugs) != 1 {
		t.Fatalf("planInitSwift() = %+v, want 1 suggestion", sugs)
	}
	s := sugs[0]
	if !strings.Contains(s.Snippet, "AppStorys.initialize(apiKey: ") {
		t.Errorf("snippet = %q, want the apiKey call", s.Snippet)
	}
	if !strings.Contains(s.Snippet, "AppStorysAPIToken") {
		t.Errorf("snippet = %q, want the build-time key expression", s.Snippet)
	}
	for _, wrong := range []string{"accountID", "appID"} {
		if strings.Contains(s.Snippet, wrong) {
			t.Errorf("snippet = %q, want no %q in it", s.Snippet, wrong)
		}
	}
	// The package is now written by planInitSwiftDependency, so the note the
	// init call carries is the token step.
	if requires := strings.Join(s.Requires, " "); !strings.Contains(requires, "AppStorysAPIToken") {
		t.Errorf("Requires = %q, want the token step", requires)
	}
}

// The key is a secret, so the call reads a build-time value — and the developer
// can point it at their own wrapper.
func TestPlanInitSwiftHonoursTokenExpr(t *testing.T) {
	app := testApp(t, writeFiles(t, swiftAppFixture()))
	const expr = "Secrets.appstorysKey"
	app.Config.Init.TokenExpr = expr

	sugs := planInitForSwiftApp(t, app)
	if len(sugs) != 1 {
		t.Fatalf("planInitSwift() = %+v, want 1 suggestion", sugs)
	}
	if !strings.Contains(sugs[0].Snippet, "AppStorys.initialize(apiKey: "+expr+", userID: ") {
		t.Errorf("snippet = %q, want init.token_expr to supply the key expression", sugs[0].Snippet)
	}
}

// An app that already has an init gets the call inside it, not a second init.
func TestPlanInitSwiftUsesTheExistingInit(t *testing.T) {
	files := swiftAppFixture()
	files["Sources/T/App.swift"] = `import SwiftUI

@main
struct MyApp: App {
    init() {
        // setup of its own.
    }

    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`
	sugs := planInitForSwift(t, writeFiles(t, files))
	// The call, and the import it needs: this file does not import the SDK.
	if len(sugs) != 2 {
		t.Fatalf("planInitSwift() = %+v, want 2 suggestions (the call and the import)", sugs)
	}
	if strings.Contains(sugs[0].Snippet, "init() {") {
		t.Errorf("snippet = %q, want the call added to the init that is already there", sugs[0].Snippet)
	}
	if !strings.Contains(sugs[0].Snippet, "AppStorys.initialize(apiKey: ") {
		t.Errorf("snippet = %q, want the apiKey call", sugs[0].Snippet)
	}
}

// An init call that is already there is left alone, wherever it is.
func TestPlanInitSwiftLeavesAnExistingCallAlone(t *testing.T) {
	files := swiftAppFixture()
	files["Sources/T/App.swift"] = `import SwiftUI
import AppStorys_iOS

@main
struct MyApp: App {
    init() { AppStorys.initialize(apiKey: "k", userID: "") }

    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`
	if sugs := planInitForSwift(t, writeFiles(t, files)); len(sugs) != 0 {
		t.Errorf("planInitSwift() = %+v, want no suggestions", sugs)
	}
}

// The call names AppStorys, which resolves only with the SDK's module imported.
// Writing the call alone left an app that did not compile even with the package
// linked ("cannot find 'AppStorys' in scope"), so init writes the import too —
// once, after the file's own imports, and never when one is already there.
func TestPlanInitSwiftImportsTheSDKModule(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string // the file after apply; "" means unchanged imports
	}{
		{
			name: "after the last import",
			src:  "import SwiftUI\nimport UserNotifications\n\n@main\nstruct MyApp: App {\n    var body: some Scene {\n        WindowGroup { ContentView() }\n    }\n}\n",
			want: "import SwiftUI\nimport UserNotifications\nimport AppStorys_iOS\n\n@main\n",
		},
		{
			name: "below a header comment when there is no import",
			src:  "// MyApp.swift\n// Copyright\n\n@main\nstruct MyApp: App {\n    var body: some Scene {\n        WindowGroup { ContentView() }\n    }\n}\n",
			want: "// MyApp.swift\n// Copyright\n\nimport AppStorys_iOS\n\n@main\n",
		},
		{
			// IceCubesApp's shape: the last import sits in a platform #if. The new
			// import goes after the last unconditional one, never inside the block.
			name: "outside a trailing #if block",
			src:  "import SwiftUI\nimport Timeline\n\n#if !targetEnvironment(macCatalyst)\n  import WishKit\n#endif\n\n@main\nstruct MyApp: App {\n    var body: some Scene {\n        WindowGroup { ContentView() }\n    }\n}\n",
			want: "import SwiftUI\nimport Timeline\nimport AppStorys_iOS\n\n#if !targetEnvironment(macCatalyst)\n  import WishKit\n#endif\n",
		},
		{
			// Imported only for one configuration is not imported: the call is
			// compiled in all of them.
			name: "imported only inside an #if",
			src:  "#if os(iOS)\nimport AppStorys_iOS\n#endif\n\n@main\nstruct MyApp: App {\n    var body: some Scene {\n        WindowGroup { ContentView() }\n    }\n}\n",
			want: "import AppStorys_iOS\n\n#if os(iOS)\nimport AppStorys_iOS\n#endif\n",
		},
		{
			name: "already imported with an attribute",
			src:  "import SwiftUI\n@preconcurrency import AppStorys_iOS\n\n@main\nstruct MyApp: App {\n    var body: some Scene {\n        WindowGroup { ContentView() }\n    }\n}\n",
		},
		{
			name: "already imported as a submodule",
			src:  "import SwiftUI\nimport struct AppStorys_iOS.AppStorys\n\n@main\nstruct MyApp: App {\n    var body: some Scene {\n        WindowGroup { ContentView() }\n    }\n}\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := swiftAppFixture()
			files["Sources/T/App.swift"] = c.src
			root := writeFiles(t, files)
			sugs := planInitForSwift(t, root)
			var imports int
			for _, s := range sugs {
				if strings.Contains(s.Snippet, "import AppStorys_iOS") {
					imports++
				}
			}
			if c.want == "" {
				if imports != 0 || len(sugs) != 1 {
					t.Fatalf("planInitSwift() = %+v, want only the call: the file already imports the SDK", sugs)
				}
				return
			}
			if imports != 1 || len(sugs) != 2 {
				t.Fatalf("planInitSwift() = %+v, want the call and one import", sugs)
			}
			if err := applySuggestions(root, sugs); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(root, "Sources/T/App.swift"))
			if err != nil {
				t.Fatal(err)
			}
			got := string(data)
			if !strings.HasPrefix(got, c.want) {
				t.Errorf("the written file starts\n%s\nwant it to start\n%s", got, c.want)
			}
			if !strings.Contains(got, "AppStorys.initialize(apiKey: ") {
				t.Errorf("the written file has no init call:\n%s", got)
			}
			// A second plan has nothing left to add: the call is there, and so is
			// the import.
			if again := planInitForSwift(t, root); len(again) != 0 {
				t.Errorf("a second plan = %+v, want nothing", again)
			}
		})
	}
}
