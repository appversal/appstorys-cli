package cli

import (
	"strings"
	"testing"
)

func sceneDelegate(name, body string) string {
	return "import UIKit\n\nclass " + name + ": UIResponder, UIWindowSceneDelegate {\n    var window: UIWindow?\n\n    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options connectionOptions: UIScene.ConnectionOptions) {\n" + body + "    }\n}\n"
}

const homeVC = "import UIKit\nclass HomeViewController: UIViewController { }\n"

const makesKey = "        window?.makeKeyAndVisible()\n"

// A UIKit app has no root view to put the overlay host on. It goes on the
// window, once, right after the window becomes key.
func TestUIKitOverlayHost(t *testing.T) {
	appDelegate := func(body string) string {
		return "import UIKit\n@main class AppDelegate: UIResponder, UIApplicationDelegate {\n    var window: UIWindow?\n    func application(_ application: UIApplication, didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]?) -> Bool {\n" + body + "        return true\n    }\n}\n"
	}
	inserted := "        window?.makeKeyAndVisible()\n        AppStorys.attachOverlaysToKeyWindow()\n"
	for name, tc := range map[string]struct {
		files map[string]string
		file  string // where the call goes
		want  string
		step  string // or what the step left to the developer names
	}{
		"a scene delegate": {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", makesKey)}, file: "App/SceneDelegate.swift", want: inserted},
		"inside if let": {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate",
			"        if let s = scene as? UIWindowScene {\n            let window = UIWindow(windowScene: s)\n            window.makeKeyAndVisible() // show it\n        }\n")},
			file: "App/SceneDelegate.swift", want: "            window.makeKeyAndVisible() // show it\n            AppStorys.attachOverlaysToKeyWindow()\n        }\n"},
		"an app delegate": {files: map[string]string{"App/AppDelegate.swift": appDelegate(makesKey)}, file: "App/AppDelegate.swift", want: inserted},
		"an unrelated window": {files: map[string]string{
			"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", makesKey),
			"App/Toast.swift":         "import UIKit\nclass Toast { func show() { window.makeKeyAndVisible() } }\n",
		}, file: "App/SceneDelegate.swift", want: inserted},
		"a storyboard":              {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", "        guard let _ = scene as? UIWindowScene else { return }\n")}, step: "App/SceneDelegate.swift"},
		"in a closure":              {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", "        load {\n            window.makeKeyAndVisible()\n        }\n")}, step: "App/SceneDelegate.swift:8"},
		"a coordinator's window":    {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", "        coordinator.start()\n"), "App/Coordinator.swift": "import UIKit\nclass Coordinator {\n    func start() { window.makeKeyAndVisible() }\n}\n"}, step: "App/Coordinator.swift:3"},
		"two in one delegate":       {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", "        if a {\n"+makesKey+"        } else {\n"+makesKey+"        }\n")}, step: "App/SceneDelegate.swift:8"},
		"two delegates":             {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", makesKey), "App/Test.swift": sceneDelegate("UnitTestSceneDelegate", makesKey)}, step: "App/Test.swift:7"},
		"more on the line":          {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", "        window?.makeKeyAndVisible(); go()\n")}, step: "App/SceneDelegate.swift:7"},
		"a SwiftUI app":             {files: map[string]string{"App/App.swift": "import SwiftUI\n@main struct MyApp: App {\n    var body: some Scene { root }\n}\n", "App/SceneDelegate.swift": sceneDelegate("SceneDelegate", makesKey)}, step: ".withAppStorysOverlays()"},
		"already has one":           {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", makesKey+"        AppStorys.attachOverlaysToKeyWindow()\n")}},
		"already has one, by scene": {files: map[string]string{"App/SceneDelegate.swift": sceneDelegate("SceneDelegate", makesKey+"        AppStorys.attachOverlays(to: scene)\n")}},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeFiles(t, iosTargetApp(with(map[string]string{"App/Home.swift": homeVC}, tc.files)))
			out := runRootCmd(t, root, "integrate", "--only", "overlay", "--diff")
			if hasStep := strings.Contains(out, "Still needed manually"); hasStep != (tc.step != "") || !strings.Contains(out, tc.step) {
				t.Errorf("want step %q in\n%s", tc.step, out)
			}
			if tc.step != "" && strings.Contains(out, "No integration gaps") {
				t.Errorf("says there are no gaps:\n%s", out)
			}
			r, _ := runStatusJSON(t, root)
			c := findCheck(r, "screen.overlay:HomeViewController")
			switch {
			case c == nil:
				t.Fatal("no overlay check")
			case tc.step != "" && !strings.Contains(c.Manual, tc.step), tc.file != "" && c.Next == "":
				t.Errorf("status = %+v", c)
			}
			planAndApplySwiftIntegrate(t, root)
			for f, before := range tc.files {
				after := readRootFile(t, root, f)
				switch {
				case f != tc.file && strings.Count(after, "attachOverlays") != strings.Count(before, "attachOverlays"):
					t.Errorf("%s changed:\n%s", f, after)
				case f == tc.file && (!strings.Contains(after, tc.want) || !strings.Contains(after, "import AppStorys_iOS")):
					t.Errorf("%s =\n%s", f, after)
				}
			}
		})
	}
}

// An app delegate is an NSObject, so an initializer added to it has to override.
func TestInitInAnAppDelegateCompiles(t *testing.T) {
	for name, tc := range map[string]struct{ app, want, not string }{
		"UIKit":   {"import UIKit\n\n@main\nclass AppDelegate: UIResponder, UIApplicationDelegate {\n    var window: UIWindow?\n}\n", "{\n    override init() {\n        super.init()\n        AppStorys.initialize(", "\n    init()"},
		"SwiftUI": {swiftUIApp, ".task {\n                    AppStorys.initialize(\n", "super.init"},
	} {
		root := writeFiles(t, map[string]string{"Package.swift": "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n", "Sources/T/A.swift": tc.app})
		gitInitCommit(t, root)
		runRootCmd(t, root, "init", "--apply")
		got := readRootFile(t, root, "Sources/T/A.swift")
		if !strings.Contains(got, tc.want) || strings.Contains(got, tc.not) {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

// An App's scenes can be in an extension of it, in any of its files.
func TestOverlayHostInAnExtensionOfTheApp(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"Package.swift":           "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"T\")\n",
		"Sources/T/A.swift":       "import SwiftUI\n\n@main struct A: App {\n    var body: some Scene { appScene }\n}\n",
		"Sources/T/A+Menu.swift":  "import SwiftUI\n\nextension A {\n    var menu: some Commands { EmptyCommands() }\n}\n",
		"Sources/T/A+Scene.swift": "import SwiftUI\n\nextension A {\n    var appScene: some Scene {\n        WindowGroup {\n            Text(\"x\")\n        }\n    }\n}\n",
	})
	gitInitCommit(t, root)
	out := runRootCmd(t, root, "integrate", "--apply")
	if got := readRootFile(t, root, "Sources/T/A+Scene.swift"); !strings.Contains(got, "Text(\"x\")\n                .withAppStorysOverlays()") || strings.Contains(out, "need an overlay host") {
		t.Errorf("%s\n%s", got, out)
	}
}
