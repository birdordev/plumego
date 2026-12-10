package delivery

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
)

func workspaceRangeStat(info os.FileInfo) (string, string) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", ""
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino), fmt.Sprintf("%d:%d", stat.Ctimespec.Sec, stat.Ctimespec.Nsec)
}

func detectWorkspaceMount(file *os.File) (workspaceBoundary, error) {
	var status syscall.Statfs_t
	err := syscall.Fstatfs(int(file.Fd()), &status)
	runtime.KeepAlive(file)
	if err != nil {
		return "", err
	}
	return workspaceBoundary(fmt.Sprintf("%d:%d", status.Fsid.Val[0], status.Fsid.Val[1])), nil
}
