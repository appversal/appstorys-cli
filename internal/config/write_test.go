package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func writeSpec(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".appstorys-cli.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readSpec(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func dismissedIDs(t *testing.T, path string) []string {
	t.Helper()
	cfg, err := Load(LoadOptions{ExplicitPath: path})
	if err != nil {
		t.Fatalf("%v:\n%s", err, readSpec(t, path))
	}
	var out []string
	for _, d := range cfg.Sweep.Dismissed {
		out = append(out, d.ID)
	}
	return out
}

func add(id string) func(*SweepConfig) error {
	return func(s *SweepConfig) error {
		s.Dismissed = append(s.Dismissed, DismissedLead{ID: id, Reason: "r"})
		return nil
	}
}

// The change is made to the file as it is at write time, not as it was loaded.
func TestUpdateSweepSeesTheFile(t *testing.T) {
	path := writeSpec(t, "version: 1\n")
	if _, err := Load(LoadOptions{ExplicitPath: path}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("version: 1\nsweep:\n  dismissed:\n    - {id: theirs, reason: r}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpdateSweep(path, add("ours")); err != nil {
		t.Fatal(err)
	}
	if got := dismissedIDs(t, path); !slices.Equal(got, []string{"theirs", "ours"}) {
		t.Errorf("dismissed = %v", got)
	}

	// A refused change writes nothing and comes back as it was.
	was, no := readSpec(t, path), errors.New("no")
	if err := UpdateSweep(path, func(s *SweepConfig) error { s.Dismissed = nil; return no }); err != no || readSpec(t, path) != was {
		t.Errorf("err = %v, file =\n%s", err, readSpec(t, path))
	}
}

func TestUpdateSweepConcurrent(t *testing.T) {
	path := writeSpec(t, "version: 1\n")
	link := filepath.Join(t.TempDir(), "link.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			// Both names of one file share the lock.
			if err := UpdateSweep([]string{path, link}[i%2], add(fmt.Sprint("id", i))); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Go(func() {
		if err := WriteLink(path, LinkConfig{AppID: "a1"}); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	if got := dismissedIDs(t, path); len(got) != 40 {
		t.Errorf("%d of 40 kept:\n%s", len(got), readSpec(t, path))
	}
	if !strings.Contains(readSpec(t, path), "app_id: a1") {
		t.Errorf("link was lost:\n%s", readSpec(t, path))
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("left in the folder: %v", entries)
	}
}

func TestWriteKeepsModeAndSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix modes")
	}
	path := writeSpec(t, "version: 1\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := UpdateSweep(link, add("a")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is no longer a link: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Replaced whole, so that no reader sees half a file.
	if os.SameFile(old, info) || info.Mode().Perm() != 0o600 || len(dismissedIDs(t, path)) != 1 {
		t.Errorf("replaced %v, mode %v, file:\n%s", !os.SameFile(old, info), info.Mode(), readSpec(t, path))
	}

	// A link to a file that isn't there yet is written through.
	target, dangling := filepath.Join(t.TempDir(), "new.yaml"), filepath.Join(t.TempDir(), "dangling.yaml")
	if err := os.Symlink(target, dangling); err != nil {
		t.Fatal(err)
	}
	if err := UpdateSweep(dangling, add("a")); err != nil {
		t.Fatal(err)
	}
	if len(dismissedIDs(t, target)) != 1 {
		t.Error("the target wasn't written")
	}
}

func TestWriteInAReadOnlyFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix permissions")
	}
	path := writeSpec(t, "version: 1\n")
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if err := UpdateSweep(path, add("a")); err != nil {
		t.Fatal(err)
	}
	if len(dismissedIDs(t, path)) != 1 {
		t.Error("not written")
	}

	// A read-only file is still refused, wherever it is.
	_ = os.Chmod(dir, 0o755)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := UpdateSweep(path, add("b")); err == nil {
		t.Error("wrote a read-only file")
	}
}

// Comments after a section belong to what follows, however they're indented.
func TestWriteSweepKeepsCommentsAfter(t *testing.T) {
	const tail = "  # about rules\n\n    # more of it\nrules:\n  dynamic-name: off\n"
	section := "sweep:\n  dismissed:\n    - {id: a, reason: r}\n"
	path := writeSpec(t, "version: 1\n"+section+tail)
	if err := UpdateSweep(path, add("b")); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, path); !strings.HasSuffix(got, "reason: r\n"+tail) {
		t.Errorf("replacing left:\n%s", got)
	}
	if err := WriteSweep(path, SweepConfig{}); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, path); got != "version: 1\n"+tail {
		t.Errorf("removing left:\n%q", got)
	}

	// Lines of a multi-line value may look like comments, and aren't.
	for _, value := range []string{"|-\n        two\n        # lines\n", "\"two\n        # lines\"\n", "|+\n        two\n\n"} {
		path := writeSpec(t, "version: 1\nsweep:\n  dismissed:\n    - id: a\n      reason: "+value+tail)
		if err := WriteSweep(path, SweepConfig{}); err != nil {
			t.Fatal(err)
		}
		if got := readSpec(t, path); got != "version: 1\n"+tail {
			t.Errorf("%q: removing left:\n%q", value, got)
		}
	}
}

func TestWriteSweepRefusalSaysWhatToChange(t *testing.T) {
	const block, dots = `write the top level as "key: value" lines, starting in the first column`, `remove the "..." line at the end`
	for orig, says := range map[string]string{
		"{version: 1}\n":              block,
		"  version: 1\n":              block,
		"- a\n":                       block,
		"version: 1\n...\n":           dots,
		"version: 1\r\n... # end\r\n": dots,
	} {
		path := writeSpec(t, orig)
		for _, err := range []error{UpdateSweep(path, add("a")), CheckEditable(path, "sweep")} {
			if err == nil || !strings.Contains(err.Error(), says) || !strings.Contains(err.Error(), "run the command again") {
				t.Errorf("%q: err = %v, want %q", orig, err, says)
			}
		}
		if got := readSpec(t, path); got != orig {
			t.Errorf("%q: changed to %q", orig, got)
		}
	}
	// A section that is there can be changed before a "..." line.
	path := writeSpec(t, "version: 1\nsweep:\n  dismissed:\n    - {id: a, reason: r}\n...\n")
	if err := UpdateSweep(path, add("b")); err != nil {
		t.Error(err)
	}
}
