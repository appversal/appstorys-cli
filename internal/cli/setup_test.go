package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const setupHome = "import SwiftUI\n\nstruct HomeView: View {\n    var body: some View {\n        NavigationStack {\n            Text(\"x\")\n        }\n        .navigationTitle(\"Home\")\n    }\n}\n"

// setupApp is the buildable fixture with a screen in a file of its own.
func setupApp(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, xcodeprojBuildable, root)
	writeFile(t, root, "Sample/HomeView.swift", setupHome)
	gitInitCommit(t, root)
	return root
}

func changedFiles(t *testing.T, root string) string {
	t.Helper()
	cmd := exec.Command("git", "status", "--porcelain", "-uall")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func inOrder(t *testing.T, out string, want ...string) {
	t.Helper()
	at := 0
	for _, w := range want {
		i := strings.Index(out[at:], w)
		if i < 0 {
			t.Errorf("no %q, or not in order, in\n%s", w, out)
			return
		}
		at += i
	}
}

func TestSetupIsADryRunByDefault(t *testing.T) {
	root := setupApp(t)
	out, code := runForCode(t, root, "setup")
	if code != 0 || changedFiles(t, root) != "" {
		t.Errorf("exit %d, changed:\n%s", code, changedFiles(t, root))
	}
	inOrder(t, out, "AppStorys.initialize(", `trackAppStorysScreen("Home")`, "Nothing was written", "setup --apply")
	if strings.Contains(out, "init --apply") || strings.Contains(out, "integrate --apply") {
		t.Errorf("points at the single commands:\n%s", out)
	}
}

func TestSetupApplies(t *testing.T) {
	fakeXcode(t, logAuthOK, "Tracking screen (V2): Home")
	root := setupApp(t)
	out, code := runForCode(t, root, "setup", "--apply", "--run")
	if code != 0 {
		t.Errorf("exit %d", code)
	}
	inOrder(t, out, "report — setup --apply", "Steps        init: done", "integrate: done", "build: done", "run: done",
		"Installed", "Init call", "Overlays", `"Home"`, "Sample/HomeView.swift", "Still yours", "AppStorys.xcconfig", "Build        passed", "Run          passed")
	if n := strings.Count(out, "Integration report"); n != 1 {
		t.Errorf("%d reports", n)
	}
	if !strings.Contains(readRootFile(t, root, "Sample/HomeView.swift"), `.trackAppStorysScreen("Home")`) {
		t.Error("integrate's edit isn't there")
	}
	if !strings.Contains(readRootFile(t, root, "Sample/SampleApp.swift"), "AppStorys.initialize(") {
		t.Error("init's edit isn't there")
	}

	// Done already: nothing is written again, and it can still be checked.
	commitAll(t, root)
	out, code = runForCode(t, root, "setup", "--apply")
	if code != 0 || changedFiles(t, root) != "" || !strings.Contains(out, "init: nothing to add") || !strings.Contains(out, "integrate: nothing to add") {
		t.Errorf("again: exit %d\n%s\n%s", code, changedFiles(t, root), out)
	}
}

func commitAll(t *testing.T, root string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", "git add -A && git -c user.name=t -c user.email=t@t commit -qm more")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestSetupBuildIsOnUnlessTurnedOff(t *testing.T) {
	dir := fakeXcode(t)
	out, code := runForCode(t, setupApp(t), "setup", "--apply")
	if code != 0 || !strings.Contains(out, "build: done") || !strings.Contains(out, "run: not asked for (--run)") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if err := os.Remove(filepath.Join(dir, "calls.txt")); err != nil {
		t.Fatal(err)
	}
	out, code = runForCode(t, setupApp(t), "setup", "--apply", "--build=false")
	if code != 0 || !strings.Contains(out, "build: turned off") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "calls.txt")); err == nil {
		t.Error("it built")
	}
}

func TestSetupRefusesADirtyTree(t *testing.T) {
	root := setupApp(t)
	writeFile(t, root, "Sample/Mine.swift", "// mine\n")
	out, code := runForCode(t, root, "setup", "--apply")
	if code != ExitRefused || strings.TrimSpace(changedFiles(t, root)) != "?? Sample/Mine.swift" {
		t.Errorf("exit %d\n%s\n%s", code, changedFiles(t, root), out)
	}
}

// When a step fails, the report says what is done, what isn't and how to go back.
func TestSetupSaysWhereItStopped(t *testing.T) {
	fakeXcode(t)
	root := setupApp(t)
	home := filepath.Join(root, "Sample/HomeView.swift")
	if err := os.Chmod(home, 0o444); err != nil {
		t.Fatal(err)
	}
	if f, err := os.OpenFile(home, os.O_WRONLY, 0); err == nil {
		f.Close()
		t.Skip("running as a user who can write anything")
	}
	out, code := runForCode(t, root, "setup", "--apply", "--run")
	if code == 0 {
		t.Error("exit 0")
	}
	inOrder(t, out, "init: done", "integrate: FAILED", "HomeView.swift", "build: not reached", "run: not reached", "To undo")
	if readRootFile(t, root, "Sample/HomeView.swift") != setupHome {
		t.Error("the file was changed")
	}
	// What it lists is what git sees.
	for _, line := range strings.Split(strings.TrimSpace(changedFiles(t, root)), "\n") {
		if f := strings.TrimSpace(line)[2:]; !strings.Contains(out, strings.TrimSpace(f)) {
			t.Errorf("%s was changed and isn't listed", f)
		}
	}
}

func TestSetupBuildAndRunFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		file string
		want []string
	}{
		"build": {"fail-build", []string{"init: done", "integrate: done", "build: FAILED", "run: not reached", "To undo"}},
		"run":   {"app-stops", []string{"build: done", "run: FAILED", "Run          FAILED"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := fakeXcode(t)
			writeFile(t, dir, tc.file, "")
			out, code := runForCode(t, setupApp(t), "setup", "--apply", "--run")
			if code != ExitFindings {
				t.Errorf("exit %d", code)
			}
			inOrder(t, out, tc.want...)
			// The key is often still to be pasted: what was written is fine.
			if name == "run" && strings.Contains(out, "To undo") {
				t.Errorf("suggests undoing changes that build:\n%s", out)
			}
		})
	}
}

func TestSetupElsewhere(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, "../../testdata/fixtures/flutter/init-missing", root)
	gitInitCommit(t, root)
	out, code := runForCode(t, root, "setup", "--apply")
	if code != 0 || changedFiles(t, root) == "" {
		t.Errorf("exit %d\n%s", code, out)
	}
	inOrder(t, out, "report — setup --apply", "init: done", "integrate: nothing to add", "Files", "Still yours")
	for _, not := range []string{"iOS Simulator", "Build  ", "build:"} {
		if strings.Contains(out, not) {
			t.Errorf("%q for a Flutter app:\n%s", not, out)
		}
	}
	if out, code := runForCode(t, root, "setup", "--apply", "--run"); code != ExitUsageOrConfig {
		t.Errorf("--run: exit %d\n%s", code, out)
	}
}

// A change within a line adds no line, and is still a change.
func TestSetupCountsChangesWithinALine(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	copyDir(t, "../../testdata/fixtures/android/init-missing-app", root)
	gitInitCommit(t, root)
	out, _ := runForCode(t, root, "setup", "--apply")
	if !strings.Contains(out, "edit  app/src/main/AndroidManifest.xml") || strings.Contains(out, "+0 ") {
		t.Errorf("%s", out)
	}
}
