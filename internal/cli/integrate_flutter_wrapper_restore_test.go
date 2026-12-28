package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// BE-305: the docs' wrapper refresh is "delete lib/appstorys_screen.dart and
// re-run integrate". That only works when integrate offers the create-file
// suggestion even though every screen is already wrapped (no wrap items) —
// the gate on len(wrapped) alone made it print "No integration gaps found"
// and leave the file deleted.

// TestIntegrateFlutterRestoresDeletedWrapper integrates a stateless fixture
// (its routes come back wrapped in AppStorysScreen), deletes the generated
// wrapper, and re-plans: the create-file suggestion must come back, and
// applying it must restore a wrapper with the current source.
func TestIntegrateFlutterRestoresDeletedWrapper(t *testing.T) {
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
	if err := applySuggestions(dst, suggestions); err != nil {
		t.Fatalf("applySuggestions() error = %v", err)
	}

	if err := os.Remove(filepath.Join(dst, flutterWrapperFile)); err != nil {
		t.Fatal(err)
	}

	// Every route now returns AppStorysScreen, so nothing needs wrapping —
	// yet the deleted wrapper must still be offered.
	sitesAfter, err := scanPlatform(app, info)
	if err != nil {
		t.Fatal(err)
	}
	again, err := planIntegrateFlutter(app, sitesAfter)
	if err != nil {
		t.Fatal(err)
	}
	create := 0
	for _, s := range again {
		if s.File == flutterWrapperFile && s.Anchor == flutterWrapperAnchor {
			create++
		}
	}
	if create != 1 {
		t.Fatalf("planIntegrateFlutter() after deleting the wrapper = %d create-file suggestions (%+v), want 1", create, again)
	}
	if err := applySuggestions(dst, again); err != nil {
		t.Fatalf("applySuggestions() after delete error = %v", err)
	}
	source, err := os.ReadFile(filepath.Join(dst, flutterWrapperFile))
	if err != nil {
		t.Fatalf("the wrapper was not restored: %v", err)
	}
	for _, want := range []string{
		"with RouteAware {",
		"void didPopNext()",
		"AppStorys.routeObserver.subscribe(this, ModalRoute.of(context)!);",
	} {
		if !strings.Contains(string(source), want) {
			t.Errorf("restored lib/appstorys_screen.dart lacks %q", want)
		}
	}
}

// TestIntegrateFlutterNoWrapperUseNoCreate is the negative case: an app fully
// integrated without the wrapper (trackScreen in each State.initState, overlay
// hosts in the screens' Stacks) has nothing to wrap and never uses
// AppStorysScreen — integrate must not offer to create the file, however the
// plan is gated.
func TestIntegrateFlutterNoWrapperUseNoCreate(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, "../../testdata/fixtures/flutter/routes-app", dst)
	// routes-app's SettingsScreen is untracked; make it fully integrated the
	// way HomeScreen already is, so no screen needs wrapping.
	settings := `class SettingsScreen extends StatefulWidget {
  @override
  State<SettingsScreen> createState() => _SettingsScreenState();
}

class _SettingsScreenState extends State<SettingsScreen> {
  @override
  void initState() {
    super.initState();
    AppStorys.trackScreen('Settings', context);
  }

  @override
  Widget build(BuildContext context) {
    return Stack(
      children: [
        Text('Settings'),
        ...AppStorys.overlayElements(),
      ],
    );
  }
}
`
	if err := os.WriteFile(filepath.Join(dst, "lib", "settings_screen.dart"), []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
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
	for _, s := range suggestions {
		if s.File == flutterWrapperFile && s.Anchor == flutterWrapperAnchor {
			t.Errorf("app that never used the wrapper offered to create it: %+v", s)
		}
	}
}
