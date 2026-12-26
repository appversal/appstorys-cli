//go:build !windows

package config

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// failLock makes locking fail with err, and returns what is warned.
func failLock(t *testing.T, err error) *bytes.Buffer {
	t.Helper()
	var warned bytes.Buffer
	was, out := flock, warnOut
	flock, warnOut = func(int, int) error { return err }, &warned
	t.Cleanup(func() { flock, warnOut = was, out })
	return &warned
}

// A file system that can't lock a folder mustn't stop the write.
func TestWriteWithoutLock(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.ENOLCK, syscall.EBADF} {
		path := writeSpec(t, "version: 1\n")
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		// Another writer's temporary: with no lock, it may be in use.
		if err := os.WriteFile(path+TempSuffix, []byte("theirs"), 0o644); err != nil {
			t.Fatal(err)
		}
		warned := failLock(t, errno)
		if err := UpdateSweep(path, add("ours")); err != nil {
			t.Fatalf("%v: %v", errno, err)
		}
		if got := dismissedIDs(t, path); !slices.Equal(got, []string{"ours"}) {
			t.Errorf("%v: dismissed = %v", errno, got)
		}
		if w := warned.String(); strings.Count(w, "\n") != 1 || !strings.Contains(w, "lock") {
			t.Errorf("%v: warned %q", errno, w)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
			t.Errorf("%v: mode = %v, %v", errno, info.Mode(), err)
		}
		if names, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*tmp*")); len(names) != 1 || readSpec(t, path+TempSuffix) != "theirs" {
			t.Errorf("%v: left %v", errno, names)
		}
	}
}

func TestWriteNewFileWithoutLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".appstorys-cli.yaml")
	failLock(t, syscall.ENOTSUP)
	if err := UpdateSweep(path, add("ours")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}
}

func TestOtherLockErrorsFail(t *testing.T) {
	path := writeSpec(t, "version: 1\n")
	failLock(t, syscall.EIO)
	err := UpdateSweep(path, add("ours"))
	if err == nil || !strings.Contains(err.Error(), "locking the folder") || readSpec(t, path) != "version: 1\n" {
		t.Errorf("err = %v, file =\n%s", err, readSpec(t, path))
	}
}

// A writer killed between writing and renaming leaves its temporary, which the
// next to hold the lock removes, whether or not it has anything to write.
func TestLockRemovesAStaleTemporary(t *testing.T) {
	path := writeSpec(t, "version: 1\n")
	if err := os.WriteFile(path+TempSuffix, []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteSweep(path, SweepConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + TempSuffix); !os.IsNotExist(err) {
		t.Errorf("still there: %v", err)
	}
}
