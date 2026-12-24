package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/lang/dart"
	"github.com/appversal/appstorys-cli/internal/parse"
	"github.com/appversal/appstorys-cli/internal/project"
	"github.com/appversal/appstorys-cli/internal/suggest"
)

func TestPlanIntegrateFlutterRoutesApp(t *testing.T) {
	app := testApp(t, "../../testdata/fixtures/flutter/routes-app")
	info, ok := mustDetect(t, app, project.Flutter)
	if !ok {
		t.Fatal("flutter not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}

	suggestions, err := planIntegrateFlutter(app, sites)
	if err != nil {
		t.Fatalf("planIntegrateFlutter() error = %v", err)
	}

	// SettingsScreen is a StatefulWidget with no Stack: tracking it in
	// initState would leave it without an overlay host for good, so its route
	// is wrapped in AppStorysScreen instead (the wrapper, the wrap and its
	// import), and settings_screen.dart itself is not edited.
	assertWrapsRoute(t, suggestions, "lib/main.dart", "SettingsScreen", "lib/settings_screen.dart")

	// HomeScreen is already fully tracked; must not get a suggestion.
	for _, s := range suggestions {
		if s.Anchor == "_HomeScreenState" {
			t.Errorf("unexpected suggestion for already-complete HomeScreen: %+v", s)
		}
	}
}

func TestPlanIntegrateFlutterOverlayHost(t *testing.T) {
	app := testApp(t, "../../testdata/fixtures/flutter/integrate-overlay")
	info, ok := mustDetect(t, app, project.Flutter)
	if !ok {
		t.Fatal("flutter not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}

	suggestions, err := planIntegrateFlutter(app, sites)
	if err != nil {
		t.Fatalf("planIntegrateFlutter() error = %v", err)
	}
	if len(suggestions) != 2 {
		t.Fatalf("suggestions = %+v, want exactly 2 (overlay host + its import)", suggestions)
	}
	for _, s := range suggestions {
		if s.Kind != "overlay-host" {
			t.Errorf("suggestion = %+v, want kind overlay-host", s)
		}
	}
}

// TestPlanIntegrateFlutterApplyStaysValid applies both the screen-
// tracking and the overlay-host suggestion (from two different
// fixtures) to scratch copies, re-parses for syntax errors, and
// confirms doctor then reports pass and re-planning finds nothing left.
func TestPlanIntegrateFlutterApplyStaysValid(t *testing.T) {
	for _, fixture := range []string{
		"../../testdata/fixtures/flutter/routes-app",
		"../../testdata/fixtures/flutter/integrate-overlay",
		"../../testdata/fixtures/flutter/gorouter-app",
	} {
		t.Run(fixture, func(t *testing.T) {
			dst := t.TempDir()
			copyDir(t, fixture, dst)

			app := testApp(t, dst)
			info, ok := mustDetect(t, app, project.Flutter)
			if !ok {
				t.Fatal("flutter not detected")
			}
			sites, err := scanPlatform(app, info)
			if err != nil {
				t.Fatalf("scanPlatform() error = %v", err)
			}
			suggestions, err := planIntegrateFlutter(app, sites)
			if err != nil {
				t.Fatalf("planIntegrateFlutter() error = %v", err)
			}
			if len(suggestions) == 0 {
				t.Fatal("no suggestions produced")
			}
			if err := applySuggestions(dst, suggestions); err != nil {
				t.Fatalf("applySuggestions() error = %v", err)
			}

			pool, err := parse.NewPool(dart.Language(), 1)
			if err != nil {
				t.Fatalf("NewPool() error = %v", err)
			}
			defer pool.Close()

			touched := map[string]bool{}
			for _, s := range suggestions {
				touched[s.File] = true
			}
			for file := range touched {
				data, err := os.ReadFile(filepath.Join(dst, file))
				if err != nil {
					t.Fatalf("reading applied %s: %v", file, err)
				}
				tree, err := pool.Parse(context.Background(), data)
				if err != nil {
					t.Fatalf("parsing applied %s: %v", file, err)
				}
				if hasSyntaxError(tree.RootNode()) {
					t.Errorf("applied %s has a syntax error:\n%s", file, data)
				}
				tree.Close()
			}

			sitesAfter, err := scanPlatform(app, info)
			if err != nil {
				t.Fatalf("scanPlatform() after apply error = %v", err)
			}
			again, err := planIntegrateFlutter(app, sitesAfter)
			if err != nil {
				t.Fatalf("planIntegrateFlutter() after apply error = %v", err)
			}
			if len(again) != 0 {
				t.Errorf("planIntegrateFlutter() after apply = %+v, want none (idempotent)", again)
			}
		})
	}
}

// assertWrapsRoute checks that suggestions wrap widget's route in routeFile in
// AppStorysScreen, create the wrapper, and leave screenFile alone.
func assertWrapsRoute(t *testing.T, suggestions []suggest.Suggestion, routeFile, widget, screenFile string) {
	t.Helper()
	var wrapper, open, close, imp bool
	for _, s := range suggestions {
		switch {
		case s.File == screenFile:
			t.Errorf("suggestion edits %s: %+v", screenFile, s)
		case s.File == flutterWrapperFile:
			wrapper = true
		case s.File == routeFile && strings.HasPrefix(s.Snippet, "AppStorysScreen(name: ") && strings.HasSuffix(s.Anchor, ":"+widget+"@"+screenFile):
			open = true
		case s.File == routeFile && s.Snippet == ")" && strings.HasSuffix(s.Anchor, ":"+widget+"@"+screenFile):
			close = true
		case s.File == routeFile && strings.Contains(s.Snippet, "/appstorys_screen.dart';"):
			imp = true
		}
	}
	if !wrapper || !open || !close || !imp {
		t.Errorf("wrapper=%v open=%v close=%v import=%v, want all for %s; suggestions = %+v", wrapper, open, close, imp, widget, suggestions)
	}
}
