//go:build linux || darwin

package localruntime

import (
	"os"
	"syscall"
)

// 锁由内核在进程退出时释放，避免并发启动误回收在用环境。
func lockKiriJournal(path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errJournal
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = f.Close()
		return nil, errJournal
	}
	return f, nil
}
