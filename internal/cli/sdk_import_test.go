package cli

import (
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

const ktImport = "import com.appversal.appstorys.AppStorys\n"

func androidImportApp(files map[string]string) map[string]string {
	out := map[string]string{"settings.gradle.kts": "", "build.gradle.kts": "dependencies { " + androidDep + " }\n"}
	for name, text := range files {
		out["app/src/main/java/com/app/"+name] = text
	}
	return out
}

func flutterImportApp(files map[string]string) map[string]string {
	out := map[string]string{"pubspec.yaml": "name: shop\nenvironment:\n  flutter: '>=3.0.0'\ndependencies:\n  flutter:\n    sdk: flutter\n  appstorys_sdk_3_0: ^5.0.2\n  provider: ^6.0.0\n  company_sdk:\n    git: https://example.com/x.git\n"}
	for name, text := range files {
		out["lib/"+name] = text
	}
	return out
}

func iosImportApp(files map[string]string) map[string]string {
	out := legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`)
	for name, text := range files {
		if !strings.Contains(name, "/") {
			name = "Sources/A/" + name
		}
		out[name] = text
	}
	return out
}

// A call that names AppStorys in a file that can't see it doesn't compile. What
// brings the name in some other way must not fail.
func TestSDKImportCheck(t *testing.T) {
	const (
		swiftUse = "func f() { AppStorys.triggerEvent(\"x\") }\n"
		ktUse    = "fun f() { AppStorys.trackEvents(event = \"x\") }\n"
		dartSDK  = "import 'package:appstorys_sdk_3_0/appstorys.dart';\n"
		dartUse  = "void f() { AppStorys.trackEvents(event: 'x'); }\n"
	)
	one := func(name, src string) map[string]string { return map[string]string{name: src} }
	for _, tc := range []struct {
		name  string
		files map[string]string
		fail  string // the file the check names, "" for a pass
	}{
		{"ios, none", iosImportApp(one("B.swift", "import SwiftUI\n"+swiftUse)), "Sources/A/B.swift"},
		{"ios, in a comment", iosImportApp(one("B.swift", "// import AppStorys_iOS\n"+swiftUse)), "Sources/A/B.swift"},
		{"ios, imported", iosImportApp(one("B.swift", "import AppStorys_iOS\n"+swiftUse)), ""},
		{"ios, conditional", iosImportApp(one("B.swift", "#if canImport(AppStorys_iOS)\nimport AppStorys_iOS\n#endif\n"+swiftUse)), ""},
		{"ios, with an attribute", iosImportApp(one("B.swift", "@preconcurrency import AppStorys_iOS\n"+swiftUse)), ""},
		{"ios, one type", iosImportApp(one("B.swift", "import class AppStorys_iOS.AppStorys\n"+swiftUse)), ""},
		{"ios, re-exported", iosImportApp(map[string]string{"B.swift": swiftUse, "Exports.swift": "@_exported import AppStorys_iOS\n"}), ""},
		{"ios, the app's own AppStorys", iosImportApp(map[string]string{"B.swift": swiftUse, "Own.swift": "enum AppStorys { static func triggerEvent(_ s: String) {} }\n"}), ""},
		// Swift finds a view modifier through any file's import in the module.
		{"ios, a modifier only", iosImportApp(one("B.swift", "import SwiftUI\nstruct B: View { var body: some View { Text(\"b\").trackAppStorysScreen(\"B\") } }\n")), ""},
		{"ios, a mention only", iosImportApp(one("B.swift", "let s = \"AppStorys.triggerEvent\" // AppStorys.triggerEvent(\"x\")\n")), ""},

		{"android, none", androidImportApp(one("B.kt", "package com.app\n"+ktUse)), "app/src/main/java/com/app/B.kt"},
		{"android, imported", androidImportApp(one("B.kt", "package com.app\n"+ktImport+ktUse)), ""},
		{"android, its package", androidImportApp(one("B.kt", "package com.app\nimport com.appversal.appstorys.*\n"+ktUse)), ""},
		{"android, in full", androidImportApp(one("B.kt", "package com.app\nfun f() { com.appversal.appstorys.AppStorys.trackEvents(event = \"x\") }\n")), ""},
		{"android, imported under another name", androidImportApp(one("B.kt", "package com.app\nimport com.appversal.appstorys.AppStorys as AS\n"+ktUse)), "app/src/main/java/com/app/B.kt"},
		{"android, an alias in the same package", androidImportApp(map[string]string{"B.kt": "package com.app\n" + ktUse, "Alias.kt": "package com.app\ntypealias AppStorys = com.appversal.appstorys.AppStorys\n"}), ""},
		{"android, a library's package", androidImportApp(one("B.kt", "package com.app\nimport com.company.sdk.*\n"+ktUse)), ""},
		{"android, a package that can't have it", androidImportApp(map[string]string{"B.kt": "package com.app\nimport androidx.compose.runtime.*\nimport com.app.ui.*\n" + ktUse, "Ui.kt": "package com.app.ui\nclass Ui\n"}), "app/src/main/java/com/app/B.kt"},

		{"flutter, none", flutterImportApp(one("b.dart", "import 'package:flutter/widgets.dart';\nimport 'package:provider/provider.dart';\n"+dartUse)), "lib/b.dart"},
		{"flutter, imported", flutterImportApp(one("b.dart", dartSDK+dartUse)), ""},
		{"flutter, under a prefix", flutterImportApp(one("b.dart", "import 'package:appstorys_sdk_3_0/appstorys.dart' as sdk;\n"+dartUse)), "lib/b.dart"},
		{"flutter, re-exported", flutterImportApp(map[string]string{"b.dart": "import 'package:shop/all.dart';\n" + dartUse, "all.dart": "export 'src/sdk.dart';\n", "src/sdk.dart": "export 'package:appstorys_sdk_3_0/appstorys.dart';\n"}), ""},
		{"flutter, a file that exports something else", flutterImportApp(map[string]string{"b.dart": "import 'all.dart';\n" + dartUse, "all.dart": dartSDK + "export 'package:provider/provider.dart';\n"}), "lib/b.dart"},
		{"flutter, a part of a library that imports it", flutterImportApp(map[string]string{"a.dart": dartSDK + "part 'b.dart';\n", "b.dart": "part of 'a.dart';\n" + dartUse}), ""},
		{"flutter, a part of a library that doesn't", flutterImportApp(map[string]string{"a.dart": "part 'b.dart';\n", "b.dart": "part of 'a.dart';\n" + dartUse}), "lib/b.dart"},
		{"flutter, a private package", flutterImportApp(one("b.dart", "import 'package:company_sdk/all.dart';\n"+dartUse)), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := legacyCheck(t, tc.files, "sdk.import")
			if c == nil {
				t.Fatal("no sdk.import check")
			}
			if tc.fail == "" && c.Status != CheckPass || tc.fail != "" && (c.Status != CheckFail || c.File != tc.fail) {
				t.Errorf("sdk.import = %+v, want a failure in %q", c, tc.fail)
			}
			if tc.fail != "" && !strings.Contains(c.Manual, "import") {
				t.Errorf("Manual = %q", c.Manual)
			}
		})
	}
}

// A star import the CLI can't look into is said, not passed in silence.
func TestSDKImportSaysWhatItCannotTell(t *testing.T) {
	c := legacyCheck(t, androidImportApp(map[string]string{"B.kt": "package com.app\nimport com.company.sdk.*\nfun f() { AppStorys.trackEvents(event = \"x\") }\n"}), "sdk.import")
	if c == nil || !strings.Contains(c.Reason, "B.kt") {
		t.Errorf("sdk.import = %+v, want it to name the file it couldn't check", c)
	}
}

// Modifiers alone still need the module imported somewhere.
func TestSDKImportNowhereInAnIOSApp(t *testing.T) {
	files := map[string]string{
		"Package.swift":     "import PackageDescription\nlet package = Package(name: \"A\", dependencies: [.package(url: \"https://github.com/appversal/Appstorys_iOS\", from: \"5.0.6\")])\n",
		"Sources/A/B.swift": "import SwiftUI\nstruct B: View { var body: some View { Text(\"b\").trackAppStorysScreen(\"B\") } }\n",
	}
	if c := legacyCheck(t, files, "sdk.import"); c == nil || c.Status != CheckFail {
		t.Errorf("sdk.import = %+v, want fail", c)
	}
}

// doctor and validate used to pass an app that can't compile.
func TestDoctorAndValidateReportWhatDoesNotCompile(t *testing.T) {
	unlinked := legacyIOS("", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`)
	noImport := iosImportApp(map[string]string{"B.swift": "func f() { AppStorys.triggerEvent(\"x\") }\n"})
	for name, tc := range map[string]struct {
		files       map[string]string
		check, rule string
	}{
		"the package isn't there": {unlinked, "sdk-dependency", "sdk-not-linked"},
		"a file doesn't import":   {noImport, "sdk-import", "sdk-import-missing"},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeFiles(t, tc.files)
			out, _, err := run(t, "--root", root, "doctor")
			wantExit(t, err, ExitFindings)
			if !strings.Contains(out, tc.check) {
				t.Errorf("doctor has no %s row:\n%s", tc.check, out)
			}
			for _, cmd := range []string{"validate", "lint"} {
				out, _, err = run(t, "--root", root, cmd)
				wantExit(t, err, ExitFindings)
				if !strings.Contains(out, tc.rule) {
					t.Errorf("%s has no %s finding:\n%s", cmd, tc.rule, out)
				}
			}
			writeFile(t, root, ".appstorys-cli.yaml", "version: 1\nrules: { "+tc.rule+": off }\n")
			if out, _, err = run(t, "--root", root, "validate"); err != nil || strings.Contains(out, tc.rule) {
				t.Errorf("rules can't turn %s off: %v\n%s", tc.rule, err, out)
			}
		})
	}
}

// What init and integrate write on Android has the import the check asks for.
func TestAndroidEditsImportTheSDK(t *testing.T) {
	files := map[string]string{
		"settings.gradle.kts":                       "",
		"build.gradle.kts":                          "",
		"app/src/main/AndroidManifest.xml":          `<manifest package="com.app"><application android:name=".Shop"><activity android:name=".MainActivity"/></application></manifest>`,
		"app/src/main/java/com/app/Shop.kt":         "package com.app\n\nimport android.app.Application\n\nclass Shop : Application() {\n    override fun onCreate() {\n        super.onCreate()\n    }\n}\n",
		"app/src/main/java/com/app/MainActivity.kt": "package com.app\n\nimport android.app.Activity\n\nclass MainActivity : Activity() {\n    override fun onResume() {\n        super.onResume()\n    }\n}\n",
	}
	root := writeFiles(t, files)
	gitInitCommit(t, root)
	runRootCmd(t, root, "init", "--apply")
	gitCommitNew(t, root)
	runRootCmd(t, root, "integrate", "--apply")
	for _, f := range []string{"Shop.kt", "MainActivity.kt"} {
		if got := readRootFile(t, root, "app/src/main/java/com/app/"+f); strings.Count(got, ktImport) != 1 || !strings.Contains(got, "AppStorys.") {
			t.Errorf("%s:\n%s", f, got)
		}
	}
	report, _ := runStatusJSON(t, root)
	wantStatus(t, report, "sdk.import", CheckPass)
	app := testApp(t, root)
	info, _ := mustDetect(t, app, project.Android)
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := planIntegrateAndroid(app, sites); err != nil || len(s) != 0 {
		t.Errorf("a second integrate proposes %+v, %v", s, err)
	}
}
