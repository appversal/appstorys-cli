package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/project"
)

const (
	clipFolder = "A00000000000000000000004"
	clipSwift  = "import SwiftUI\n\n@main\nstruct ClipApp: App {\n    var body: some Scene {\n        WindowGroup { Text(\"clip\") }\n    }\n}\n"
	clipType   = "com.apple.product-type.application.on-demand-install-capable"
)

// clipApp is an app with a second application target of the type given, whose id
// and files come before the app's own.
func clipApp(t *testing.T, productType string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	src := secondTarget("Clip/Info.plist", clipFolder)(readRootFile(t, root, samplePbx))
	writeFile(t, root, samplePbx, strings.ReplaceAll(src, clipType, productType))
	writeFile(t, root, "Clip/Info.plist", plistEmpty)
	writeFile(t, root, "Clip/ClipApp.swift", clipSwift)
	gitInitCommit(t, root)
	return root
}

// An App Clip or a watch app is an application target too, but the SDK goes into
// the app: its call, its package and its key.
func TestInitSetsUpTheAppAndNotItsClip(t *testing.T) {
	for name, productType := range map[string]string{
		"an App Clip": clipType,
		"a watch app": "com.apple.product-type.application.watchapp2",
	} {
		t.Run(name, func(t *testing.T) {
			root := clipApp(t, productType)
			if out, code := runForCode(t, root, "init", "--apply"); code != 0 || strings.Contains(out, "were not linked") {
				t.Fatalf("exit %d, or a target that needs nothing is named:\n%s", code, out)
			}
			if s := readRootFile(t, root, "Clip/ClipApp.swift"); s != clipSwift {
				t.Errorf("the init call is in the other target:\n%s", s)
			}
			if s := readRootFile(t, root, sampleSwift); !strings.Contains(s, "AppStorys.initialize(") {
				t.Errorf("no init call in the app:\n%s", s)
			}
			src := readRootFile(t, root, samplePbx)
			if linked := project.PBXTargetsLinkingProduct(src, appStorysProductName); len(linked) != 1 || linked[0] != sampleTarget {
				t.Errorf("the package is linked into %v, want the app %s", linked, sampleTarget)
			}
			for target, want := range map[string]bool{sampleTarget: true, clipTarget: false} {
				for _, cfg := range project.PBXTargetBuildConfigs(src, target) {
					if _, based := project.PBXObjectAttr(src, cfg, "baseConfigurationReference"); based != want {
						t.Errorf("target %s takes the key's xcconfig: %v, want %v", target, based, want)
					}
				}
			}
			r, _ := runStatusJSON(t, root)
			wantStatus(t, r, "sdk.dependency", CheckPass)
			wantStatus(t, r, "init.key", CheckUnknown)
		})
	}
}

// A clip that compiles a file that uses the SDK needs the package as well.
func TestAClipThatUsesTheSDKNeedsThePackage(t *testing.T) {
	root := clipApp(t, clipType)
	runRootCmd(t, root, "init", "--apply")
	writeFile(t, root, "Clip/Shared.swift", "import SwiftUI\nimport AppStorys_iOS\n\nstruct Shared: View {\n    var body: some View { Text(\"x\").trackAppStorysScreen(\"Shared\") }\n}\n")
	r, _ := runStatusJSON(t, root)
	if c := wantStatus(t, r, "sdk.dependency", CheckFail); !strings.Contains(c.Reason, "1 application target(s) do not link") {
		t.Errorf("sdk.dependency = %+v, want the clip's missing link", c)
	}
}

// Where only the clip links the SDK, the CLI doesn't add a second link by itself,
// but says the app needs one.
func TestTheClipsLinkIsNotTheApps(t *testing.T) {
	root := clipApp(t, clipType)
	runRootCmd(t, root, "init", "--apply")
	src := readRootFile(t, root, samplePbx)
	// Swap the types: what was the app, which links it, is the clip now.
	src = strings.NewReplacer(clipType, "com.apple.product-type.application", "\"com.apple.product-type.application\"", "\""+clipType+"\"").Replace(src)
	writeFile(t, root, samplePbx, src)
	plan, err := planInitSwiftDependency(&App{Config: &config.Config{}, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Manual || len(plan.Suggestions) != 0 || !strings.Contains(plan.ManualWhy, "do not link") {
		t.Errorf("plan = %+v, want a step for the app's link", plan)
	}
}

// With two apps, the call goes into the one whose package and key are set up.
func TestInitSetsUpOneOfTwoApps(t *testing.T) {
	root := clipApp(t, "com.apple.product-type.application")
	src := readRootFile(t, root, samplePbx)
	// The first by id has the files that come last.
	src = strings.Replace(src, "path = Clip;", "path = Zed;", 1)
	writeFile(t, root, samplePbx, src)
	writeFile(t, root, "Zed/ZedApp.swift", strings.ReplaceAll(clipSwift, "ClipApp", "ZedApp"))
	out, _ := runForCode(t, root, "init")
	if !strings.Contains(out, "ZedApp's") && !strings.Contains(out, "+++ b/Zed/ZedApp.swift") || strings.Contains(out, "+++ b/"+sampleSwift) {
		t.Errorf("the call isn't in the target that is wired:\n%s", out)
	}
	if !strings.Contains(out, "1 application target(s) were not linked") {
		t.Errorf("the other app isn't named:\n%s", out)
	}
}

func TestBuildTakesTheAppsScheme(t *testing.T) {
	if id, ok := project.PBXAppTargetID(readRootFile(t, clipApp(t, clipType), samplePbx)); !ok || id != sampleTarget {
		t.Errorf("PBXAppTargetID() = %s, want the app %s", id, sampleTarget)
	}
}

// The overlay host is the app's as well, SwiftUI or UIKit.
func TestTheOverlayGoesOnTheAppAndNotItsClip(t *testing.T) {
	root := clipApp(t, clipType)
	out, _ := runForCode(t, root, "integrate", "--diff")
	if strings.Contains(out, "+++ b/Clip/ClipApp.swift") || !strings.Contains(out, ".withAppStorysOverlays()") || !strings.Contains(out, "+++ b/"+sampleSwift) {
		t.Errorf("the overlay isn't on the app's root view:\n%s", out)
	}

	writeFile(t, root, sampleSwift, "import UIKit\n\n@main\nclass AppDelegate: UIResponder, UIApplicationDelegate {\n    var window: UIWindow?\n    func application(_ application: UIApplication, didFinishLaunchingWithOptions o: [UIApplication.LaunchOptionsKey: Any]?) -> Bool {\n        window = UIWindow()\n        window?.makeKeyAndVisible()\n        return true\n    }\n}\n")
	out, _ = runForCode(t, root, "integrate", "--diff")
	if strings.Contains(out, ".withAppStorysOverlays()") || !strings.Contains(out, "AppStorys.attachOverlaysToKeyWindow()") {
		t.Errorf("the overlay isn't on the UIKit app's window:\n%s", out)
	}
	if out, _ = runForCode(t, root, "init"); strings.Contains(out, "+++ b/Clip/ClipApp.swift") || !strings.Contains(out, "+++ b/"+sampleSwift) {
		t.Errorf("the init call isn't in the app delegate:\n%s", out)
	}
}
