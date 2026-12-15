//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

func renameWorkspaceDirectory(from *os.Root, name string, to *os.Root, target string) (_ bool, retErr error) {
	number, flags := workspaceExclusiveRenameCall()
	if number == 0 {
		return false, errors.ErrUnsupported
	}
	namePtr, err := syscall.BytePtrFromString(name)
	if err != nil {
		return false, err
	}
	targetPtr, err := syscall.BytePtrFromString(target)
	if err != nil {
		return false, err
	}
	source, err := from.Open(".")
	if err != nil {
		return false, err
	}
	defer func() {
		if err := source.Close(); err != nil {
			retErr = errors.Join(retErr, err)
		}
	}()
	destination, err := to.Open(".")
	if err != nil {
		return false, err
	}
	defer func() {
		if err := destination.Close(); err != nil {
			retErr = errors.Join(retErr, err)
		}
	}()
	_, _, errno := syscall.Syscall6(number, source.Fd(), uintptr(unsafe.Pointer(namePtr)), destination.Fd(), uintptr(unsafe.Pointer(targetPtr)), flags, 0)
	switch errno {
	case 0:
		return true, nil
	case syscall.EEXIST, syscall.ENOTEMPTY:
		return false, errWorkspaceCopyConflict
	case syscall.ENOSYS, syscall.ENOTSUP, syscall.EINVAL:
		return false, errors.ErrUnsupported
	default:
		// 远端文件系统可能在已经提交目录变更后返回错误。
		return true, os.NewSyscallError("exclusive directory rename", errno)
	}
}

func workspaceExclusiveRenameCall() (number, flags uintptr) {
	if runtime.GOOS == "darwin" {
		return 488, 4 // renameatx_np, RENAME_EXCL
	}
	const noReplace = 1 // RENAME_NOREPLACE
	// syscall 包的旧架构缺少 renameat2 常量。编号取自各架构 Linux UAPI。
	switch runtime.GOARCH {
	case "386":
		return 353, noReplace
	case "amd64":
		return 316, noReplace
	case "arm":
		return 382, noReplace
	case "arm64", "loong64", "riscv64":
		return 276, noReplace
	case "mips", "mipsle":
		return 4351, noReplace
	case "mips64", "mips64le":
		return 5311, noReplace
	case "ppc64", "ppc64le":
		return 357, noReplace
	case "s390x":
		return 347, noReplace
	default:
		return 0, 0
	}
}
