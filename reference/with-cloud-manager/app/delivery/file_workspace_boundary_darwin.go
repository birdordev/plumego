package delivery

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
)

func detectWorkspaceMount(file *os.File) (workspaceBoundary, error) {
	var status syscall.Statfs_t
	err := syscall.Fstatfs(int(file.Fd()), &status)
	runtime.KeepAlive(file)
	if err != nil {
		return "", err
	}
	return workspaceBoundary(fmt.Sprintf("%d:%d", status.Fsid.Val[0], status.Fsid.Val[1])), nil
}
