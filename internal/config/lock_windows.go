package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

const lockfileExclusive = 2

// lock holds dir against other writers of a config in it, until the returned
// func is called. Windows can't lock a folder, so the lock is on a file in the
// temp folder, out of the repo. The system releases it when a process dies, so
// the file left behind blocks nobody.
func lock(dir string) (func(), error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(strings.ToLower(abs))) // paths differ only in case
	f, err := os.OpenFile(filepath.Join(os.TempDir(), "appstorys-cli-"+hex.EncodeToString(sum[:8])+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var at syscall.Overlapped
	if ok, _, err := lockFileEx.Call(f.Fd(), lockfileExclusive, 0, 1, 0, uintptr(unsafe.Pointer(&at))); ok == 0 {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
