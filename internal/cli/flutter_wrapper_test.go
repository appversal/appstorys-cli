package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// integratedApp is the stateless fixture after `integrate`, with wrapper in
// place of the lib/appstorys_screen.dart it wrote ("" removes the file).
func integratedApp(t *testing.T, wrapper string) string {
	t.Helper()
	dir := t.TempDir()
	copyDir(t, statelessFixture, dir)
	applyFlutterIntegrate(t, dir)
	if wrapper == "" {
		if err := os.Remove(filepath.Join(dir, flutterWrapperFile)); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	writeFile(t, dir, flutterWrapperFile, wrapper)
	return dir
}

func applyFlutterIntegrate(t *testing.T, dir string) {
	t.Helper()
	app := testApp(t, dir)
	info, _ := mustDetect(t, app, "flutter")
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	s, err := integratePlatform(app, info, sites)
	if err != nil {
		t.Fatal(err)
	}
	if err := applySuggestions(dir, s); err != nil {
		t.Fatal(err)
	}
}

func shippedWrapper(t *testing.T, version string) string {
	t.Helper()
	data, err := os.ReadFile("../../testdata/flutter-wrappers/" + version + ".dart.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func readWrapper(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, flutterWrapperFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// statusLine is the line of `status` for a check, "" when there is none.
func statusLine(t *testing.T, dir, id string) string {
	t.Helper()
	for _, l := range strings.Split(runRootCmdAllowFail(t, dir, "status"), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[1] == id {
			return l
		}
	}
	return ""
}

// An app integrated by an older CLI has every route wrapped already, so the
// wrapper file is the only thing left to change.
func TestIntegrateFlutterRefreshesShippedWrapper(t *testing.T) {
	reformatted := strings.ReplaceAll(shippedWrapper(t, "v1.0.0"),
		"const AppStorysScreen({super.key, required this.name, required this.child});",
		"const AppStorysScreen({\n    super.key,\n    required this.name,\n    required this.child,\n  });")
	for name, old := range map[string]string{
		"1.0.0":              shippedWrapper(t, "v1.0.0"),
		"1.0.1":              shippedWrapper(t, "v1.0.1"),
		"patched by hand":    shippedWrapper(t, "tickermode-patch"),
		"1.0.0, dart format": reformatted,
		"1.0.0, CRLF":        strings.ReplaceAll(shippedWrapper(t, "v1.0.0"), "\n", "\r\n"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := integratedApp(t, old)
			if l := statusLine(t, dir, "screen.wrapper"); !strings.HasPrefix(l, "fail") || !strings.Contains(l, "integrate") {
				t.Errorf("status on an outdated wrapper = %q, want a failure that points at integrate", l)
			}
			applyFlutterIntegrate(t, dir)
			if got := readWrapper(t, dir); got != flutterWrapperSource {
				t.Errorf("the wrapper was not replaced:\n%s", got)
			}
			if l := statusLine(t, dir, "screen.wrapper"); !strings.HasPrefix(l, "pass") {
				t.Errorf("status after the refresh = %q, want pass", l)
			}
			if out := runRootCmd(t, dir, "integrate"); !strings.Contains(out, "No integration gaps found") {
				t.Errorf("integrate after the refresh still has something to do:\n%s", out)
			}
		})
	}
}

func TestIntegrateFlutterRefreshDiffShowsBothSides(t *testing.T) {
	out := runRootCmd(t, integratedApp(t, shippedWrapper(t, "v1.0.1")), "integrate", "--diff")
	for _, want := range []string{"--- a/" + flutterWrapperFile, "-  void didPopNext() {", "+  static void _report() {"} {
		if !strings.Contains(out, want) {
			t.Errorf("integrate --diff lacks %q:\n%s", want, out)
		}
	}
}

// Deleting the file and running integrate again must give it back: the routes
// still use it, and the app doesn't compile without it.
func TestIntegrateFlutterRecreatesMissingWrapper(t *testing.T) {
	dir := integratedApp(t, "")
	if l := statusLine(t, dir, "screen.wrapper"); !strings.HasPrefix(l, "fail") || !strings.Contains(l, "integrate") {
		t.Errorf("status without the wrapper file = %q, want a failure that points at integrate", l)
	}
	applyFlutterIntegrate(t, dir)
	if got := readWrapper(t, dir); got != flutterWrapperSource {
		t.Errorf("the wrapper was not recreated:\n%s", got)
	}
}

// A generated file the developer changed is theirs: never overwritten, but
// status and integrate say it is from an older version.
func TestIntegrateFlutterKeepsEditedWrapper(t *testing.T) {
	edited := strings.Replace(shippedWrapper(t, "v1.0.0"), "RepaintBoundary(", "RepaintBoundary(key: myKey, ", 1)
	dir := integratedApp(t, edited)
	if l := statusLine(t, dir, "screen.wrapper"); !strings.HasPrefix(l, "warn") {
		t.Errorf("status on an edited old wrapper = %q, want a warning", l)
	}
	if out := runRootCmd(t, dir, "integrate"); !strings.Contains(out, flutterWrapperFile) || strings.Contains(out, "No integration gaps found") {
		t.Errorf("integrate says nothing about the edited old wrapper:\n%s", out)
	}
	applyFlutterIntegrate(t, dir)
	if got := readWrapper(t, dir); got != edited {
		t.Errorf("integrate changed an edited wrapper:\n%s", got)
	}
}

func TestStatusFlutterEditedCurrentWrapperPasses(t *testing.T) {
	dir := integratedApp(t, strings.Replace(flutterWrapperSource, "RepaintBoundary(", "RepaintBoundary(key: myKey, ", 1))
	if l := statusLine(t, dir, "screen.wrapper"); !strings.HasPrefix(l, "pass") {
		t.Errorf("status on an edited current wrapper = %q, want pass", l)
	}
}

// No wrapper and nothing that uses one: no check to show.
func TestStatusFlutterNoWrapperCheckBeforeIntegrate(t *testing.T) {
	dir := t.TempDir()
	copyDir(t, statelessFixture, dir)
	for _, id := range []string{"screen.wrapper", "screen.observer"} {
		if l := statusLine(t, dir, id); l != "" {
			t.Errorf("status shows %s before integrate: %s", id, l)
		}
	}
}

// Code that waits for AppStorys.routeObserver does nothing until the observer
// is registered on a navigator. A comment that names it doesn't register it.
func TestStatusFlutterUnregisteredObserver(t *testing.T) {
	dir := integratedApp(t, shippedWrapper(t, "v1.0.1"))
	if l := statusLine(t, dir, "screen.observer"); !strings.HasPrefix(l, "fail") || !strings.Contains(l, "appstorys_screen.dart") {
		t.Errorf("status with the observer unregistered = %q, want a failure at the subscriber", l)
	}
	writeFile(t, dir, "lib/nav.dart", "import 'package:appstorys_sdk_3_0/appstorys.dart';\n// observers: [AppStorys.routeObserver]\n")
	if l := statusLine(t, dir, "screen.observer"); !strings.HasPrefix(l, "fail") {
		t.Errorf("a comment counted as registering the observer: %q", l)
	}
	writeFile(t, dir, "lib/nav.dart", "import 'package:appstorys_sdk_3_0/appstorys.dart';\nfinal observers = [AppStorys.routeObserver];\n")
	if l := statusLine(t, dir, "screen.observer"); !strings.HasPrefix(l, "pass") {
		t.Errorf("status with the observer registered = %q, want pass", l)
	}
}

// The current wrapper sees tabs and closed pages by itself.
func TestFlutterWrapperNeedsNoObserver(t *testing.T) {
	dir := integratedApp(t, flutterWrapperSource)
	if l := statusLine(t, dir, "screen.observer"); l != "" {
		t.Errorf("status asks about an observer nothing uses: %s", l)
	}
	fresh := t.TempDir()
	copyDir(t, statelessFixture, fresh)
	if out := runRootCmd(t, fresh, "integrate", "--diff"); strings.Contains(out, "routeObserver") {
		t.Errorf("integrate still asks for the route observer:\n%s", out)
	}
}

// trackScreen in initState runs once, so a screen someone comes back to would
// keep the other screen's campaigns: a stateful screen with a Stack is wrapped
// like any other.
func TestIntegrateFlutterWrapsStatefulScreenWithStack(t *testing.T) {
	dir := t.TempDir()
	copyDir(t, statelessFixture, dir)
	writeFile(t, dir, "lib/screens/cart.dart", `import 'package:flutter/material.dart';

class MyCart extends StatefulWidget {
  const MyCart({super.key});
  @override
  State<MyCart> createState() => _MyCartState();
}

class _MyCartState extends State<MyCart> {
  @override
  Widget build(BuildContext context) => Stack(children: [const Text('cart')]);
}
`)
	applyFlutterIntegrate(t, dir)
	main, _ := os.ReadFile(filepath.Join(dir, "lib/main.dart"))
	if !strings.Contains(string(main), `AppStorysScreen(name: "My Cart", child: const MyCart())`) {
		t.Errorf("the stateful screen is not wrapped:\n%s", main)
	}
	cart, _ := os.ReadFile(filepath.Join(dir, "lib/screens/cart.dart"))
	if strings.Contains(string(cart), "AppStorys") {
		t.Errorf("the screen is also tracked in its own file:\n%s", cart)
	}
}
