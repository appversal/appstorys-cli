package patch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInsert(t *testing.T) {
	got := Insert([]byte("abcdef"), 3, "XYZ")
	if string(got) != "abcXYZdef" {
		t.Errorf("Insert() = %q, want %q", got, "abcXYZdef")
	}
}

func TestRenderExistingFile(t *testing.T) {
	original := []byte("line1\nline2\nline3\n")
	at := len("line1\n") // right before line2
	edit := Edit{File: "a.txt", InsertAt: at, Snippet: "inserted\n"}

	diff := Render(edit, original)
	if !strings.Contains(diff, "+inserted") {
		t.Errorf("diff missing inserted line: %s", diff)
	}
	if !strings.Contains(diff, "--- a/a.txt") || !strings.Contains(diff, "+++ b/a.txt") {
		t.Errorf("diff missing file headers: %s", diff)
	}
}

func TestRenderMidLineNoTrailingNewline(t *testing.T) {
	original := []byte(`<application android:icon="x">
</application>
`)
	at := len(`<application`)
	edit := Edit{File: "AndroidManifest.xml", InsertAt: at, Snippet: ` android:name=".App"`}

	diff := Render(edit, original) // must not panic
	if !strings.Contains(diff, `+<application android:name=".App" android:icon="x">`) {
		t.Errorf("diff missing expected merged line: %s", diff)
	}
	if !strings.Contains(diff, `-<application android:icon="x">`) {
		t.Errorf("diff missing removed original line: %s", diff)
	}
}

func TestRenderNewFile(t *testing.T) {
	edit := Edit{File: "New.kt", NewFile: true, Snippet: "class New {}\n"}
	diff := Render(edit, nil)
	if !strings.Contains(diff, "@@ -0,0 +1,1 @@") {
		t.Errorf("diff missing new-file hunk header: %s", diff)
	}
	if !strings.Contains(diff, "+class New {}") {
		t.Errorf("diff missing content line: %s", diff)
	}
}

func TestApplyNewFile(t *testing.T) {
	dir := t.TempDir()
	edit := Edit{File: "sub/New.kt", NewFile: true, Snippet: "class New {}\n"}
	if err := Apply(dir, edit); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "sub/New.kt"))
	if err != nil {
		t.Fatalf("reading written file: %v", err)
	}
	if string(data) != edit.Snippet {
		t.Errorf("written content = %q, want %q", data, edit.Snippet)
	}
}

func TestApplyExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("line1\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edit := Edit{File: "a.txt", InsertAt: len("line1\n"), Snippet: "line2\n"}
	if err := Apply(dir, edit); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "line1\nline2\nline3\n" {
		t.Errorf("content = %q, want %q", data, "line1\nline2\nline3\n")
	}
}

func TestGitCleanNotARepo(t *testing.T) {
	dir := t.TempDir()
	_, err := GitClean(dir)
	if err == nil {
		t.Fatal("GitClean() on a non-repo dir expected an error, got nil")
	}
	// The developer reads this: git's exit status on its own tells them nothing.
	if !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("GitClean() error = %q, want it to say the directory is not a git repository", err)
	}
}

// Xcode rewrites Package.resolved and per-user state on its own; Finder writes
// .DS_Store. A tree whose only changes are those is clean for --apply — after
// `init --apply`, opening the project pins the new package, and refusing the
// next `integrate --apply` for it made the developer commit a file they never
// touched. Any other change still counts.
func TestGitCleanIgnoresToolChurn(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	write("App.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved", "{}")
	write("App.swift", "let a = 1\n")
	run("add", "-A")
	run("commit", "-qm", "base")

	write("App.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved", `{"pins":[]}`)
	write("Other.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved", "{}") // untracked, in a new folder
	write("App.xcodeproj/project.xcworkspace/xcuserdata/me.xcuserdatad/UserInterfaceState.xcuserstate", "x")
	write(".DS_Store", "x")
	if clean, err := GitClean(dir); err != nil || !clean {
		t.Fatalf("GitClean() = %v, %v; want clean: only tool churn changed", clean, err)
	}

	// A folder whose name merely contains ".xcodeproj" is not a project bundle.
	write("Old.xcodeproj.bak/Package.resolved", "{}")
	if clean, err := GitClean(dir); err != nil || clean {
		t.Fatalf("GitClean() = %v, %v; want dirty: Old.xcodeproj.bak is not an Xcode bundle", clean, err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "Old.xcodeproj.bak")); err != nil {
		t.Fatal(err)
	}

	// A SwiftPM package's own lock file is the developer's: a change to it is
	// deliberate and must not be mixed with the CLI's edits.
	write("Package.resolved", `{"pins":[{"identity":"x"}]}`)
	if clean, err := GitClean(dir); err != nil || clean {
		t.Fatalf("GitClean() = %v, %v; want dirty: the package's own Package.resolved changed", clean, err)
	}

	write("App.swift", "let a = 2\n")
	if clean, err := GitClean(dir); err != nil || clean {
		t.Fatalf("GitClean() = %v, %v; want dirty: a source file changed", clean, err)
	}
}

// Each place a multi-part edit touches is its own hunk, and a line that only
// gets neighbours isn't shown as changed.
func TestRenderManyHunks(t *testing.T) {
	src := "import a\n\n1\n2\n3\n4\n5\n6\nf() {\n  body\n}\n"
	got := RenderMany("x.js", []Edit{
		{InsertAt: strings.Index(src, "f() {") + 5, Snippet: "\n  init"},
		{InsertAt: strings.Index(src, "\n"), Snippet: "\nimport b"},
	}, []byte(src))
	want := `--- a/x.js
+++ b/x.js
@@ -1,3 +1,4 @@
 import a
+import b
 
 1
@@ -7,5 +8,6 @@
 5
 6
 f() {
+  init
   body
 }
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
