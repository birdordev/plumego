//go:build !linux && !darwin

package delivery

import "os"

const snapshotRepositoryLockSupported = false

func trySnapshotRepositoryLock(*os.File) (bool, error) {
	return false, errSnapshotRepositoryLock
}
