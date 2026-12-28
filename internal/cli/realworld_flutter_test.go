package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/project"
)

// Patterns from production Flutter apps (Immich, AppFlowy, Hiddify, Ente,
// Lichess, Localsend, Flutter's news_toolkit): see
// integration-evidence-flutter/survey/SURVEY.md in the workspace.

func realApp(t *testing.T, files map[string]string, cfgYAML string) (*App, project.ProjectInfo) {
	t.Helper()
	dir := flutterInitApp(t, "void main() {\n  runApp(const App());\n}\n", "5.0.4")
	for rel, src := range files {
		writeFile(t, dir, rel, src)
	}
	app := testApp(t, dir)
	if cfgYAML != "" {
		writeFile(t, dir, ".appstorys-cli.yaml", cfgYAML)
		cfg, err := config.Load(config.LoadOptions{Root: dir})
		if err != nil {
			t.Fatal(err)
		}
		app.Config = cfg
	}
	info, _ := mustDetect(t, app, project.Flutter)
	return app, info
}

func screenRows(t *testing.T, app *App, info project.ProjectInfo) map[string]DoctorResult {
	t.Helper()
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	results, err := doctorFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]DoctorResult{}
	for _, r := range results {
		if r.Check == "screen" {
			out[r.Screen] = r
		}
	}
	return out
}

func stateless(name string) string {
	return "import 'package:flutter/material.dart';\n\nclass " + name + " extends StatelessWidget {\n  const " + name + "({super.key});\n\n  @override\n  Widget build(BuildContext context) {\n    final t = 1;\n    return Scaffold(body: Text('" + name + "'));\n  }\n}\n"
}

// The screen is the first project class along the builder's child: chain
// (Hiddify's FocusScope, AppFlowy's MaterialExtendedPage), in builder and
// pageBuilder, arrow or block bodies, with constant paths.
func TestScreensThroughWrapperWidgets(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/router.dart": `import 'package:go_router/go_router.dart';
import 'home.dart';
import 'settings.dart';
import 'search.dart';

final router = GoRouter(routes: [
  GoRoute(path: '/home', builder: (_, _) => FocusScope(node: n, child: const HomePage())),
  GoRoute(
    path: SettingsPage.routeName,
    pageBuilder: (context, state) {
      return const MaterialExtendedPage(child: SettingsPage(), name: 'x');
    },
  ),
  GoRoute(path: '/search', builder: (_, _) => const Material()),
  GoRoute(path: '/s', pageBuilder: (c, s) => CustomTransitionPage(child: const SearchPage())),
]);
`,
		"lib/home.dart":     stateless("HomePage"),
		"lib/settings.dart": stateless("SettingsPage"),
		"lib/search.dart":   stateless("SearchPage"),
	}, "")
	rows := screenRows(t, app, info)
	for _, want := range []string{"HomePage", "SettingsPage", "SearchPage"} {
		if _, ok := rows[want]; !ok {
			t.Errorf("doctor lacks %s; got %v", want, keys(rows))
		}
	}
	for _, bogus := range []string{"FocusScope", "MaterialExtendedPage", "Material", "CustomTransitionPage"} {
		if _, ok := rows[bogus]; ok {
			t.Errorf("doctor reports the framework widget %s as a screen", bogus)
		}
	}
}

// Page routes built next to the screen (VGV's static route()), and pushed from
// many places, are one screen each, tracked in the screen's own build method.
func TestPageRouteScreensWrappedInBuild(t *testing.T) {
	login := strings.Replace(stateless("LoginPage"), "  const LoginPage({super.key});\n",
		"  const LoginPage({super.key});\n\n  static Route<void> route() => MaterialPageRoute<void>(builder: (_) => const LoginPage());\n", 1)
	app, info := realApp(t, map[string]string{
		"lib/login.dart": login,
		"lib/a.dart":     "import 'login.dart';\nvoid a(c) => Navigator.of(c).push(LoginPage.route());\nvoid b(c) => Navigator.push(c, MaterialPageRoute(builder: (context) { return const LoginPage(); }));\n",
	}, "")
	rows := screenRows(t, app, info)
	if len(rows) != 1 || rows["LoginPage"].Status != "fail: not tracked" {
		t.Fatalf("rows = %+v, want LoginPage once, untracked", rows)
	}
	applyIntegrate(t, app, info)
	got := readFile(t, app, "lib/login.dart")
	if !strings.Contains(got, `return AppStorysScreen(name: "Login Page", child: Scaffold(body: Text('LoginPage')));`) {
		t.Errorf("login.dart's build result isn't wrapped:\n%s", got)
	}
	if strings.Contains(readFile(t, app, "lib/a.dart"), "AppStorysScreen") {
		t.Error("the push sites were edited; the screen should be wrapped once, in its build")
	}
	if rows := screenRows(t, app, info); len(rows) != 1 || rows["LoginPage"].Status != "pass" {
		t.Errorf("after integrate: %+v, want LoginPage once, passing", rows)
	}
	assertParses(t, app.Root, "lib/login.dart", flutterWrapperFile)
}

// auto_route marks screens on the class (Immich: 59 @RoutePage); Riverpod's
// ConsumerStatefulWidget/ConsumerState are stateful widgets.
func TestRoutePageAndRiverpodScreens(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/albums.dart": `import 'package:flutter/material.dart';

@RoutePage()
class AlbumsPage extends ConsumerStatefulWidget {
  const AlbumsPage({super.key});
  @override
  ConsumerState<AlbumsPage> createState() => _AlbumsPageState();
}

class _AlbumsPageState extends ConsumerState<AlbumsPage> {
  @override
  Widget build(BuildContext context) => const Scaffold(body: Text('albums'));
}
`,
		"lib/folder.dart": "import 'package:flutter/material.dart';\n\n@RoutePage()\nclass FolderPage extends HookConsumerWidget {\n  const FolderPage({super.key});\n  @override\n  Widget build(BuildContext context, WidgetRef ref) => const Scaffold();\n}\n",
	}, "")
	rows := screenRows(t, app, info)
	if len(rows) != 2 || rows["AlbumsPage"].File != "lib/albums.dart" || rows["FolderPage"].File != "lib/folder.dart" {
		t.Fatalf("rows = %+v, want AlbumsPage and FolderPage", rows)
	}
	applyIntegrate(t, app, info)
	if got := readFile(t, app, "lib/albums.dart"); !strings.Contains(got, `=> AppStorysScreen(name: "Albums Page", child: const Scaffold(body: Text('albums')));`) {
		t.Errorf("the ConsumerState's build isn't wrapped:\n%s", got)
	}
	for name, r := range screenRows(t, app, info) {
		if r.Status != "pass" {
			t.Errorf("%s after integrate = %+v", name, r)
		}
	}
}

// The spec: route helpers (Lichess buildScreenRoute(screen:), Localsend
// context.push(() => X())), ignore, extra, names, and the app's own tracker.
func TestScreensFromTheSpec(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/nav.dart": "import 'a.dart';\nimport 'b.dart';\nimport 'c.dart';\nr1() => buildScreenRoute(screen: const APage());\nr2(c) => c.push(() => const BPage());\nr3(c) => c.push(() => const CPage());\n",
		"lib/a.dart":   stateless("APage"),
		"lib/b.dart":   stateless("BPage"),
		"lib/c.dart":   stateless("CPage"),
		"lib/d.dart":   stateless("ReaderPage"),
		"lib/e.dart":   "import 'package:flutter/material.dart';\nclass Checkout extends StatelessWidget {\n  @override\n  Widget build(BuildContext context) => TrackedPage(title: 'Checkout', child: const Scaffold());\n}\n",
	}, `version: 1
screens:
  route_helpers:
    - call: buildScreenRoute
      widget_arg: screen
    - call: push
      widget_arg: 0
  ignore: [CPage]
  extra: [ReaderPage]
  names:
    APage: Home
  trackers:
    - widget: TrackedPage
      name_arg: title
`)
	rows := screenRows(t, app, info)
	for _, want := range []string{"APage", "BPage", "ReaderPage", "Checkout"} {
		if _, ok := rows[want]; !ok {
			t.Errorf("doctor lacks %s; got %v", want, keys(rows))
		}
	}
	if _, ok := rows["CPage"]; ok {
		t.Error("screens.ignore didn't drop CPage")
	}
	if r := rows["Checkout"]; r.Status != "pass" || r.TrackedAs != "Checkout" {
		t.Errorf("the app's own tracker isn't counted: %+v", r)
	}
	applyIntegrate(t, app, info)
	if got := readFile(t, app, "lib/a.dart"); !strings.Contains(got, `AppStorysScreen(name: "Home", child:`) {
		t.Errorf("screens.names wasn't used:\n%s", got)
	}
}

func applyIntegrate(t *testing.T, app *App, info project.ProjectInfo) {
	t.Helper()
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	s, err := planIntegrateFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	if err := applySuggestions(app.Root, s); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, app *App, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(app.Root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func eventNames(t *testing.T, app *App, info project.ProjectInfo) map[string]string {
	t.Helper()
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, s := range sites {
		if s.Kind == "event" {
			key := s.Name
			if s.Dynamic {
				key = "<dynamic>@" + s.File
			}
			out[key] = s.File
		}
	}
	return out
}

// The spec's event helpers: a static method, a top-level function, and an
// instance method on named receivers (VGV's analyticsRepository.track).
func TestEventWrappersFromTheSpec(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/analytics.dart": `import 'package:appstorys_sdk_3_0/appstorys.dart';
class AnalyticsRepository {
  Future<void> track(String name, {Map<String, dynamic>? properties}) => AppStorys.trackEvents(event: name, metadata: properties);
}
void logIt(String n) => AppStorys.trackEvents(event: n);
`,
		"lib/use.dart": `void go(AnalyticsRepository analyticsRepository, AnalyticsRepository other) {
  analyticsRepository.track('signup', properties: {'plan': 'pro'});
  _analyticsRepository.track('logout');
  other.track('not_declared');
  logIt('opened');
}
`,
	}, `version: 1
wrappers:
  - method: track
    receivers: [analyticsRepository, _analyticsRepository]
    concept: event
    name_arg: 0
    props_arg: properties
  - name: logIt
    concept: event
    name_arg: 0
`)
	got := eventNames(t, app, info)
	for _, want := range []string{"signup", "logout", "opened"} {
		if got[want] != "lib/use.dart" {
			t.Errorf("events lack %q at its call site; got %v", want, got)
		}
	}
	if _, ok := got["not_declared"]; ok {
		t.Error("a call on an undeclared receiver was taken")
	}
	for k := range got {
		if strings.HasPrefix(k, "<dynamic>@lib/analytics.dart") {
			t.Errorf("the declared helpers' own bodies are reported: %v", got)
		}
	}
}

// VGV event classes: names passed to the base constructor, through an
// intermediate class that forwards its own parameter.
func TestEventClassesFromTheSpec(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/events.dart": `class AnalyticsEvent {
  const AnalyticsEvent(this.name, {this.properties});
  final String name;
  final Map<String, Object>? properties;
}
abstract class NTGEvent extends AnalyticsEvent {
  NTGEvent({required String name, String? section}) : super(name, properties: {'section': section});
}
class NewsletterEvent extends NTGEvent {
  NewsletterEvent.signUp() : super(name: 'newsletter_signup');
  NewsletterEvent.impression({required String t}) : super(name: 'newsletter_impression', section: t);
}
class LoginEvent extends AnalyticsEvent {
  const LoginEvent() : super('login', properties: const {'method': 'email'});
}
class Unrelated extends Object {
  Unrelated() : super();
}
`,
	}, `version: 1
events:
  classes:
    - base: AnalyticsEvent
      name_arg: 0
      props_arg: properties
`)
	got := eventNames(t, app, info)
	for _, want := range []string{"newsletter_signup", "newsletter_impression", "login"} {
		if _, ok := got[want]; !ok {
			t.Errorf("events lack %q; got %v", want, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("events = %v, want exactly 3", got)
	}
}

func initDiff(t *testing.T, app *App, info project.ProjectInfo) (file, snippet string, line int) {
	t.Helper()
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	s, err := planInitFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	if err := applySuggestions(app.Root, s); err != nil {
		t.Fatal(err)
	}
	for _, sg := range s {
		if strings.Contains(sg.Snippet, "AppStorys.initialize(") {
			return sg.File, readFile(t, app, sg.File), 0
		}
	}
	t.Fatal("no init call planned")
	return "", "", 0
}

// Several entry files that funnel into one bootstrap (Lichess, VGV, Hiddify):
// init goes in the bootstrap, inside runZonedGuarded, after the binding, and
// doctor counts it as at the entry point.
func TestInitInSharedBootstrap(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/main.dart":                "import 'bootstrap.dart';\nvoid main() => bootstrap(() => const App());\n",
		"lib/main_production.dart":     "import 'bootstrap.dart';\nvoid main() async {\n  await bootstrap(() => const App());\n}\n",
		"lib/device_preview_main.dart": "import 'bootstrap.dart';\nFuture<void> main() async {\n  DevicePreview.enable();\n  await bootstrap(() => const App());\n}\n",
		"lib/bootstrap.dart": `import 'dart:async';
import 'package:flutter/widgets.dart';
Future<void> bootstrap(Widget Function() builder) async {
  await runZonedGuarded<Future<void>>(() async {
    MediaKit.ensureInitialized();
    final binding = SentryWidgetsFlutterBinding.ensureInitialized();
    await Firebase.initializeApp();
    runApp(builder());
  }, (e, s) {});
}
`,
	}, "")
	file, src, _ := initDiff(t, app, info)
	if file != "lib/bootstrap.dart" {
		t.Fatalf("init went to %s, want lib/bootstrap.dart", file)
	}
	want := "    final binding = SentryWidgetsFlutterBinding.ensureInitialized();\n    AppStorys.initialize("
	if !strings.Contains(src, want) {
		t.Errorf("init isn't right after the binding, inside the zone:\n%s", src)
	}
	sites, _ := scanPlatform(app, info)
	results, _ := doctorFlutter(app, sites)
	if r := findResult(results, "init", "-"); r == nil || r.Status != "pass" {
		t.Errorf("doctor init = %+v, want pass for init in the shared bootstrap", r)
	}
}

// The spec decides: init.entry and init.after, and the argument expressions.
func TestInitFromTheSpec(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/main.dart": "import 'app_bootstrap.dart';\nvoid main() {\n  AppBootstrap.run();\n}\n",
		"lib/app_bootstrap.dart": `class AppBootstrap {
  static Future<void> run() async {
    WidgetsFlutterBinding.ensureInitialized();
    await Firebase.initializeApp();
    await Env.load();
    runApp(const App());
  }
}
`,
	}, `version: 1
init:
  entry: AppBootstrap.run
  after: "await Env.load("
  token_expr: Env.appstorysKey
  user_id_expr: Session.userId
`)
	file, src, _ := initDiff(t, app, info)
	if file != "lib/app_bootstrap.dart" {
		t.Fatalf("init went to %s, want lib/app_bootstrap.dart", file)
	}
	if !strings.Contains(src, "    await Env.load();\n    AppStorys.initialize(Env.appstorysKey, Session.userId);") {
		t.Errorf("init isn't after init.after with the configured arguments:\n%s", src)
	}

	bad, info2 := realApp(t, nil, "version: 1\ninit:\n  entry: nope\n")
	sites, _ := scanPlatform(bad, info2)
	if _, err := planInitFlutter(bad, sites); err == nil || !strings.Contains(err.Error(), `init.entry "nope"`) {
		t.Errorf("an init.entry that doesn't exist: err = %v", err)
	}
}

// config check reports what each spec entry matched, and fails on an entry
// that matches nothing, so a typo in a helper name is visible.
func TestConfigCheck(t *testing.T) {
	app, _ := realApp(t, map[string]string{
		"lib/nav.dart": "import 'a.dart';\nr1() => buildScreenRoute(screen: const APage());\n",
		"lib/a.dart":   stateless("APage"),
	}, `version: 1
screens:
  route_helpers:
    - call: buildScreenRoute
      widget_arg: screen
    - call: buildScrenRoute
      widget_arg: screen
  names:
    APage: Home
`)
	cmd := NewRootCmd()
	var buf strings.Builder
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--root", app.Root, "--no-color", "config", "check"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "1 entry matches nothing") {
		t.Errorf("config check error = %v, want it to fail on the unmatched entry", err)
	}
	out := buf.String()
	for _, want := range []string{
		"screens.route_helpers: buildScreenRoute  1",
		"screens.route_helpers: buildScrenRoute   0 (!)",
		"screens.names: APage",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("config check output lacks %q:\n%s", want, out)
		}
	}
}

// Best UI's course_info_screen: the Stack's last child has no trailing comma,
// so the overlay host needs one before it. The screen is tracked already: one that
// isn't is wrapped instead.
func TestOverlayIntoStackWithoutTrailingComma(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/routes.dart": "import 'course.dart';\nfinal r = MaterialApp(routes: {'/c': (context) => CoursePage()});\n",
		"lib/course.dart": `import 'package:flutter/material.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';
class CoursePage extends StatefulWidget {
  @override
  State<CoursePage> createState() => _CoursePageState();
}
class _CoursePageState extends State<CoursePage> {
  @override
  void initState() {
    super.initState();
    AppStorys.trackScreen('Course', context);
  }
  @override
  Widget build(BuildContext context) {
    return Stack(children: <Widget>[
      Container(),
      Positioned(child: Text('x'))
    ]);
  }
}
`,
	}, "")
	applyIntegrate(t, app, info)
	got := readFile(t, app, "lib/course.dart")
	if !strings.Contains(got, "...AppStorys.overlayElements()") {
		t.Fatalf("no overlay host added:\n%s", got)
	}
	assertParses(t, app.Root, "lib/course.dart")
}

// A screen in a local package can't import the app's wrapper and may not
// depend on the SDK: doctor reports it, integrate leaves it alone.
func TestNoEditsInLocalPackages(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/routes.dart":                        "import 'package:feature/feature_page.dart';\nfinal r = MaterialApp(routes: {'/f': (context) => const FeaturePage()});\n",
		"packages/feature/lib/feature_page.dart": stateless("FeaturePage"),
	}, "")
	pub := readFile(t, app, "pubspec.yaml")
	writeFile(t, app.Root, "pubspec.yaml", strings.Replace(pub, "dependencies:\n", "dependencies:\n  feature:\n    path: packages/feature\n", 1))
	if _, ok := screenRows(t, app, info)["FeaturePage"]; !ok {
		t.Fatal("the package's screen isn't reported")
	}
	sites, _ := scanPlatform(app, info)
	s, err := planIntegrateFlutter(app, sites)
	if err != nil {
		t.Fatal(err)
	}
	for _, sg := range s {
		if strings.HasPrefix(sg.File, "packages/") || (sg.File == "lib/routes.dart" && strings.Contains(sg.Snippet, "AppStorysScreen(")) {
			t.Errorf("integrate edits for a package screen: %+v", sg)
		}
	}
}
