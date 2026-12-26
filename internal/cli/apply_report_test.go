package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitInitCommit makes root a git repository with everything committed, so
// --apply accepts it.
func gitInitCommit(t *testing.T, root string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-qm", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// After `init --apply` and `integrate --apply` the developer reviews and
// approves: the report says what was installed and configured, every file
// changed, the screens and their names, what is still theirs (the key), and
// whether the app was built.
func TestApplyPrintsAnIntegrationReport(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	// A SwiftUI screen for integrate to track.
	if err := os.WriteFile(filepath.Join(root, "Sample/HomeView.swift"), []byte(`import SwiftUI

struct HomeView: View {
    var body: some View {
        NavigationStack {
            Text("Home")
        }
    }
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInitCommit(t, root)

	out := runRootCmd(t, root, "init", "--apply")
	for _, want := range []string{
		"Integration report — init --apply",
		"Installed    AppStorys_iOS 5.0.6 Swift package, linked into the app target",
		"Configured   API key build settings; the key itself goes in AppStorys.xcconfig",
		"new   AppStorys-Info.plist",
		"Init call    added at the app's entry point",
		"new   AppStorys.xcconfig",
		"Sample.xcodeproj/project.pbxproj",
		"Sample/SampleApp.swift",
		"paste your AppStorys API key into AppStorys.xcconfig",
		"Build        not run — add --build",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("init --apply output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Still needed manually") {
		t.Errorf("the manual steps are printed twice, outside the report:\n%s", out)
	}

	gitInitCommit(t, root)
	out = runRootCmd(t, root, "integrate", "--apply")
	for _, want := range []string{
		"Integration report — integrate --apply",
		"Overlays     host added to the root view",
		"Screens      1 tracked",
		`"Home"`,
		"Sample/HomeView.swift",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("integrate --apply output lacks %q:\n%s", want, out)
		}
	}
}

// The build section lists the compiler's errors once each, with paths the
// developer can open from the repository root.
func TestBuildErrorsAreDistinctAndRootRelative(t *testing.T) {
	root := t.TempDir()
	abs, _ := filepath.Abs(root)
	real, _ := filepath.EvalSymlinks(abs)
	log := strings.Join([]string{
		"CompileSwift normal arm64",
		real + "/Share/ShareViewController.swift:82:9: error: cannot find 'trackAppStorysScreen' in scope",
		"   |         `- error: cannot find 'trackAppStorysScreen' in scope",
		real + "/Share/ShareViewController.swift:82:9: error: cannot find 'trackAppStorysScreen' in scope",
		"** BUILD FAILED **",
	}, "\n")
	got := buildErrors(log, root)
	if len(got) != 1 || got[0] != "Share/ShareViewController.swift:82:9: error: cannot find 'trackAppStorysScreen' in scope" {
		t.Errorf("buildErrors() = %q, want the one error, root-relative", got)
	}
}

// The scheme built is the app target's when there is one, and otherwise the
// same one whatever order xcodebuild lists them in.
func TestChooseSchemeIsDeterministic(t *testing.T) {
	if got := chooseScheme([]string{"Widgets", "App", "AppTests"}, "App"); got != "App" {
		t.Errorf("chooseScheme() = %q, want the app target's scheme", got)
	}
	a := chooseScheme([]string{"Zeta", "Alpha", "Mid"}, "Missing")
	b := chooseScheme([]string{"Mid", "Zeta", "Alpha"}, "Missing")
	if a != "Alpha" || b != "Alpha" {
		t.Errorf("chooseScheme() = %q / %q, want Alpha in both orders", a, b)
	}
}

// gitCommitAll commits what a test's command wrote, so the next --apply runs.
func gitCommitAll(t *testing.T, root string) {
	t.Helper()
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "next")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
}

// gitCommitNew is gitCommitAll, with the files the command created.
func gitCommitNew(t *testing.T, root string) {
	t.Helper()
	cmd := exec.Command("git", "add", "-A")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	gitCommitAll(t, root)
}
