//go:build !linux && !darwin

package delivery

import (
	"errors"
	"os"
)

const snapshotRepositoryLockSupported = false

func tryDeliveryFileLock(*os.File) (bool, error) {
	return false, errors.ErrUnsupported
}
