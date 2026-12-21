package cli

import (
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

func TestDoctorSwiftClean(t *testing.T) {
	app := testApp(t, "../../testdata/fixtures/ios/sample-app")
	info, ok := mustDetect(t, app, project.IOS)
	if !ok {
		t.Fatal("ios not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}

	results, err := doctorSwift(app, sites)
	if err != nil {
		t.Fatalf("doctorSwift() error = %v", err)
	}

	init := findResult(results, "init", "-")
	if init == nil || init.Status != "pass" {
		t.Errorf("init check = %+v, want pass", init)
	}

	checkout := findResult(results, "screen", "CheckoutViewController")
	if checkout == nil || checkout.Status != "pass" || checkout.TrackedAs != "Checkout" || checkout.Overlay != "root" {
		t.Errorf("CheckoutViewController = %+v, want pass/Checkout/root", checkout)
	}

	host := findResult(results, "overlay-host", "-")
	if host == nil || host.Status != "pass" || host.Overlay != "root" {
		t.Errorf("overlay-host check = %+v, want pass/root", host)
	}
}

// Two view controllers sharing one file must each report their own tracked
// name. Attribution is file-granular, so a naive "first screen call in
// this file" gives every class in it the first call's name.
func TestDoctorSwiftAttributesScreensWithinAFile(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Package.swift": "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n",
		"Sources/T/VCs.swift": `import UIKit
import AppStorys_iOS

final class HomeViewController: UIViewController {
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        trackAppStorysScreen("Home")
    }
}

final class CartViewController: UIViewController {
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        trackAppStorysScreen("Cart")
    }
}

final class RootViewController: UIViewController {
    override func viewDidLoad() {
        super.viewDidLoad()
        _ = view.withAppStorysOverlays()
    }
}
`,
	})

	app := testApp(t, root)
	info, ok := mustDetect(t, app, project.IOS)
	if !ok {
		t.Fatal("ios not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}
	results, err := doctorSwift(app, sites)
	if err != nil {
		t.Fatalf("doctorSwift() error = %v", err)
	}

	for screen, want := range map[string]string{
		"HomeViewController": "Home",
		"CartViewController": "Cart",
	} {
		got := findResult(results, "screen", screen)
		if got == nil || got.TrackedAs != want {
			t.Errorf("%s trackedAs = %+v, want %q", screen, got, want)
		}
	}
}

// The SwiftUI root view is the app's single overlay host, so a UIKit
// screen in another file must not be reported as hostless.
func TestDoctorSwiftOverlayIsAppWide(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Package.swift": "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n",
		"Sources/T/App.swift": `import SwiftUI
import AppStorys_iOS

@main
struct MyApp: App {
    init() { AppStorys.initialize(apiKey: token, userID: "") }
    var body: some Scene {
        WindowGroup { ContentView().withAppStorysOverlays() }
    }
}
`,
		"Sources/T/Screens.swift": `import UIKit
import AppStorys_iOS

final class ProfileViewController: UIViewController {
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        trackAppStorysScreen("Profile")
    }
}
`,
	})

	app := testApp(t, root)
	info, ok := mustDetect(t, app, project.IOS)
	if !ok {
		t.Fatal("ios not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}
	results, err := doctorSwift(app, sites)
	if err != nil {
		t.Fatalf("doctorSwift() error = %v", err)
	}

	profile := findResult(results, "screen", "ProfileViewController")
	if profile == nil || profile.Status != "pass" || profile.Overlay != "root" {
		t.Errorf("ProfileViewController = %+v, want pass/root (the host is in another file)", profile)
	}
}

func swiftDoctorResults(t *testing.T, root string) []DoctorResult {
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
	results, err := doctorSwift(app, sites)
	if err != nil {
		t.Fatalf("doctorSwift() error = %v", err)
	}
	return results
}

func swiftAppWith(body string) map[string]string {
	return map[string]string{
		"Package.swift":       "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n",
		"Sources/T/App.swift": body,
	}
}

// The SDK documents `.task {}` on the root view as a SwiftUI init placement. The
// call is inside no function — only the App's `body` — so the enclosing name is
// the bare type, which used to be read as a function name and failed the check
// as "not inside a type declaration".
func TestDoctorSwiftAcceptsTheDocumentedTaskPlacement(t *testing.T) {
	root := writeFiles(t, swiftAppWith(`import SwiftUI
import AppStorys_iOS

@main
struct MyApp: App {
    var body: some Scene {
        WindowGroup {
            ContentView()
                .task {
                    AppStorys.initialize(apiKey: "k", userID: "")
                }
        }
    }
}
`))
	init := findResult(swiftDoctorResults(t, root), "init", "-")
	if init == nil || init.Status != "pass" {
		t.Errorf("init check = %+v, want pass for the documented .task placement", init)
	}
}

// The same placement on a view that is not the @main App is still a failure,
// and says which type it found.
func TestDoctorSwiftRejectsTaskOnANonAppType(t *testing.T) {
	root := writeFiles(t, swiftAppWith(`import SwiftUI
import AppStorys_iOS

struct ContentView: View {
    var body: some View {
        Text("Home")
            .task {
                AppStorys.initialize(apiKey: "k", userID: "")
            }
    }
}
`))
	init := findResult(swiftDoctorResults(t, root), "init", "-")
	if init == nil || !strings.Contains(init.Status, "ContentView") {
		t.Errorf("init check = %+v, want a failure naming ContentView", init)
	}
}

// A call in a free function is not in a type at all, and still says so.
func TestDoctorSwiftRejectsInitInAFreeFunction(t *testing.T) {
	root := writeFiles(t, swiftAppWith(`import AppStorys_iOS

func setupSDK() {
    AppStorys.initialize(apiKey: "k", userID: "")
}
`))
	init := findResult(swiftDoctorResults(t, root), "init", "-")
	if init == nil || init.Status != "fail: init is not inside a type declaration" {
		t.Errorf("init check = %+v, want the free-function failure", init)
	}
}

// A free function that happens to share a type's name must not be read as that
// type: the call is still not in a type. The extractor reports whether the
// enclosing declaration was a type, so no name matching is involved.
func TestDoctorSwiftRejectsAFunctionNamedLikeTheApp(t *testing.T) {
	root := writeFiles(t, swiftAppWith(`import SwiftUI
import AppStorys_iOS

func Appversal_demoApp() {
    AppStorys.initialize(apiKey: "k", userID: "")
}

@main
struct Appversal_demoApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`))
	init := findResult(swiftDoctorResults(t, root), "init", "-")
	if init == nil || init.Status != "fail: init is not inside a type declaration" {
		t.Errorf("init check = %+v, want the free-function failure", init)
	}
}
