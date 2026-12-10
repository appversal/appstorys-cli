package cli

import (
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
