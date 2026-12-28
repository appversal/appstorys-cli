package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

const taskApp = `import SwiftUI
import AppStorys_iOS

@main
struct MyApp: App {
    init() {
        setUp()
    }

    var body: some Scene {
        WindowGroup {
            RootView()
                .onOpenURL { url in
                    handle(url)
                }
        }
    }
}
`

// The init call goes where the SDK documents it: a .task on the root view, with
// placeholders. integrate's overlay host then follows it, at the same indent.
func TestInitSwiftWritesTheDocumentedTask(t *testing.T) {
	files := swiftAppFixture()
	files["Sources/T/App.swift"] = taskApp
	root := writeFiles(t, files)
	if err := applySuggestions(root, planInitForSwift(t, root)); err != nil {
		t.Fatal(err)
	}
	const task = `                .onOpenURL { url in
                    handle(url)
                }
                .task {
                    AppStorys.initialize(
                        apiKey: "YOUR_API_KEY",
                        userID: "YOUR_USER_ID"
                    )
                }
`
	if got := readRootFile(t, root, "Sources/T/App.swift"); !strings.Contains(got, task+"        }\n") {
		t.Fatalf("got\n%s\nwant it to hold\n%s", got, task)
	}

	app := testApp(t, root)
	info, _ := mustDetect(t, app, project.IOS)
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	host, err := planIntegrateSwift(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	if err := applySuggestions(root, host); err != nil {
		t.Fatal(err)
	}
	if got := readRootFile(t, root, "Sources/T/App.swift"); !strings.Contains(got, task+"                .withAppStorysOverlays()\n        }\n") {
		t.Errorf("the overlay host doesn't follow the task:\n%s", got)
	}
	for _, c := range []string{"init.present", "init.single", "init.location"} {
		if got := findCheck(mustStatus(t, root), c); got == nil || got.Status != CheckPass {
			t.Errorf("%s = %+v, want pass", c, got)
		}
	}
}

// Where there is no one root view to put a .task on, the call stays in the entry
// point's init, with the same placeholders.
func TestInitSwiftFallsBackToTheEntryPointsInit(t *testing.T) {
	for name, src := range map[string]string{
		"app delegate":       "import UIKit\nimport AppStorys_iOS\n\n@main\nclass AppDelegate: UIResponder, UIApplicationDelegate {\n}\n",
		"a branch as root":   "import SwiftUI\nimport AppStorys_iOS\n\n@main\nstruct MyApp: App {\n    var body: some Scene {\n        WindowGroup {\n            if ready { A() } else { B() }\n        }\n    }\n}\n",
		"scene without one":  "import SwiftUI\nimport AppStorys_iOS\n\n@main\nstruct MyApp: App {\n    var body: some Scene { MainScene() }\n}\n",
		"another App's root": "import SwiftUI\nimport AppStorys_iOS\n\nstruct Other: Scene {\n    var body: some Scene {\n        WindowGroup { X() }\n    }\n}\n\n@main\nstruct MyApp: App {\n    var body: some Scene { Other() }\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			files := swiftAppFixture()
			files["Sources/T/App.swift"] = src
			root := writeFiles(t, files)
			if err := applySuggestions(root, planInitForSwift(t, root)); err != nil {
				t.Fatal(err)
			}
			got := readRootFile(t, root, "Sources/T/App.swift")
			if strings.Contains(got, ".task") || !strings.Contains(got, "init() {") ||
				!strings.Contains(got, `AppStorys.initialize(apiKey: "YOUR_API_KEY", userID: "YOUR_USER_ID")`) {
				t.Errorf("got\n%s", got)
			}
		})
	}
}

// init creates no key file and touches no build setting: the package is all it
// writes into the project, and the steps name the placeholders.
func TestInitSwiftCreatesNoKeyFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	gitInitCommit(t, root)
	out := runRootCmd(t, root, "init", "--apply")
	for _, f := range []string{"AppStorys.xcconfig", "AppStorys-Info.plist"} {
		if _, err := os.Stat(filepath.Join(root, f)); !os.IsNotExist(err) {
			t.Errorf("%s was created", f)
		}
	}
	pbx := readRootFile(t, root, "Sample.xcodeproj/project.pbxproj")
	for _, not := range []string{"baseConfigurationReference", " INFOPLIST_FILE", "\tINFOPLIST_FILE", "xcconfig"} {
		if strings.Contains(pbx, not) {
			t.Errorf("the project file has %s", not)
		}
	}
	if !strings.Contains(pbx, "minimumVersion = 5.0.7;") {
		t.Error("the package isn't asked for from 5.0.7")
	}
	inOrder(t, out, "YOUR_API_KEY", "Sample/SampleApp.swift", "YOUR_USER_ID")
	for _, not := range []string{"xcconfig", "Info.plist", "Configured"} {
		if strings.Contains(out, not) {
			t.Errorf("the output speaks of %s:\n%s", not, out)
		}
	}
	// A second run repeats what is left.
	inOrder(t, runRootCmd(t, root, "init"), "nothing to add", "YOUR_API_KEY", "YOUR_USER_ID")
}

// A placeholder is no key, whatever the config says, and no user's id.
func TestStatusFailsOnPlaceholders(t *testing.T) {
	for name, tc := range map[string]struct {
		init, key, user string
	}{
		"both":          {`AppStorys.initialize(apiKey: "YOUR_API_KEY", userID: "YOUR_USER_ID")`, CheckFail, CheckFail},
		"the user only": {`AppStorys.initialize(apiKey: "k-1", userID: "YOUR_USER_ID")`, CheckPass, CheckFail},
		"the key only":  {`AppStorys.initialize(apiKey: "YOUR_API_KEY", userID: u)`, CheckFail, ""},
		"neither":       {`AppStorys.initialize(apiKey: "k-1", userID: u)`, CheckPass, ""},
		"no user":       {`AppStorys.initialize(apiKey: "k-1", userID: "")`, CheckPass, ""},
	} {
		for _, confirmed := range []string{"", "init:\n  key_confirmed: true\n"} {
			t.Run(name+" "+confirmed, func(t *testing.T) {
				files := legacyIOS("5.0.7", iosSDKImport, tc.init)
				if confirmed != "" {
					files[".appstorys-cli.yaml"] = confirmed
				}
				r := mustStatus(t, writeFiles(t, files))
				for id, want := range map[string]string{"init.key": tc.key, "init.user_id": tc.user} {
					got := ""
					if c := findCheck(r, id); c != nil {
						got = c.Status
					}
					if got != want {
						t.Errorf("%s = %q, want %q", id, got, want)
					}
				}
			})
		}
	}
}

// Commented-out keys between the label and its value hide neither.
func TestStatusReadsAKeyBehindComments(t *testing.T) {
	const call = "AppStorys.initialize(apiKey: /*\"fake-a\",*/ //prod\n//   \"fake-b\",//personal\n    %s,\n    userID: u)"
	for value, want := range map[string]string{`"fake-c"`: CheckPass, `"YOUR_API_KEY"`: CheckFail, `""`: CheckFail} {
		r := mustStatus(t, writeFiles(t, legacyIOS("5.0.7", iosSDKImport, strings.Replace(call, "%s", value, 1))))
		if c := findCheck(r, "init.arguments"); c == nil || c.Status != CheckPass {
			t.Errorf("%s: init.arguments = %+v, want pass", value, c)
		}
		if c := findCheck(r, "init.key"); c == nil || c.Status != want {
			t.Errorf("%s: init.key = %+v, want %s", value, c, want)
		}
	}
}
