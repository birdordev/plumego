//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"syscall"
)

const snapshotRepositoryLockSupported = true

func trySnapshotRepositoryLock(file *os.File) (bool, error) {
	err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
		return false, nil
	}
	return err == nil, err
}
