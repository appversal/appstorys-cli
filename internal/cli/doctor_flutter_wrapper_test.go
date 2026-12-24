package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// Flutter Gallery's shape: routes come from onGenerateRoute and a custom Path
// table the CLI can't read, and the developer has wrapped them by hand.
const customRoutingMain = `import 'package:flutter/material.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';
import 'appstorys_screen.dart';

void main() {
  AppStorys.initialize(const String.fromEnvironment('APPSTORYS_API_TOKEN'));
  runApp(const App());
}

final paths = [
  Path(r'^/demo/([\w-]+)$', (context, match) => AppStorysScreen(name: 'Demo $match', child: DemoPage(slug: match))),
  Path(r'^/', (context, match) => const AppStorysScreen(name: 'Home', child: RootPage())),
];

class App extends StatelessWidget {
  const App({super.key});
  @override
  Widget build(BuildContext context) => MaterialApp(onGenerateRoute: (s) => null);
}
`

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Every AppStorysScreen use is a tracked screen with an overlay host, whether
// or not the CLI can read the routing around it.
func TestDoctorFlutterCountsWrapperUses(t *testing.T) {
	dir := flutterInitApp(t, customRoutingMain, "5.0.4")
	writeFile(t, dir, "lib/appstorys_screen.dart", flutterWrapperSource)
	app := testApp(t, dir)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	results, err := doctorFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	var screens []DoctorResult
	for _, r := range results {
		if r.Check == "screen" {
			screens = append(screens, r)
		}
	}
	if len(screens) != 2 {
		t.Fatalf("doctor screens = %+v, want the 2 wrapper uses", screens)
	}
	home := findResult(results, "screen", "Home")
	if home == nil || home.Status != "pass" || home.Overlay != "wrapper" || home.TrackedAs != "Home" || home.File != "lib/main.dart" {
		t.Errorf("Home = %+v, want a passing wrapper screen in lib/main.dart", home)
	}
	var demo *DoctorResult
	for i := range screens {
		if screens[i].TrackedAs == "<dynamic>" {
			demo = &screens[i]
		}
	}
	if demo == nil || demo.Overlay != "wrapper" {
		t.Errorf("screens = %+v, want the dynamic Demo wrapper tracked as <dynamic>", screens)
	}

	out := runRootCmdAllowFail(t, dir, "status")
	if strings.Contains(out, "no screens were discovered") || !strings.Contains(out, "2 screen(s) discovered") {
		t.Errorf("status doesn't count the wrapper uses:\n%s", out)
	}
}

// A route the CLI wrapped is one screen, not one from the route and another
// from the wrapper inside it.
func TestDoctorFlutterWrappedRouteCountedOnce(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, statelessFixture, dst)
	app := testApp(t, dst)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, _ := scanPlatform(app, info)
	all, _ := planIntegrateFlutter(app, sites)
	if err := applySuggestions(dst, all); err != nil {
		t.Fatal(err)
	}
	sites, _ = scanPlatform(app, info)
	results, _ := doctorFlutter(app, sites)
	n := 0
	for _, r := range results {
		if r.Check == "screen" {
			n++
		}
	}
	if n != 3 {
		t.Errorf("doctor screens = %d, want 3:\n%+v", n, results)
	}
}

// Test code isn't app code: a ValueKey in test/ or test_benchmarks/ is not an
// AppStorys tag, while lib/ files are scanned, a local package's lib/ and an
// A/B-test feature folder included.
func TestScanFlutterSkipsTestDirectories(t *testing.T) {
	dir := flutterInitApp(t, "void main() {\n  runApp(App());\n}\n", "")
	key := "import 'package:flutter/widgets.dart';\nfinal k = ValueKey('%s');\n"
	for rel, name := range map[string]string{
		"test/home_test.dart":                       "fromTest",
		"integration_test/app_test.dart":            "fromIntegrationTest",
		"test_driver/app.dart":                      "fromDriver",
		"test_benchmarks/benchmarks/automator.dart": "fromBenchmarks",
		"packages/ui/test/widget_test.dart":         "fromPackageTest",
		"lib/test_utils.dart":                       "fromLib",
		"lib/features/ab_test/variant.dart":         "fromAbTest",
		"packages/ui/lib/button.dart":               "fromPackageLib",
		"tool/gen.dart":                             "fromTool",
	} {
		writeFile(t, dir, rel, strings.Replace(key, "%s", name, 1))
	}
	// packages/ui is a path dependency; packages/gallery is another app in
	// the repo that the app doesn't depend on (news_toolkit's app_ui/gallery).
	writeFile(t, dir, "packages/gallery/lib/main.dart", strings.Replace(key, "%s", "fromUnrelatedApp", 1))
	pub, _ := os.ReadFile(filepath.Join(dir, "pubspec.yaml"))
	writeFile(t, dir, "pubspec.yaml", strings.Replace(string(pub), "dependencies:\n", "dependencies:\n  ui:\n    path: packages/ui\n", 1))
	app := testApp(t, dir)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, s := range sites {
		if s.Kind == "tag" {
			tags = append(tags, s.Name)
		}
	}
	slices.Sort(tags)
	if want := []string{"fromAbTest", "fromLib", "fromPackageLib"}; !slices.Equal(tags, want) {
		t.Errorf("tags = %v, want %v", tags, want)
	}
}

// Flutter Gallery's studies: several files declare the same class names
// (private _Home in two files, public HomePage in several). A route resolves to
// the class in its own file, then to one its file imports; State classes come
// from their widget's file. One unresolvable route never stops the command.
func TestFlutterSameNamedScreens(t *testing.T) {
	dir := flutterInitApp(t, "import 'package:flutter/material.dart';\nimport 'a/app.dart';\n\nvoid main() {\n  runApp(const AApp());\n}\n", "5.0.4")
	writeFile(t, dir, "lib/a/app.dart", `import 'package:flutter/material.dart';
import 'home.dart';

class AApp extends StatelessWidget {
  const AApp({super.key});
  static const defaultRoute = '/a';
  static const homeRoute = '/a/home';
  @override
  Widget build(BuildContext context) => MaterialApp(routes: {
        AApp.defaultRoute: (context) => const _Home(),
        AApp.homeRoute: (context) => const HomePage(),
      });
}

class _Home extends StatelessWidget {
  const _Home();
  @override
  Widget build(BuildContext context) => const Text('a');
}
`)
	writeFile(t, dir, "lib/a/home.dart", `import 'package:flutter/material.dart';

class HomePage extends StatefulWidget {
  const HomePage({super.key});
  @override
  State<HomePage> createState() => _HomePageState();
}

class _HomePageState extends State<HomePage> {
  @override
  Widget build(BuildContext context) => const Text('a home');
}
`)
	writeFile(t, dir, "lib/b/app.dart", `import 'package:flutter/material.dart';
import 'package:probe/b/home.dart';

class BApp extends StatelessWidget {
  const BApp({super.key});
  @override
  Widget build(BuildContext context) => MaterialApp(routes: {
        '/b': (context) => const _Home(),
        '/b/home': (context) => const HomePage(),
      });
}

class _Home extends StatelessWidget {
  const _Home();
  @override
  Widget build(BuildContext context) => const Text('b');
}
`)
	writeFile(t, dir, "lib/b/home.dart", `import 'package:flutter/material.dart';

class HomePage extends StatelessWidget {
  const HomePage({super.key});
  @override
  Widget build(BuildContext context) => const Text('b home');
}
`)
	app := testApp(t, dir)
	info, _ := mustDetect(t, app, project.Flutter)
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	results, err := doctorFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range results {
		if r.Check == "screen" {
			got[r.Screen+" "+r.File] = true
		}
	}
	for _, want := range []string{"_Home lib/a/app.dart", "_Home lib/b/app.dart", "HomePage lib/a/home.dart", "HomePage lib/b/home.dart"} {
		if !got[want] {
			t.Errorf("doctor lacks %q; got %v", want, got)
		}
	}
	if len(got) != 4 {
		t.Errorf("doctor screens = %v, want exactly 4", got)
	}

	suggestions, err := planIntegrateFlutter(app, sites)
	if err != nil {
		t.Fatalf("planIntegrateFlutter() error = %v", err)
	}
	// The two _Home screens and the two HomePage screens get distinct names,
	// qualified by their folder.
	var named []string
	for _, s := range suggestions {
		if i := strings.Index(s.Snippet, `name: "`); i >= 0 {
			named = append(named, s.Snippet[i+7:i+7+strings.Index(s.Snippet[i+7:], `"`)])
		}
		if i := strings.Index(s.Snippet, `trackScreen("`); i >= 0 {
			named = append(named, s.Snippet[i+13:i+13+strings.Index(s.Snippet[i+13:], `"`)])
		}
	}
	slices.Sort(named)
	if want := []string{"A Home", "A Home Page", "B Home", "B Home Page"}; !slices.Equal(named, want) {
		t.Errorf("screen names = %v, want %v", named, want)
	}
	// status sends each _Home to its own wrap.
	before := runRootCmdAllowFail(t, dir, "status")
	ids := map[string]string{}
	for _, s := range suggestions {
		if strings.Contains(s.Snippet, `name: "A Home"`) {
			ids["lib/a/app.dart"] = s.ID
		}
		if strings.Contains(s.Snippet, `name: "B Home"`) {
			ids["lib/b/app.dart"] = s.ID
		}
	}
	for _, line := range strings.Split(before, "\n") {
		if strings.Contains(line, "screen.tracked:_Home") {
			for file, id := range ids {
				if strings.Contains(line, file) && !strings.Contains(line, id) {
					t.Errorf("status line for %s doesn't point at its wrap %s: %s", file, id, line)
				}
			}
		}
	}
	if err := applySuggestions(dir, suggestions); err != nil {
		t.Fatal(err)
	}
	// lib/a/home.dart's HomePage is stateful with no Stack: its route in
	// lib/a/app.dart is wrapped, and home.dart is left alone.
	a, _ := os.ReadFile(filepath.Join(dir, "lib/a/app.dart"))
	if !strings.Contains(string(a), `AppStorysScreen(name: "A Home Page", child: const HomePage())`) {
		t.Errorf("lib/a/app.dart doesn't wrap HomePage:\n%s", a)
	}
	if out := runRootCmdAllowFail(t, dir, "status"); strings.Contains(out, "error:") {
		t.Errorf("status failed:\n%s", out)
	}
}
