package cli

import (
	"strings"
	"testing"
)

// wrapperMain wraps its one route in AppStorysScreen by hand, so the app uses
// the wrapper whichever lib/appstorys_screen.dart it carries.
const wrapperMain = `import 'package:flutter/material.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';
import 'appstorys_screen.dart';

void main() {
  AppStorys.initialize(const String.fromEnvironment('APPSTORYS_API_TOKEN'));
  runApp(const App());
}

class App extends StatelessWidget {
  const App({super.key});
  @override
  Widget build(BuildContext context) => MaterialApp(
        routes: {
          '/': (context) => AppStorysScreen(name: 'Home', child: HomePage()),
        },
      );
}

class HomePage extends StatelessWidget {
  const HomePage();
  @override
  Widget build(BuildContext context) => const Scaffold();
}
`

// oldWrapperSource is the pre-1.0.1 wrapper: trackScreen in initState only, no
// RouteAware, no didPopNext, no AppStorys.routeObserver.
const oldWrapperSource = `import 'package:flutter/widgets.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';

class AppStorysScreen extends StatefulWidget {
  const AppStorysScreen({super.key, required this.name, required this.child});

  final String name;
  final Widget child;

  @override
  State<AppStorysScreen> createState() => _AppStorysScreenState();
}

class _AppStorysScreenState extends State<AppStorysScreen> {
  @override
  void initState() {
    super.initState();
    AppStorys.trackScreen(widget.name, context);
  }

  @override
  Widget build(BuildContext context) => Stack(children: [widget.child]);
}
`

// A wrapper without the pop-back re-track warns, and a warn is not fatal.
func TestStatusFlutterWrapperWarnsOnMissingPopBack(t *testing.T) {
	dir := flutterInitApp(t, wrapperMain, "5.0.4")
	writeFile(t, dir, "lib/appstorys_screen.dart", oldWrapperSource)
	r, err := runStatusJSON(t, dir)
	wantExit(t, err, ExitOK)

	c := wantStatus(t, r, "screen.wrapper", CheckWarn)
	if !strings.Contains(c.Reason, "Back") {
		t.Errorf("screen.wrapper reason = %q, want the campaign-leak consequence", c.Reason)
	}
	if !strings.Contains(c.Manual, "re-run `integrate`") {
		t.Errorf("screen.wrapper manual = %q, want the re-run integrate instructions", c.Manual)
	}
	if c.File != "lib/appstorys_screen.dart" {
		t.Errorf("screen.wrapper file = %q, want lib/appstorys_screen.dart", c.File)
	}
}

// An app that uses AppStorysScreen without the wrapper file does not compile:
// the check must fail, not pass.
func TestStatusFlutterWrapperFailsWhenMissing(t *testing.T) {
	dir := flutterInitApp(t, wrapperMain, "5.0.4")
	r, err := runStatusJSON(t, dir)
	wantExit(t, err, ExitFindings)

	c := wantStatus(t, r, "screen.wrapper", CheckFail)
	if !strings.Contains(c.Next, "integrate") {
		t.Errorf("screen.wrapper next = %q, want the integrate command", c.Next)
	}
	if !strings.Contains(c.Manual, "--apply") {
		t.Errorf("screen.wrapper manual = %q, want how to write it back", c.Manual)
	}
}

// The wrapper integrate writes since the pop-back fix passes.
func TestStatusFlutterWrapperPassesWhenCurrent(t *testing.T) {
	dir := flutterInitApp(t, wrapperMain, "5.0.4")
	writeFile(t, dir, "lib/appstorys_screen.dart", flutterWrapperSource)
	r, err := runStatusJSON(t, dir)
	wantExit(t, err, ExitOK)

	wantStatus(t, r, "screen.wrapper", CheckPass)
}

// The developer's own AppStorysScreen can be anywhere: nothing is missing.
func TestStatusFlutterOwnWrapperElsewhere(t *testing.T) {
	dir := flutterInitApp(t, strings.Replace(wrapperMain, "import 'appstorys_screen.dart'", "import 'tracking.dart'", 1), "5.0.4")
	writeFile(t, dir, "lib/tracking.dart", oldWrapperSource)
	r, err := runStatusJSON(t, dir)
	wantExit(t, err, ExitOK)
	if c := findCheck(r, "screen.wrapper"); c != nil {
		t.Errorf("screen.wrapper = %+v, want no row", c)
	}
	if out := runRootCmd(t, dir, "integrate"); strings.Contains(out, flutterWrapperFile) {
		t.Errorf("integrate offers a second AppStorysScreen:\n%s", out)
	}
}

// An app that never uses the wrapper gets no screen.wrapper row at all.
func TestStatusFlutterWrapperOmittedWithoutUse(t *testing.T) {
	const plainMain = `import 'package:flutter/material.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';

void main() {
  AppStorys.initialize(const String.fromEnvironment('APPSTORYS_API_TOKEN'));
  runApp(const App());
}

class App extends StatelessWidget {
  const App({super.key});
  @override
  Widget build(BuildContext context) => MaterialApp(routes: {'/': (context) => HomePage()});
}

class HomePage extends StatelessWidget {
  const HomePage();
  @override
  Widget build(BuildContext context) => const Scaffold();
}
`
	dir := flutterInitApp(t, plainMain, "5.0.4")
	r, err := runStatusJSON(t, dir)
	if err != nil && !isFindingsErr(err) {
		t.Fatalf("status: %v", err)
	}
	if c := findCheck(r, "screen.wrapper"); c != nil {
		t.Errorf("screen.wrapper = %+v, want no row for an app that does not use the wrapper", c)
	}

	for _, root := range []string{"../../testdata/fixtures/flutter/minimal", "../../testdata/fixtures/flutter/sample-app"} {
		r, err := runStatusJSON(t, root)
		if err != nil && !isFindingsErr(err) {
			t.Fatalf("status %s: %v", root, err)
		}
		if c := findCheck(r, "screen.wrapper"); c != nil {
			t.Errorf("%s: screen.wrapper = %+v, want no row", root, c)
		}
	}
}

func isFindingsErr(err error) bool {
	if err == nil {
		return false
	}
	cliErr, ok := err.(*CLIError)
	return ok && cliErr.Code == ExitFindings
}

// The check only makes sense on the Flutter path: it must never appear on
// another platform's report (here: the same repo's React Native fixture).
func TestStatusFlutterWrapperIsFlutterOnly(t *testing.T) {
	r, err := runStatusJSON(t, "../../testdata/fixtures/reactnative/navigator-app")
	wantExit(t, err, ExitFindings)
	for _, c := range r.Checks {
		if c.ID == "screen.wrapper" {
			t.Errorf("screen.wrapper on %s: %+v, want Flutter only", c.Platform, c)
		}
	}
}
