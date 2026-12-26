package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A symlinked root must read as the folder it points to: walking the link
// itself finds no files, and unchecked code looks clean.
func TestSymlinkedRoot(t *testing.T) {
	dir := sweepApp(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"sweep", "status"} {
		want, _, wantErr := run(t, "--root", dir, "--no-color", command)
		got, _, err := run(t, "--root", link, "--no-color", command)
		got = strings.ReplaceAll(got, real, dir) // hints name the folder itself
		if got != want || (err == nil) != (wantErr == nil) {
			t.Errorf("%s through the link (%v):\n%s\nwant (%v):\n%s", command, err, got, wantErr, want)
		}
	}
}

func TestBrokenSymlinkedRoot(t *testing.T) {
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), link); err != nil {
		t.Skip(err)
	}
	_, _, err := run(t, "--root", link, "sweep")
	if err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Errorf("err = %v", err)
	}
}
