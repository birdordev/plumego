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
	interrupted := false
	err = checkProtectionWriter(path, func() error {
		current, readErr := ReadProtectionStatus(path)
		report = current
		interrupted = readErr == nil && report.Current.State == protectionRunning
		return readErr
	})
	return report, interrupted, err
}

// 仅在持有原写锁时复查未完成回执，避免把刚写完的任务误判为中断。
func checkProtectionWriter(path string, recheck func() error) (retErr error) {
	parent := filepath.Dir(path)
	if err := privateDirectory(parent); err != nil {
		return err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := protectionLockName(filepath.Base(path))
	lock, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return errors.Join(errProtectionStatus, err)
	}
	defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.Join(errProtectionStatus, err)
	}
	acquired, err := tryDeliveryFileLock(lock)
	if err != nil || !acquired {
		return err
	}
	current, err := root.Lstat(name)
	if err != nil || !os.SameFile(info, current) {
		return errors.Join(errProtectionStatus, err)
	}
	return recheck()
}

func protectionLockName(statusFile string) string {
	return "." + statusFile + ".lock"
}
