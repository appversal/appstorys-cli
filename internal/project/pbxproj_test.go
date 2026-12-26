package project

import (
	"os"
	"path/filepath"
	"testing"
)

// The two shapes an Xcode project can take: the classic one, which lists every
// source file in a sources build phase, and the Xcode 16 one, which synchronises
// a folder into the target instead.
var xcodeprojFixtures = []string{
	"../../testdata/fixtures/ios/xcodeproj-extension",
	"../../testdata/fixtures/ios/xcodeproj-synchronized",
}

const extFixture = "../../testdata/fixtures/ios/xcodeproj-extension"

const extensionFile = "AppStoryNotificationExt/NotificationViewController.swift"

func TestReadTargetMembershipSeparatesAppFromExtension(t *testing.T) {
	for _, root := range xcodeprojFixtures {
		t.Run(filepath.Base(root), func(t *testing.T) {
			m := ReadTargetMembership(root, []string{"Appversal_demo.xcodeproj/project.pbxproj"})

			if !m.Resolved {
				t.Fatal("membership not resolved for a project with an application target")
			}
			for _, f := range []string{
				"Appversal_demo/Appversal_demoApp.swift",
				"Appversal_demo/HomeViewController.swift",
			} {
				if !m.Keeps(f) {
					t.Errorf("Keeps(%q) = false, want true: the app target compiles it", f)
				}
			}
			if m.Keeps(extensionFile) {
				t.Error("Keeps(extension file) = true, want false: only the app-extension target compiles it")
			}
		})
	}
}

// A file no target claims is kept. Dropping it would silently stop checking
// code the developer expects to be checked.
func TestReadTargetMembershipKeepsUnclaimedFiles(t *testing.T) {
	for _, root := range xcodeprojFixtures {
		t.Run(filepath.Base(root), func(t *testing.T) {
			m := ReadTargetMembership(root, []string{"Appversal_demo.xcodeproj/project.pbxproj"})

			if !m.Keeps("Appversal_demo/AddedLaterButNotInTheProject.swift") {
				t.Error("a file no target claims was dropped")
			}
		})
	}
}

// An app target that also claims the file wins, so a file shared between the
// app and an extension is still checked.
func TestReadTargetMembershipPrefersTheAppTarget(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 56;
	objects = {
		B1 /* Shared.swift in Sources */ = {isa = PBXBuildFile; fileRef = F1 /* Shared.swift */; };
		B2 /* Shared.swift in Sources */ = {isa = PBXBuildFile; fileRef = F1 /* Shared.swift */; };
		F1 /* Shared.swift */ = {isa = PBXFileReference; lastKnownFileType = sourcecode.swift; path = Shared.swift; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (G1, G2); sourceTree = "<group>"; };
		G1 /* App */ = {isa = PBXGroup; children = (F1); path = App; sourceTree = "<group>"; };
		G2 /* Ext */ = {isa = PBXGroup; children = (); path = Ext; sourceTree = "<group>"; };
		T1 /* App */ = {isa = PBXNativeTarget; buildPhases = (S1); name = App; productType = "com.apple.product-type.application"; };
		T2 /* Ext */ = {isa = PBXNativeTarget; buildPhases = (S2); name = Ext; productType = "com.apple.product-type.app-extension"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (B1); };
		S2 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (B2); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1, T2); };
	};
	rootObject = P1;
}
`)

	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if !m.Resolved {
		t.Fatal("membership not resolved")
	}
	if !m.Keeps("App/Shared.swift") {
		t.Error("a file compiled by the app target was dropped because another target compiles it too")
	}
}

// An unreadable or unrecognised project must not filter anything: the CLI
// falls back to today's behaviour rather than hiding screens.
func TestReadTargetMembershipUnresolved(t *testing.T) {
	for name, rels := range map[string][]string{
		"no project":   nil,
		"missing file": {"Nope.xcodeproj/project.pbxproj"},
	} {
		m := ReadTargetMembership(extFixture, rels)
		if m.Resolved {
			t.Errorf("%s: Resolved = true, want false", name)
		}
		if !m.Keeps(extensionFile) {
			t.Errorf("%s: an unresolved project dropped a file", name)
		}
	}
}

// A project file the scanner cannot follow (no object table) resolves to
// nothing rather than to an empty project.
func TestReadTargetMembershipRejectsUnparsableProject(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, "not a project file\n")

	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if m.Resolved {
		t.Error("Resolved = true for a file with no objects")
	}
	if !m.Keeps("Sources/Whatever.swift") {
		t.Error("an unparsable project dropped a file")
	}
}

// A project with no application target (a framework package) resolves to
// nothing, so nothing is filtered.
func TestReadTargetMembershipWithoutAnAppTarget(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 56;
	objects = {
		F1 /* Kit.swift */ = {isa = PBXFileReference; lastKnownFileType = sourcecode.swift; path = Kit.swift; sourceTree = "<group>"; };
		B1 /* Kit.swift in Sources */ = {isa = PBXBuildFile; fileRef = F1 /* Kit.swift */; };
		G0 = {isa = PBXGroup; children = (G1); sourceTree = "<group>"; };
		G1 /* Kit */ = {isa = PBXGroup; children = (F1); path = Kit; sourceTree = "<group>"; };
		T1 /* Kit */ = {isa = PBXNativeTarget; buildPhases = (S1); name = Kit; productType = "com.apple.product-type.framework"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (B1); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1); };
	};
	rootObject = P1;
}
`)

	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if m.Resolved {
		t.Error("Resolved = true for a project with no application target")
	}
	if !m.Keeps("Kit/Kit.swift") {
		t.Error("a project with no application target dropped a file")
	}
}

// A file an exception set names is kept only when the project has an
// application target at all: a project with none is not one the CLI can filter,
// so nothing in it may be dropped.
func TestReadTargetMembershipWithoutAnAppTargetKeepsExceptionFiles(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		X1 /* Exceptions for "Ext" folder in "Kit" target */ = {
			isa = PBXFileSystemSynchronizedBuildFileExceptionSet;
			membershipExceptions = (
				Shared.swift,
			);
			target = T1 /* Kit */;
		};
		Y1 /* Kit */ = {isa = PBXFileSystemSynchronizedRootGroup; path = Kit; sourceTree = "<group>"; };
		Y2 /* Ext */ = {
			isa = PBXFileSystemSynchronizedRootGroup;
			exceptions = (X1);
			path = Ext;
			sourceTree = "<group>";
		};
		G0 = {isa = PBXGroup; children = (Y1, Y2); sourceTree = "<group>"; };
		T1 /* Kit */ = {isa = PBXNativeTarget; buildPhases = (S1); fileSystemSynchronizedGroups = (Y1); name = Kit; productType = "com.apple.product-type.framework"; };
		T2 /* Ext */ = {isa = PBXNativeTarget; buildPhases = (S2); fileSystemSynchronizedGroups = (Y2); name = Ext; productType = "com.apple.product-type.app-extension"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		S2 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1, T2); };
	};
	rootObject = P1;
}
`)

	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if m.Resolved {
		t.Error("Resolved = true for a project with no application target")
	}
	for _, f := range []string{"Kit/Kit.swift", "Ext/Shared.swift", "Ext/Other.swift"} {
		if !m.Keeps(f) {
			t.Errorf("Keeps(%q) = false, want true: nothing may be filtered without an application target", f)
		}
	}
}

// An app clip and a watch app are applications, not "another target": an app
// clip can import the SDK, so its files are app code and must stay checked.
func TestReadTargetMembershipCountsEveryApplicationShape(t *testing.T) {
	for _, productType := range []string{
		"com.apple.product-type.application.onDemandInstallCapableApplication",
		"com.apple.product-type.application.watchapp2",
	} {
		t.Run(productType, func(t *testing.T) {
			dir := t.TempDir()
			writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		Y1 /* App */ = {isa = PBXFileSystemSynchronizedRootGroup; path = App; sourceTree = "<group>"; };
		Y2 /* Ext */ = {isa = PBXFileSystemSynchronizedRootGroup; path = Ext; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (Y1, Y2); sourceTree = "<group>"; };
		T1 /* App */ = {isa = PBXNativeTarget; buildPhases = (S1); fileSystemSynchronizedGroups = (Y1); name = App; productType = "`+productType+`"; };
		T2 /* Ext */ = {isa = PBXNativeTarget; buildPhases = (S2); fileSystemSynchronizedGroups = (Y2); name = Ext; productType = "com.apple.product-type.app-extension"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		S2 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1, T2); };
	};
	rootObject = P1;
}
`)

			m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
			if !m.Resolved {
				t.Fatalf("%s: Resolved = false, want true (it is an application)", productType)
			}
			if !m.Keeps("App/HomeViewController.swift") {
				t.Errorf("%s: an application target's file was dropped", productType)
			}
			if m.Keeps("Ext/NotificationViewController.swift") {
				t.Errorf("%s: the extension's file was kept", productType)
			}
		})
	}
}

// A synchronised-folder exception set names files inside the folder. The list
// does not say whether they are added to or removed from the target, so a file
// it names is kept: an exception we misread must not hide a screen.
func TestReadTargetMembershipKeepsExceptionFiles(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		X1 /* Exceptions for "Ext" folder in "App" target */ = {
			isa = PBXFileSystemSynchronizedBuildFileExceptionSet;
			membershipExceptions = (
				Shared.swift,
				"Spaced File.swift",
			);
			target = T1 /* App */;
		};
		Y1 /* App */ = {isa = PBXFileSystemSynchronizedRootGroup; path = App; sourceTree = "<group>"; };
		Y2 /* Ext */ = {
			isa = PBXFileSystemSynchronizedRootGroup;
			exceptions = (X1);
			path = Ext;
			sourceTree = "<group>";
		};
		G0 = {isa = PBXGroup; children = (Y1, Y2); sourceTree = "<group>"; };
		T1 /* App */ = {isa = PBXNativeTarget; buildPhases = (S1); fileSystemSynchronizedGroups = (Y1); name = App; productType = "com.apple.product-type.application"; };
		T2 /* Ext */ = {isa = PBXNativeTarget; buildPhases = (S2); fileSystemSynchronizedGroups = (Y2); name = Ext; productType = "com.apple.product-type.app-extension"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		S2 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1, T2); };
	};
	rootObject = P1;
}
`)

	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if !m.Resolved {
		t.Fatal("membership not resolved")
	}
	for _, f := range []string{"Ext/Shared.swift", "Ext/Spaced File.swift"} {
		if !m.Keeps(f) {
			t.Errorf("Keeps(%q) = false, want true: an exception set names it", f)
		}
	}
	if m.Keeps("Ext/OnlyTheExtension.swift") {
		t.Error("a file only the extension's folder claims was kept")
	}
}

// The CLI walks --root, so it sees the extension's file; the count is what
// `status` reports as not checked.
func TestSkippedNonAppSwiftFiles(t *testing.T) {
	for _, root := range xcodeprojFixtures {
		t.Run(filepath.Base(root), func(t *testing.T) {
			if got := SkippedNonAppSwiftFiles(root); got != 1 {
				t.Errorf("SkippedNonAppSwiftFiles() = %d, want 1 (the extension's view controller)", got)
			}
		})
	}

	// A SwiftPM package has no Xcode targets, so nothing is skipped.
	if got := SkippedNonAppSwiftFiles("../../testdata/fixtures/ios/sample-app"); got != 0 {
		t.Errorf("SkippedNonAppSwiftFiles(swiftpm) = %d, want 0", got)
	}
}

// The adapter's file list is what every iOS command reads, so the filter has
// to be visible there.
func TestIOSAdapterFilesSkipOtherTargets(t *testing.T) {
	for _, root := range xcodeprojFixtures {
		t.Run(filepath.Base(root), func(t *testing.T) {
			files, err := NewIOSAdapter().Files(root)
			if err != nil {
				t.Fatalf("Files() error = %v", err)
			}

			seen := map[string]bool{}
			for _, f := range files {
				seen[f] = true
			}
			if seen[extensionFile] {
				t.Error("the extension's file is in the adapter's file list")
			}
			for _, want := range []string{
				"Appversal_demo/Appversal_demoApp.swift",
				"Appversal_demo/HomeViewController.swift",
			} {
				if !seen[want] {
					t.Errorf("the app's own file %s is missing from the adapter's file list", want)
				}
			}
		})
	}
}

// writePBX writes a project.pbxproj into a fresh App.xcodeproj under dir.
func writePBX(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "App.xcodeproj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "App.xcodeproj", "project.pbxproj"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// IceCubesApp's shape: the extension's folder is synchronised into no target,
// and an exception set for the extension target names one file in it. Xcode
// reads that as "add this file to the extension", so it is extension code — a
// tracking call written there does not compile ("cannot find
// 'trackAppStorysScreen' in scope" in the share extension).
func TestReadTargetMembershipAnExceptionCanAddAFileToAnExtension(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		X1 /* Exceptions for "Share" folder in "Share" target */ = {
			isa = PBXFileSystemSynchronizedBuildFileExceptionSet;
			membershipExceptions = (
				ShareViewController.swift,
			);
			target = T2 /* Share */;
		};
		Y1 /* App */ = {isa = PBXFileSystemSynchronizedRootGroup; path = App; sourceTree = "<group>"; };
		Y2 /* Share */ = {isa = PBXFileSystemSynchronizedRootGroup; exceptions = (X1); path = Share; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (Y1, Y2); sourceTree = "<group>"; };
		T1 /* App */ = {isa = PBXNativeTarget; buildPhases = (S1); fileSystemSynchronizedGroups = (Y1); name = App; productType = "com.apple.product-type.application"; };
		T2 /* Share */ = {isa = PBXNativeTarget; buildPhases = (S2); name = Share; productType = "com.apple.product-type.app-extension"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		S2 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1, T2); };
	};
	rootObject = P1;
}
`)
	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if !m.Resolved {
		t.Fatal("membership not resolved")
	}
	if m.Keeps("Share/ShareViewController.swift") {
		t.Error("Keeps(Share/ShareViewController.swift) = true, want false: the exception set adds it to the extension")
	}
	if !m.Keeps("App/HomeView.swift") {
		t.Error("the app target's own file was dropped")
	}
}

// An exception set for the app target on a folder the app synchronises takes
// the file out of the app.
func TestReadTargetMembershipAnExceptionCanRemoveAFileFromTheApp(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		X1 /* Exceptions for "App" folder in "App" target */ = {
			isa = PBXFileSystemSynchronizedBuildFileExceptionSet;
			membershipExceptions = (
				Info.plist,
				Excluded.swift,
			);
			target = T1 /* App */;
		};
		Y1 /* App */ = {isa = PBXFileSystemSynchronizedRootGroup; exceptions = (X1); path = App; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (Y1); sourceTree = "<group>"; };
		T1 /* App */ = {isa = PBXNativeTarget; buildPhases = (S1); fileSystemSynchronizedGroups = (Y1); name = App; productType = "com.apple.product-type.application"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1); };
	};
	rootObject = P1;
}
`)
	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if m.Keeps("App/Excluded.swift") {
		t.Error("Keeps(App/Excluded.swift) = true, want false: the exception set takes it out of the app")
	}
	if !m.Keeps("App/Kept.swift") {
		t.Error("a file the app's folder still holds was dropped")
	}
}

// A local Swift package is its own module: no Xcode target compiles its sources
// directly, and it cannot see the SDK unless its own manifest depends on it.
// IceCubesApp keeps most of its code in Packages/*; a tracking call written into
// Packages/StatusKit did not compile.
func TestReadTargetMembershipSkipsLocalPackageSources(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		Y1 /* App */ = {isa = PBXFileSystemSynchronizedRootGroup; path = App; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (Y1); sourceTree = "<group>"; };
		T1 /* App */ = {isa = PBXNativeTarget; buildPhases = (S1); fileSystemSynchronizedGroups = (Y1); name = App; productType = "com.apple.product-type.application"; };
		S1 /* Sources */ = {isa = PBXSourcesBuildPhase; files = (); };
		P1 /* Project object */ = {isa = PBXProject; mainGroup = G0; targets = (T1); };
	};
	rootObject = P1;
}
`)
	for _, f := range []string{"Package.swift", "Packages/Kit/Package.swift"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("// swift-tools-version:5.9\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if m.Keeps("Packages/Kit/Sources/Kit/Editor/TextView.swift") {
		t.Error("a local package's source was kept")
	}
	// A Package.swift at the root is not a nested package: the app's own
	// unclaimed files stay checked.
	if !m.Keeps("Scripts/Unclaimed.swift") {
		t.Error("an unclaimed file outside any nested package was dropped")
	}
	if !m.Keeps("App/HomeView.swift") {
		t.Error("the app target's file was dropped")
	}
}

// A file one app target leaves out of a folder it shares is still in the other.
func TestReadTargetMembershipFileOneAppTargetLeavesOut(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objects = {
		X1 = {isa = PBXFileSystemSynchronizedBuildFileExceptionSet; membershipExceptions = (Main.swift, None.swift); target = T2; };
		X2 = {isa = PBXFileSystemSynchronizedBuildFileExceptionSet; membershipExceptions = (None.swift); target = T1; };
		Y1 = {isa = PBXFileSystemSynchronizedRootGroup; exceptions = (X1, X2); path = App; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (Y1); sourceTree = "<group>"; };
		T1 = {isa = PBXNativeTarget; buildPhases = (); fileSystemSynchronizedGroups = (Y1); name = App; productType = "com.apple.product-type.application"; };
		T2 = {isa = PBXNativeTarget; buildPhases = (); fileSystemSynchronizedGroups = (Y1); name = Clip; productType = "com.apple.product-type.application.on-demand-install-capable"; };
		P1 = {isa = PBXProject; mainGroup = G0; targets = (T1, T2); };
	};
	rootObject = P1;
}
`)
	m := ReadTargetMembership(dir, []string{"App.xcodeproj/project.pbxproj"})
	if !m.Keeps("App/Main.swift") {
		t.Error("App/Main.swift is still in the App target")
	}
	if m.Keeps("App/None.swift") {
		t.Error("App/None.swift is in no app target")
	}
}
