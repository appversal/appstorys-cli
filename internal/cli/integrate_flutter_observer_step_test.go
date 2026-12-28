package cli

import (
	"strings"
	"testing"
)

// tabNavigatorFixture is a MaterialApp routes app whose tab shell keeps a
// nested Navigator per tab in an IndexedStack, like smooth-app's
// lib/widgets/tab_navigator.dart.
const tabNavigatorFixture = "../../testdata/fixtures/flutter/tab-navigator-app"

// The wrapper sees tabs and nested navigators by itself, so an app that has
// them is left nothing to do by hand.
func TestIntegrateFlutterTabShellNeedsNoManualStep(t *testing.T) {
	dst := t.TempDir()
	copyDir(t, tabNavigatorFixture, dst)
	out := runRootCmd(t, dst, "integrate", "--diff")
	if !strings.Contains(out, "+++ b/"+flutterWrapperFile) {
		t.Fatalf("integrate does not create the wrapper:\n%s", out)
	}
	if strings.Contains(out, "Still needed manually") {
		t.Errorf("integrate leaves a manual step:\n%s", out)
	}
}
