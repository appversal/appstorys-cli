package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tabNavigatorFixture is a MaterialApp routes app whose tab shell keeps a
// nested Navigator per tab in an IndexedStack, like smooth-app's
// lib/widgets/tab_navigator.dart.
const tabNavigatorFixture = "../../testdata/fixtures/flutter/tab-navigator-app"

// The observer step names the nested-Navigator caveat and the file that builds
// the nested Navigator, so the developer knows the root observer can't cover
// the tab shell.
func TestIntegrateFlutterObserverStepCaveatsNestedNavigator(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, tabNavigatorFixture, dst)
	out := runRootCmd(t, dst, "integrate", "--diff")
	if !strings.Contains(out, "AppStorys.routeObserver") {
		t.Fatalf("integrate does not print the route-observer step:\n%s", out)
	}
	if !strings.Contains(out, "nested `Navigator`") || !strings.Contains(out, "tab's own selection handler") {
		t.Errorf("integrate does not caveat the observer step for a nested Navigator:\n%s", out)
	}
	if !strings.Contains(out, "lib/widgets/tab_navigator.dart builds one") {
		t.Errorf("the caveat does not name the file that builds the nested Navigator:\n%s", out)
	}
}

// An app without a nested Navigator gets the plain observer step, no caveat.
func TestIntegrateFlutterObserverStepWithoutNestedNavigator(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, statelessFixture, dst)
	out := runRootCmd(t, dst, "integrate", "--diff")
	if !strings.Contains(out, "AppStorys.routeObserver") {
		t.Fatalf("integrate does not print the route-observer step:\n%s", out)
	}
	if strings.Contains(out, "nested `Navigator`") || strings.Contains(out, "selection handler") {
		t.Errorf("integrate caveats the observer step for an app with no nested Navigator:\n%s", out)
	}
}

// The step is only printed when the wrapper is suggested at all, so an app
// with no nested Navigator and no wrapper suggestion prints neither.
func TestIntegrateNestedNavigatorCaveatOnlyWithObserverStep(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, "../../testdata/fixtures/flutter/events-app", dst)
	out := runRootCmd(t, dst, "integrate", "--diff")
	if strings.Contains(out, "nested `Navigator`") {
		t.Errorf("the nested-Navigator caveat is printed without the observer step:\n%s", out)
	}
}

// Navigator.of and Navigator.push look a navigator up, they don't build one:
// an app that only calls those has no nested Navigator and no caveat.
func TestFlutterNestedNavigatorFileIgnoresMemberCalls(t *testing.T) {
	dst := t.TempDir()
	lib := filepath.Join(dst, "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	main := "import 'package:flutter/material.dart';\n" +
		"class Home extends StatelessWidget {\n" +
		"  @override\n" +
		"  Widget build(BuildContext context) {\n" +
		"    return TextButton(\n" +
		"      child: const Text('go'),\n" +
		"      onPressed: () => Navigator.of(context).push(\n" +
		"        MaterialPageRoute(builder: (context) => const Scaffold()),\n" +
		"      ),\n" +
		"    );\n" +
		"  }\n" +
		"}\n"
	if err := os.WriteFile(filepath.Join(lib, "main.dart"), []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	// allSourceFiles needs a Flutter app to list lib/: pubspec.yaml is enough.
	pubspec := "name: member_calls\nenvironment:\n  sdk: '>=3.0.0 <4.0.0'\n  flutter: \">=3.0.0\"\ndependencies:\n  flutter:\n    sdk: flutter\n"
	if err := os.WriteFile(filepath.Join(dst, "pubspec.yaml"), []byte(pubspec), 0o644); err != nil {
		t.Fatal(err)
	}
	app := testApp(t, dst)
	nested, err := flutterNestedNavigatorFile(app)
	if err != nil {
		t.Fatal(err)
	}
	if nested != "" {
		t.Errorf("flutterNestedNavigatorFile() = %q, want \"\" for Navigator.of/push calls", nested)
	}
}

// The detection names the lib/ file whose code constructs the nested Navigator.
func TestFlutterNestedNavigatorFileFindsConstructor(t *testing.T) {
	dst := t.TempDir()
	for _, f := range []string{"lib", "lib/widgets"} {
		if err := os.MkdirAll(filepath.Join(dst, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pubspec := "name: nested_nav\nenvironment:\n  sdk: '>=3.0.0 <4.0.0'\n  flutter: \">=3.0.0\"\ndependencies:\n  flutter:\n    sdk: flutter\n"
	if err := os.WriteFile(filepath.Join(dst, "pubspec.yaml"), []byte(pubspec), 0o644); err != nil {
		t.Fatal(err)
	}
	main := "import 'package:flutter/material.dart';\nvoid main() => runApp(const MaterialApp(home: Text('hi')));\n"
	if err := os.WriteFile(filepath.Join(dst, "lib", "main.dart"), []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	tab := "import 'package:flutter/material.dart';\n" +
		"class TabNavigator extends StatelessWidget {\n" +
		"  @override\n" +
		"  Widget build(BuildContext context) {\n" +
		"    return Navigator(\n" +
		"      key: navigatorKey,\n" +
		"      onGenerateRoute: (RouteSettings routeSettings) => MaterialPageRoute<dynamic>(builder: (context) => root),\n" +
		"    );\n" +
		"  }\n" +
		"}\n"
	if err := os.WriteFile(filepath.Join(dst, "lib", "widgets", "tab_navigator.dart"), []byte(tab), 0o644); err != nil {
		t.Fatal(err)
	}
	app := testApp(t, dst)
	nested, err := flutterNestedNavigatorFile(app)
	if err != nil {
		t.Fatal(err)
	}
	if nested != "lib/widgets/tab_navigator.dart" {
		t.Errorf("flutterNestedNavigatorFile() = %q, want lib/widgets/tab_navigator.dart", nested)
	}
}
