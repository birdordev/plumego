package delivery

import (
	"errors"
	"os"
	"path/filepath"
)

// ObserveProtectionStatus checks whether an unfinished attempt still holds its execution lock.
func ObserveProtectionStatus(path string) (_ ProtectionStatus, _ bool, retErr error) {
	report, err := ReadProtectionStatus(path)
	if err != nil || report.Current.State != protectionRunning {
		return report, false, err
	}
	parent := filepath.Dir(path)
	if err := privateDirectory(parent); err != nil {
		return report, false, err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return report, false, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := protectionLockName(filepath.Base(path))
	lock, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return report, false, errors.Join(errProtectionStatus, err)
	}
	defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return report, false, errors.Join(errProtectionStatus, err)
	}
	acquired, err := tryDeliveryFileLock(lock)
	if err != nil || !acquired {
		return report, false, err
	}
	current, err := root.Lstat(name)
	if err != nil || !os.SameFile(info, current) {
		return report, false, errors.Join(errProtectionStatus, err)
	}
	// The writer may have finished between the first read and lock acquisition.
	report, err = ReadProtectionStatus(path)
	return report, err == nil && report.Current.State == protectionRunning, err
}

func protectionLockName(statusFile string) string {
	return "." + statusFile + ".lock"
}
