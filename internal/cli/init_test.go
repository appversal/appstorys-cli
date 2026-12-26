package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

// runRootCmd runs a command against root and returns what it printed.
func runRootCmd(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(append([]string{"--root", root}, args...))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute(%v) error = %v\n%s", args, err, out.String())
	}
	return out.String()
}

func planFor(t *testing.T, root string) []suggestionSummary {
	t.Helper()
	app := testApp(t, root)
	info, ok := mustDetect(t, app, project.Android)
	if !ok {
		t.Fatal("android not detected")
	}
	sites, err := scanPlatform(app, info)
	if err != nil {
		t.Fatalf("scanPlatform() error = %v", err)
	}
	classes, err := allKotlinClasses(app)
	if err != nil {
		t.Fatalf("allKotlinClasses() error = %v", err)
	}
	suggestions, _, err := planInitAndroid(app, sites, classes, false)
	if err != nil {
		t.Fatalf("planInitAndroid() error = %v", err)
	}
	out := make([]suggestionSummary, len(suggestions))
	for i, s := range suggestions {
		out[i] = suggestionSummary{File: s.File, Kind: s.Kind}
	}
	return out
}

type suggestionSummary struct {
	File string
	Kind string
}

func TestPlanInitAndroidAlreadyDone(t *testing.T) {
	got := planFor(t, "../../testdata/fixtures/android/sample-app")
	if len(got) != 0 {
		t.Errorf("planInitAndroid() = %+v, want no suggestions (already initialized)", got)
	}
}

func TestPlanInitAndroidMisplacedInitIsLeftAlone(t *testing.T) {
	// doctor-broken has an init call (in the wrong place), which the
	// planner deliberately doesn't try to move/delete (patch is
	// insertion-only) — it should propose nothing.
	got := planFor(t, "../../testdata/fixtures/android/doctor-broken")
	if len(got) != 0 {
		t.Errorf("planInitAndroid() = %+v, want no suggestions (won't move an existing call)", got)
	}
}

func TestPlanInitAndroidNoApplicationClass(t *testing.T) {
	got := planFor(t, "../../testdata/fixtures/android/init-missing-app")
	if len(got) != 2 {
		t.Fatalf("planInitAndroid() = %+v, want 2 suggestions (new App.kt + manifest registration)", got)
	}
	if got[0].File != "app/src/main/java/com/example/fresh/App.kt" {
		t.Errorf("suggestions[0].File = %q, want the new App.kt path", got[0].File)
	}
	if got[1].File != "app/src/main/AndroidManifest.xml" {
		t.Errorf("suggestions[1].File = %q, want AndroidManifest.xml", got[1].File)
	}
}

func TestPlanInitAndroidMissingCallOnly(t *testing.T) {
	got := planFor(t, "../../testdata/fixtures/android/init-missing-call")
	if len(got) != 2 {
		t.Fatalf("planInitAndroid() = %+v, want 2 suggestions (the init call and its import)", got)
	}
	for _, s := range got {
		if s.File != "app/src/main/java/com/example/hascall/App.kt" {
			t.Errorf("File = %q, want the existing App.kt", s.File)
		}
	}
}

// A dry run must say how to write the change. A diff on its own reads as a
// prompt: the developer types "y", the shell answers "command not found", and
// the change is never applied.
func TestInitDryRunSaysHowToApply(t *testing.T) {
	root := writeFiles(t, swiftAppWith(`import SwiftUI

@main
struct MyApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`))
	path := filepath.Join(root, "Sources/T/App.swift")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	out := runRootCmd(t, root, "init")
	if !strings.Contains(out, "init --apply") {
		t.Errorf("init without --apply does not say how to write the change:\n%s", out)
	}
	if !strings.Contains(out, "Nothing was written") {
		t.Errorf("init without --apply does not say the tree is untouched:\n%s", out)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("init without --apply changed the file:\n%s", after)
	}
}

// --apply needs a git repository so the change can be reviewed and reverted.
// A project that is not one must be told that, not handed git's exit status.
func TestInitApplyOutsideAGitRepoSaysSo(t *testing.T) {
	root := writeFiles(t, swiftAppWith(`import SwiftUI

@main
struct MyApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
`))
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--root", root, "init", "--apply"})
	err := cmd.Execute()
	if err == nil {
		t.Fatalf("init --apply outside a git repo succeeded, want a refusal:\n%s", out.String())
	}
	if !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("error = %q, want it to say the directory is not a git repository", err)
	}
}
