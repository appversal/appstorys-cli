package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// Both shapes an Xcode project can take: the classic one that lists every
// source file per target, and the Xcode 16 one that synchronises a folder into
// the target.
var xcodeprojFixtures = []string{
	"../../testdata/fixtures/ios/xcodeproj-extension",
	"../../testdata/fixtures/ios/xcodeproj-synchronized",
}

// An app-extension view controller is not a screen of the app: the extension is
// a separate target that cannot import the SDK, so a tracking call suggested
// there does not compile. The app's own view controller, in the same project,
// must still be discovered.
func TestDoctorSwiftIgnoresAppExtensionScreens(t *testing.T) {
	for _, root := range xcodeprojFixtures {
		t.Run(filepath.Base(root), func(t *testing.T) {
			app := testApp(t, root)
			info, ok := mustDetect(t, app, project.IOS)
			if !ok {
				t.Fatal("ios not detected")
			}
			sites, err := scanPlatform(app, info)
			if err != nil {
				t.Fatalf("scanPlatform() error = %v", err)
			}

			results, err := doctorSwift(app, sites)
			if err != nil {
				t.Fatalf("doctorSwift() error = %v", err)
			}

			home := findResult(results, "screen", "HomeViewController")
			if home == nil || home.Status != "pass" || home.TrackedAs != "Home" {
				t.Errorf("HomeViewController = %+v, want pass/Home (the app's own screen)", home)
			}
			if ext := findResult(results, "screen", "NotificationViewController"); ext != nil {
				t.Errorf("the app extension's view controller was reported as a screen: %+v", ext)
			}
		})
	}
}

// integrate must not propose an edit inside a target the SDK cannot be
// imported from.
func TestIntegrateSwiftIgnoresAppExtensionFiles(t *testing.T) {
	for _, root := range xcodeprojFixtures {
		t.Run(filepath.Base(root), func(t *testing.T) {
			app := testApp(t, root)
			info, ok := mustDetect(t, app, project.IOS)
			if !ok {
				t.Fatal("ios not detected")
			}
			sites, err := scanPlatform(app, info)
			if err != nil {
				t.Fatalf("scanPlatform() error = %v", err)
			}

			suggestions, err := planIntegrateSwift(app, sites)
			if err != nil {
				t.Fatalf("planIntegrateSwift() error = %v", err)
			}
			for _, s := range suggestions {
				if strings.Contains(s.File, "AppStoryNotificationExt") {
					t.Errorf("integrate proposes an edit in the extension's target: %s (%s)", s.File, s.Reason)
				}
			}
		})
	}
}

// status says what it did not check, rather than leaving the developer to
// wonder why their extension's file was ignored.
func TestStatusReportsSkippedOtherTargetFiles(t *testing.T) {
	for _, root := range xcodeprojFixtures {
		t.Run(filepath.Base(root), func(t *testing.T) {
			app := testApp(t, root)
			info, ok := mustDetect(t, app, project.IOS)
			if !ok {
				t.Fatal("ios not detected")
			}

			if got := skippedNonAppFiles(app, info); got != 1 {
				t.Errorf("skippedNonAppFiles() = %d, want 1 (the extension's view controller)", got)
			}

			r, err := runStatusJSON(t, root)
			wantExit(t, err, ExitFindings)
			discovered := wantStatus(t, r, "screens.discovered", CheckPass)
			if !strings.Contains(discovered.Reason, "1 Swift file(s) in other Xcode targets") {
				t.Errorf("screens.discovered reason = %q, want it to name the skipped file", discovered.Reason)
			}
		})
	}

	// A SwiftPM package has no Xcode targets, so nothing is skipped there.
	swiftpm := testApp(t, "../../testdata/fixtures/ios/sample-app")
	infoPM, ok := mustDetect(t, swiftpm, project.IOS)
	if !ok {
		t.Fatal("ios (swiftpm) not detected")
	}
	if got := skippedNonAppFiles(swiftpm, infoPM); got != 0 {
		t.Errorf("skippedNonAppFiles(swiftpm) = %d, want 0", got)
	}
}
