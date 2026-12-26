//go:build !windows

package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"
)

// flock is replaced by tests, to act as a file system that can't.
var flock = syscall.Flock

// cantLock reports whether err says locking a folder isn't supported here, as on
// some network and mounted drives. Some of these numbers are equal on Linux.
func cantLock(err error) bool {
	return slices.ContainsFunc([]syscall.Errno{syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.ENOLCK, syscall.EBADF},
		func(no syscall.Errno) bool { return errors.Is(err, no) })
}

// lock holds dir against other writers of a config in it, until the returned
// func is called. It locks the folder itself, so there is no lock file, and
// the system releases it when a process dies.
func lock(dir string) (func(), error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	for {
		err = flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		if cantLock(err) {
			err = fmt.Errorf("%w (%w)", errCantLock, err)
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
