package cli

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/suggest"
)

// cliRun runs a command on an app written to a temporary folder.
func cliRun(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	out, _, err := run(t, append([]string{"--root", root}, args...)...)
	return out, err
}

func withFiles(base map[string]string, more ...string) map[string]string {
	out := maps.Clone(base)
	for i := 0; i < len(more); i += 2 {
		out[more[i]] = more[i+1]
	}
	return out
}

// Files that exclude names, or include doesn't, are left out of every command
// that reads source.
func TestIncludeAndExclude(t *testing.T) {
	apps := map[string]struct {
		files map[string]string
		dir   string // holds the file to leave out
		keep  string // holds the rest
	}{
		"android": {withFiles(legacyAndroid(androidDep, androidImport, `AppStorys.initialize(token = BuildConfig.T)`),
			"app/src/main/AndroidManifest.xml", `<manifest xmlns:android="http://schemas.android.com/apk/res/android"><application android:name=".App"><activity android:name=".HomeActivity"/><activity android:name=".old.OldActivity"/></application></manifest>`,
			"app/src/main/java/com/app/HomeActivity.kt", "package com.app\nimport androidx.appcompat.app.AppCompatActivity\nclass HomeActivity : AppCompatActivity() {\n  override fun onCreate(b: Bundle?) {\n    super.onCreate(b)\n  }\n}\n",
			"app/src/main/java/com/app/old/OldActivity.kt", "package com.app.old\nimport androidx.appcompat.app.AppCompatActivity\nimport com.appversal.appstorys.AppStorys\nclass OldActivity : AppCompatActivity() {\n  override fun onCreate(b: Bundle?) {\n    super.onCreate(b)\n    AppStorys.trackEvents(event = \"old_event\")\n  }\n}\n",
		), "app/src/main/java/com/app/old", "app/src/main/java/com/app/*.kt"},
		"flutter": {withFiles(legacyFlutter("appstorys_sdk_3_0: ^5.0.2", flutterURI, "AppStorys.initialize('a', 'b', 'u');"),
			"lib/home.dart", stateful("Home", ""),
			"lib/old/old.dart", stateful("Old", "AppStorys.trackEvents(event: 'old_event');"),
			"lib/routes.dart", "import 'package:flutter/material.dart';\nimport 'home.dart';\nimport 'old/old.dart';\nfinal routes = {'/home': (c) => const HomeScreen(), '/old': (c) => const OldScreen()};\nfinal app = MaterialApp(routes: {'/home': (c) => const HomeScreen(), '/old': (c) => const OldScreen()});\n",
		), "lib/old", "lib/*.dart"},
		"react-native": {withFiles(legacyRN(rnDep("5.0.4"), rnSDKImport, "AppStorys.initialize('k');"),
			"App.tsx", "import React from 'react';\n"+rnSDKImport+"import {createStackNavigator} from '@react-navigation/stack';\nimport {HomeScreen} from './src/Home';\nimport {OldScreen} from './src/old/Old';\nconst Stack = createStackNavigator();\nAppStorys.initialize('k');\nexport default function App() {\n  return <Stack.Navigator><Stack.Screen name=\"Home\" component={HomeScreen} /><Stack.Screen name=\"Old\" component={OldScreen} /></Stack.Navigator>;\n}\n",
			"src/Home.tsx", "export function HomeScreen() {\n  return <View />;\n}\n",
			"src/old/Old.tsx", "export function OldScreen() {\n  AppStorys.trackEvent('old_event');\n  return <View />;\n}\n",
		), "src/old", "/*.*, src/Home.tsx"},
		"ios": {withFiles(legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`),
			"Sources/A/HomeViewController.swift", "import UIKit\nclass HomeViewController: UIViewController {\n  override func viewDidLoad() {\n    super.viewDidLoad()\n  }\n}\n",
			"Sources/A/Old/OldViewController.swift", "import UIKit\nclass OldViewController: UIViewController {\n  override func viewDidLoad() {\n    super.viewDidLoad()\n    AppStorys.triggerEvent(\"old_event\")\n  }\n}\n",
		), "Sources/A/Old", "Sources/A/*.swift"},
	}
	commands := [][]string{
		{"scan", "--format", "json"}, {"doctor", "--format", "json"}, {"validate"},
		{"integrate", "--format", "json"}, {"status", "--format", "json"}, {"events", "list"},
	}
	for name, app := range apps {
		t.Run(name, func(t *testing.T) {
			all := writeFiles(t, app.files)
			seen := 0
			for _, c := range commands {
				out, _ := cliRun(t, all, c...)
				if strings.Contains(out, app.dir+"/") || strings.Contains(out, "old_event") {
					seen++
				}
				if c[0] == "integrate" && !strings.Contains(out, "Home") && !strings.Contains(out, "home") {
					t.Fatalf("the test app gets no suggestion for its home screen:\n%s", out)
				}
			}
			if seen < 4 {
				t.Fatalf("without a config only %d commands mention %s", seen, app.dir)
			}
			for what, cfg := range map[string]string{
				"exclude": "exclude: [" + app.dir + "]\n",
				"include": "include: ['" + strings.ReplaceAll(app.keep, ", ", "', '") + "']\n",
			} {
				root := writeFiles(t, withFiles(app.files, ".appstorys-cli.yaml", "version: 1\n"+cfg))
				for _, c := range commands {
					out, err := cliRun(t, root, c...)
					if out == "" {
						t.Errorf("%s: %s says nothing (%v)", what, c[0], err)
					}
					if strings.Contains(out, "OldActivity") || strings.Contains(out, "OldScreen") || strings.Contains(out, app.dir+"/") || strings.Contains(out, "old_event") {
						t.Errorf("%s: %s still reads %s:\n%s", what, c[0], app.dir, out)
					}
					if c[0] == "integrate" && !strings.Contains(strings.ToLower(out), "home") {
						t.Errorf("%s: the home screen is gone too:\n%s", what, out)
					}
					if c[0] == "status" && !strings.Contains(out, "left out by") {
						t.Errorf("%s: status doesn't say files were left out:\n%s", what, out)
					}
				}
			}
		})
	}
}

func stateful(name, call string) string {
	imp := ""
	if call != "" {
		imp = "import '" + flutterURI + "';\n"
	}
	return "import 'package:flutter/material.dart';\n" + imp + "class " + name + "Screen extends StatefulWidget {\n  const " + name + "Screen({super.key});\n  @override\n  State<" + name + "Screen> createState() => _" + name + "State();\n}\nclass _" + name + "State extends State<" + name + "Screen> {\n  @override\n  void initState() {\n    super.initState();\n    " + call + "\n  }\n  @override\n  Widget build(BuildContext context) {\n    return Scaffold(body: Text('x'));\n  }\n}\n"
}

// An excluded file isn't searched for calls, but a name it declares is still
// one the other files use.
func TestExcludedFilesStillResolveNames(t *testing.T) {
	files := withFiles(legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`),
		"Sources/A/Gen/Names.swift", "enum Names { static let opened = \"opened\" }\n",
		"Sources/A/B.swift", iosSDKImport+"func f() { AppStorys.triggerEvent(Names.opened) }\n",
		".appstorys-cli.yaml", "exclude: [Gen]\n")
	if out, _ := cliRun(t, writeFiles(t, files), "scan", "--format", "json"); !strings.Contains(out, `"opened"`) {
		t.Errorf("the event's name is lost:\n%s", out)
	}
}

// An entry point that is excluded isn't where init goes.
func TestInitSkipsExcludedFiles(t *testing.T) {
	files := withFiles(legacyFlutter("appstorys_sdk_3_0: ^5.0.2", "package:flutter/widgets.dart", "print('x');"),
		"lib/main_a.dart", "void main() {\n  runApp(A());\n}\n",
		".appstorys-cli.yaml", "exclude: [lib/main.dart]\n")
	if out, err := cliRun(t, writeFiles(t, files), "init"); err != nil || !strings.Contains(out, "lib/main_a.dart") {
		t.Errorf("init = %v\n%s", err, out)
	}
}

func TestConfigPlatforms(t *testing.T) {
	both := withFiles(legacyFlutter("appstorys_sdk_3_0: ^5.0.2", flutterURI, "AppStorys.initialize('a', 'b', 'u');"))
	for rel, src := range legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`) {
		both[rel] = src
	}
	platforms := func(cfg string, args ...string) (string, error) {
		files := withFiles(both, ".appstorys-cli.yaml", "version: 1\n"+cfg)
		return cliRun(t, writeFiles(t, files), args...)
	}
	list := func(cfg string) []string {
		out, _ := platforms(cfg, "status", "--format", "json")
		var r struct{ Data StatusReport }
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v:\n%s", err, out)
		}
		return r.Data.Platforms
	}
	if got := list(""); len(got) != 2 {
		t.Fatalf("Platforms = %v, want both", got)
	}
	if got := list("platforms: [ios]\n"); len(got) != 1 || got[0] != "ios" {
		t.Errorf("Platforms = %v, want ios", got)
	}
	if out, _ := platforms("platforms: [ios]\n", "scan", "--platform", "flutter"); !strings.Contains(out, "lib/main.dart") {
		t.Errorf("--platform doesn't win:\n%s", out)
	}
	if _, err := platforms("platforms: [windows]\n", "scan"); err == nil || !strings.Contains(err.Error(), "windows") {
		t.Errorf("an unknown platform: err = %v", err)
	}
	if _, err := platforms("platforms: [android]\n", "scan"); err == nil || !strings.Contains(err.Error(), ".appstorys-cli.yaml") {
		t.Errorf("a platform the app isn't: err = %v", err)
	}
}

// config check shows what each filter matches, so a misspelled folder stands out.
func TestConfigCheckCountsFilteredFiles(t *testing.T) {
	files := withFiles(legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`),
		"Sources/A/Old/B.swift", "import SwiftUI\n",
		".appstorys-cli.yaml", "exclude: [Old, Nowhere]\n")
	out, err := cliRun(t, writeFiles(t, files), "config", "check")
	wantExit(t, err, ExitFindings)
	for _, want := range []string{"exclude: Old", "exclude: Nowhere", "0 (!)"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func suggestionAnchors(s []suggest.Suggestion) string {
	var out []string
	for _, x := range s {
		out = append(out, x.File+" "+x.Anchor)
	}
	return strings.Join(out, ", ")
}

// An import goes with the calls that need it, whatever its own confidence.
func TestFilteringKeepsImportsWithTheirCalls(t *testing.T) {
	imp := func(file, anchor string, kind string) suggest.Suggestion {
		return suggest.Suggestion{ID: file + anchor, Kind: kind, File: file, Anchor: anchor, Snippet: "import x\n", Confidence: 0.9}
	}
	call := func(file, anchor, kind, snippet string, confidence float64) suggest.Suggestion {
		return suggest.Suggestion{ID: file + anchor, Kind: kind, File: file, Anchor: anchor, Snippet: snippet, Confidence: confidence}
	}
	const sdk, wrapper = "import-com.appversal.appstorys.AppStorys", "import-package:shop/appstorys_screen.dart"
	kt := []suggest.Suggestion{imp("A.kt", sdk, "screen"), call("A.kt", "a", "screen", "AppStorys.getScreenCampaigns()", 0.6), call("A.kt", "o", "overlay-host", "overlayElements()", 0.95)}
	dart := []suggest.Suggestion{
		call("lib/appstorys_screen.dart", flutterWrapperAnchor, "screen", "class AppStorysScreen", 0.6),
		call("lib/a.dart", "wrap:/a", "screen", "AppStorysScreen(", 0.6), imp("lib/a.dart", wrapper, "screen"),
		call("lib/b.dart", "b", "overlay-host", "...AppStorys.overlayElements()", 0.7), imp("lib/b.dart", "import-"+flutterURI, "screen"),
	}
	for name, tc := range map[string]struct {
		all  []suggest.Suggestion
		only string
		min  float64
		id   string
		want string
	}{
		"the call is dropped":         {kt, "", 0.7, "", "A.kt o"},
		"the call is kept":            {kt, "", 0.6, "", "A.kt " + sdk + ", A.kt a, A.kt o"},
		"the import is less sure":     {[]suggest.Suggestion{{File: "A.kt", Anchor: sdk, Confidence: 0.5}, call("A.kt", "a", "screen", "AppStorys.x()", 0.9)}, "", 0.8, "", "A.kt " + sdk + ", A.kt a"},
		"an import alone":             {kt[:1], "", 0.7, "", "A.kt " + sdk},
		"by kind":                     {dart, "overlay", 0, "", "lib/b.dart b, lib/b.dart import-" + flutterURI},
		"the wrapper goes with wraps": {dart, "", 0.7, "", "lib/b.dart b, lib/b.dart import-" + flutterURI},
		"one call by ID":              {kt, "", 0, "A.kta", "A.kt " + sdk + ", A.kt a"},
		"one wrap by ID":              {dart, "", 0, "lib/a.dartwrap:/a", "lib/appstorys_screen.dart " + flutterWrapperAnchor + ", lib/a.dart wrap:/a, lib/a.dart " + wrapper},
		"one import by ID":            {kt, "", 0, "A.kt" + sdk, "A.kt " + sdk},
	} {
		got, err := filterSuggestions(tc.all, tc.only, tc.min, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if s := suggestionAnchors(got); s != tc.want {
			t.Errorf("%s:\ngot  %s\nwant %s", name, s, tc.want)
		}
	}
	if _, err := filterSuggestions(kt, "", 80, ""); err == nil {
		t.Error("a confidence of 80 is accepted")
	}
}

// integrate.min_confidence is the flag's default; the flag wins, 0 included.
func TestIntegrateMinConfidenceFromConfig(t *testing.T) {
	files := withFiles(legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`),
		"Sources/A/HomeViewController.swift", "import UIKit\nclass HomeViewController: UIViewController {\n  override func viewDidLoad() {\n    super.viewDidLoad()\n  }\n}\n",
		".appstorys-cli.yaml", "integrate:\n  min_confidence: 0.99\n")
	root := writeFiles(t, files)
	out, err := cliRun(t, root, "integrate")
	if err != nil || strings.Contains(out, "HomeViewController") {
		t.Errorf("min_confidence isn't used (%v):\n%s", err, out)
	}
	if !strings.Contains(out, "min_confidence") {
		t.Errorf("integrate doesn't say why suggestions are missing:\n%s", out)
	}
	if out, _ := cliRun(t, root, "integrate", "--min-confidence", "0"); !strings.Contains(out, "HomeViewController") {
		t.Errorf("the flag doesn't win:\n%s", out)
	}
}
