package cli

import (
	"strings"
	"testing"
)

// Dart 3.13 primary constructors, in the shapes Lichess uses.
var primaryConstructorApp = map[string]string{
	"lib/main.dart":        "import 'src/bootstrap.dart';\n\nFuture<void> main() {\n  return bootstrapApp(PlayBinding.ensureInitialized);\n}\n",
	"lib/main_fdroid.dart": "import 'src/bootstrap.dart';\n\nFuture<void> main() {\n  return bootstrapApp(FdroidBinding.ensureInitialized);\n}\n",
	"lib/src/bootstrap.dart": `import 'package:flutter/material.dart';

class const AppInit({super.key}) extends StatelessWidget {
  @override
  Widget build(BuildContext context) => const SizedBox();
}

Future<void> bootstrapApp(Object Function() initializeBinding, {Widget app = const AppInit()}) async {
  final widgetsBinding = WidgetsFlutterBinding.ensureInitialized();
  runApp(app);
}
`,
	"lib/src/settings.dart": `import 'package:flutter/material.dart';

class const SettingsScreen({super.key}) extends ConsumerWidget {
  static Route<dynamic> buildRoute() => buildScreenRoute(screen: const SettingsScreen());

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    return const Scaffold(body: Text('♞ settings'));
  }
}
`,
	"lib/src/engine.dart": `import 'package:flutter/material.dart';

class const EngineScreen({required final String id, super.key}) extends ConsumerStatefulWidget {
  static Route<dynamic> buildRoute(String id) => buildScreenRoute(screen: EngineScreen(id: id));

  @override
  ConsumerState<EngineScreen> createState() => _EngineScreenState();
}

class _EngineScreenState() extends ConsumerState<EngineScreen> {
  @override
  void initState() {
    super.initState();
  }

  @override
  Widget build(BuildContext context) {
    if (widget.id.isEmpty) {
      return const SizedBox();
    } else {
      return const Scaffold(body: Text('engine'));
    }
  }
}
`,
	"lib/src/pieces.dart": `import 'package:flutter/material.dart';

class const PieceScreen({super.key}) extends StatefulWidget {
  static Route<dynamic> buildRoute() => buildScreenRoute(screen: const PieceScreen());

  @override
  State<PieceScreen> createState() => _PieceScreenState();
}

class _PieceScreenState() extends State<PieceScreen> {
  @override
  Widget build(BuildContext context) {
    if (context.mounted) {
      return const SizedBox();
    } else {
      return Stack(children: [const Text('pieces')]);
    }
  }
}
`,
}

const primaryConstructorSpec = `version: 1
screens:
  route_helpers:
    - call: buildScreenRoute
      widget_arg: screen
`

func TestPrimaryConstructorScreens(t *testing.T) {
	app, info := realApp(t, primaryConstructorApp, primaryConstructorSpec)
	inv, err := flutterInventoryFor(app)
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Unparsed) != 0 {
		t.Errorf("Unparsed = %v, want none", inv.Unparsed)
	}
	rows := screenRows(t, app, info)
	for _, s := range []string{"SettingsScreen", "EngineScreen", "PieceScreen"} {
		if rows[s].Status != "fail: not tracked" {
			t.Errorf("%s = %+v, want found and not tracked", s, rows[s])
		}
	}
	if len(rows) != 3 {
		t.Errorf("rows = %v, want 3", keys(rows))
	}

	applyIntegrate(t, app, info)
	assertParses(t, app.Root, "lib/src/settings.dart", "lib/src/engine.dart", "lib/src/pieces.dart", flutterWrapperFile)
	if got := readFile(t, app, "lib/src/settings.dart"); !strings.Contains(got, `return AppStorysScreen(name: "Settings", child: const Scaffold(body: Text('♞ settings')));`) {
		t.Errorf("SettingsScreen's build isn't wrapped:\n%s", got)
	}
	// No single result to wrap in build: tracked from initState, existing or added.
	if got := readFile(t, app, "lib/src/engine.dart"); !strings.Contains(got, "void initState() {\n    AppStorys.trackScreen(") && !strings.Contains(got, "super.initState();\n    AppStorys.trackScreen(") {
		t.Errorf("EngineScreen isn't tracked in its initState:\n%s", got)
	}
	if got := readFile(t, app, "lib/src/pieces.dart"); !strings.Contains(got, "initState()") || !strings.Contains(got, "AppStorys.trackScreen(") {
		t.Errorf("PieceScreen didn't get an initState that tracks it:\n%s", got)
	}
	for name, r := range screenRows(t, app, info) {
		if name != "EngineScreen" && r.Status != "pass" { // EngineScreen has no Stack to host the overlay
			t.Errorf("%s after integrate = %+v, want pass", name, r)
		}
	}
}

func TestPrimaryConstructorInit(t *testing.T) {
	app, info := realApp(t, primaryConstructorApp, primaryConstructorSpec)
	file, src, _ := initDiff(t, app, info)
	if file != "lib/src/bootstrap.dart" {
		t.Fatalf("init went to %s, want lib/src/bootstrap.dart", file)
	}
	if !strings.Contains(src, "WidgetsFlutterBinding.ensureInitialized();\n  AppStorys.initialize(") {
		t.Errorf("init isn't right after the binding:\n%s", src)
	}
	assertParses(t, app.Root, file)
}

func TestPrimaryConstructorEventClasses(t *testing.T) {
	app, info := realApp(t, map[string]string{
		"lib/events.dart": `class const AnalyticsEvent(final String name, {final Map<String, Object>? properties});
abstract class NTGEvent({required String name, String? section}) extends AnalyticsEvent {
  this : super(name, properties: {'section': section});
}
class SignUp() extends NTGEvent {
  this : super(name: 'newsletter_signup');
}
class const LoginEvent() extends AnalyticsEvent {
  this : super('login', properties: const {'method': 'email'});
}
class Purchase(final int total) extends AnalyticsEvent {
  this : super('purchase') {
    print(total);
  }
}
`,
	}, "version: 1\nevents:\n  classes:\n    - base: AnalyticsEvent\n      name_arg: 0\n      props_arg: properties\n")
	got := eventNames(t, app, info)
	for _, want := range []string{"newsletter_signup", "login", "purchase"} {
		if _, ok := got[want]; !ok {
			t.Errorf("events lack %q; got %v", want, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("events = %v, want exactly 3", got)
	}
}

// The parser recovers from a file it can't read, and status still counts it.
func TestUnparsedFilesStillCounted(t *testing.T) {
	app, _ := realApp(t, map[string]string{"lib/broken.dart": "class const ( extends {\n"}, "")
	inv, err := flutterInventoryFor(app)
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Unparsed) != 1 || inv.Unparsed[0] != "lib/broken.dart" {
		t.Errorf("Unparsed = %v, want lib/broken.dart", inv.Unparsed)
	}
}
