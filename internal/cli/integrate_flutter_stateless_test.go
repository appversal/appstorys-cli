package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/rules"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

const statelessFixture = "../../testdata/fixtures/flutter/gorouter-stateless"

// provider_shopper's shape: const builders and StatelessWidget screens with no
// Stack. Every route must be discovered, and integrate must cover each one.
func TestDoctorFlutterConstBuilders(t *testing.T) {
	app := testApp(t, statelessFixture)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	results, err := doctorFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"MyLogin", "MyCatalog", "MyCart"} {
		if r := findResult(results, "screen", w); r == nil || r.Status != "fail: not tracked" {
			t.Errorf("doctor %s = %+v, want it found and not tracked", w, r)
		}
	}
}

func TestIntegrateFlutterWrapsStatelessScreens(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, statelessFixture, dst)
	app := testApp(t, dst)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	suggestions, err := planIntegrateFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	if len(suggestions) == 0 {
		t.Fatal("no suggestions for stateless screens")
	}
	if err := applySuggestions(dst, suggestions); err != nil {
		t.Fatalf("applySuggestions() error = %v", err)
	}

	helper, err := os.ReadFile(filepath.Join(dst, "lib", "appstorys_screen.dart"))
	if err != nil {
		t.Fatalf("the wrapper widget was not created: %v", err)
	}
	for _, want := range []string{
		"class AppStorysScreen extends StatefulWidget",
		"with RouteAware {",
		"AppStorys.trackScreen(widget.name, context);",
		"AppStorys.routeObserver.subscribe(this, ModalRoute.of(context)!);",
		"void didPopNext()",
		"AppStorys.routeObserver.unsubscribe(this);",
		"...AppStorys.overlayElements()",
		"AppStorys.captureScreen(widget.name, context)",
		// Tracking during a build marks widgets dirty mid-frame: the SDK
		// reported 36-54 "setState() called during build" errors per run.
		"WidgetsBinding.instance.addPostFrameCallback(",
		"RepaintBoundary(",
		"import 'package:appstorys_sdk_3_0/appstorys.dart';",
	} {
		if !strings.Contains(string(helper), want) {
			t.Errorf("lib/appstorys_screen.dart lacks %q:\n%s", want, helper)
		}
	}

	main, _ := os.ReadFile(filepath.Join(dst, "lib", "main.dart"))
	for _, want := range []string{
		"import 'package:shop_app/appstorys_screen.dart';",
		`builder: (context, state) => AppStorysScreen(name: "My Login", child: const MyLogin()),`,
		`builder: (context, state) => AppStorysScreen(name: "My Catalog", child: const MyCatalog()),`,
		`builder: (context, state) => AppStorysScreen(name: "My Cart", child: const MyCart()),`,
	} {
		if !strings.Contains(string(main), want) {
			t.Errorf("lib/main.dart lacks %q:\n%s", want, main)
		}
	}
	assertParses(t, dst, "lib/main.dart", "lib/appstorys_screen.dart")

	// Afterwards: every screen passes, nothing is left to propose, scan lists
	// the three names, and the wrapper's own dynamic trackScreen isn't flagged.
	sitesAfter, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	results, _ := doctorFlutter(app, sitesAfter)
	for _, w := range []string{"MyLogin", "MyCatalog", "MyCart"} {
		if r := findResult(results, "screen", w); r == nil || r.Status != "pass" {
			t.Errorf("doctor %s after apply = %+v, want pass", w, r)
		}
	}
	again, _ := planIntegrateFlutter(app, sitesAfter)
	if len(again) != 0 {
		t.Errorf("planIntegrateFlutter() after apply = %+v, want none", again)
	}
	names := map[string]bool{}
	for _, s := range sitesAfter {
		if s.Kind == "screen" {
			if s.Dynamic {
				t.Errorf("dynamic screen site after apply: %+v", s)
			}
			names[s.Name] = true
		}
	}
	for _, w := range []string{"My Login", "My Catalog", "My Cart"} {
		if !names[w] {
			t.Errorf("scan after apply lacks screen %q (have %v)", w, names)
		}
	}
	m, _ := symbols.LoadPlatform("flutter")
	for _, f := range rules.Run(sitesAfter, m, nil) {
		if f.RuleID == "dynamic-name" {
			t.Errorf("lint after apply: %+v", f)
		}
	}
}

// One wrapper file per app, and an existing one is never overwritten.
func TestIntegrateFlutterKeepsExistingWrapper(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, statelessFixture, dst)
	mine := "// the developer's own version\nclass AppStorysScreen {}\n"
	if err := os.WriteFile(filepath.Join(dst, "lib", "appstorys_screen.dart"), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	app := testApp(t, dst)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, _ := scanPlatform(app, info)
	suggestions, err := planIntegrateFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range suggestions {
		if s.File == "lib/appstorys_screen.dart" {
			t.Errorf("suggestion rewrites the existing wrapper: %+v", s)
		}
	}
}

// integrate prints the one manual step the generated wrapper needs to re-track
// on a pop-back: registering the SDK's route observer.
func TestIntegrateFlutterPrintsObserverStep(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, statelessFixture, dst)
	out := runRootCmd(t, dst, "integrate", "--diff")
	if !strings.Contains(out, "AppStorys.routeObserver") || !strings.Contains(out, "navigatorObservers") {
		t.Errorf("integrate does not print the route-observer step:\n%s", out)
	}
}

func assertParses(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		tree, data, closeFn, err := parseDartFile(root, f)
		if err != nil {
			t.Fatal(err)
		}
		if hasSyntaxError(tree.RootNode()) {
			t.Errorf("%s has a syntax error:\n%s", f, data)
		}
		closeFn()
	}
}

// The dry run shows each wrap as one finished line, not two halves that do not
// parse on their own.
func TestIntegrateFlutterDiffShowsWholeWrap(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, statelessFixture, dst)
	out := runRootCmd(t, dst, "integrate", "--diff")
	want := `+        builder: (context, state) => AppStorysScreen(name: "My Login", child: const MyLogin()),`
	if !strings.Contains(out, want) {
		t.Errorf("integrate --diff lacks the whole wrapped line %q:\n%s", want, out)
	}
	if strings.Contains(out, "child: const MyLogin(),\n") || strings.Contains(out, "=> const MyLogin()),") {
		t.Errorf("integrate --diff shows half a wrap:\n%s", out)
	}
	if n := strings.Count(out, "Close the AppStorysScreen"); n != 0 {
		t.Errorf("integrate --diff lists the closing half as its own change %d times:\n%s", n, out)
	}
}

// --suggestion <wrap id> applies both halves, the wrapper and its import, so
// the result compiles even when one screen is applied alone.
func TestIntegrateFlutterSingleWrapApplies(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, statelessFixture, dst)
	app := testApp(t, dst)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, _ := scanPlatform(app, info)
	all, err := planIntegrateFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, s := range all {
		if strings.Contains(s.Snippet, `name: "My Cart"`) {
			id = s.ID
		}
	}
	picked, err := filterSuggestions(all, "", 0, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := applySuggestions(dst, picked); err != nil {
		t.Fatal(err)
	}
	main, _ := os.ReadFile(filepath.Join(dst, "lib", "main.dart"))
	for _, want := range []string{
		`AppStorysScreen(name: "My Cart", child: const MyCart()),`,
		"import 'package:shop_app/appstorys_screen.dart';",
		"builder: (context, state) => const MyLogin(),",
	} {
		if !strings.Contains(string(main), want) {
			t.Errorf("lib/main.dart lacks %q:\n%s", want, main)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "lib", "appstorys_screen.dart")); err != nil {
		t.Errorf("the wrapper was not created with the single wrap: %v", err)
	}
	assertParses(t, dst, "lib/main.dart", "lib/appstorys_screen.dart")
}

// status points an untracked stateless screen at its wrap, and passes the
// overlay once the route is wrapped.
func TestStatusFlutterStatelessScreens(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, statelessFixture, dst)
	before := runRootCmdAllowFail(t, dst, "status")
	for _, line := range strings.Split(before, "\n") {
		if strings.Contains(line, "screen.") && !strings.Contains(line, "integrate --suggestion") {
			t.Errorf("status doesn't point this stateless-screen check at integrate: %s", line)
		}
	}
	app := testApp(t, dst)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, _ := scanPlatform(app, info)
	all, _ := planIntegrateFlutter(app, sites)
	if err := applySuggestions(dst, all); err != nil {
		t.Fatal(err)
	}
	after := runRootCmdAllowFail(t, dst, "status")
	for _, line := range strings.Split(after, "\n") {
		if strings.Contains(line, "screen.overlay:") && !strings.HasPrefix(line, "pass") {
			t.Errorf("overlay check not passing after the wrap: %s", line)
		}
	}
}

// runRootCmdAllowFail is runRootCmd for commands that exit non-zero on a
// finding, such as status with failing checks.
func runRootCmdAllowFail(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--root", root, "--no-color"}, args...))
	_ = cmd.Execute()
	return out.String()
}
