package cli

import (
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
	if len(sugs) != 1 {
		t.Fatalf("planInitSwift() = %+v, want 1 suggestion", sugs)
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
