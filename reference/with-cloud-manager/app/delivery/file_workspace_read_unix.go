//go:build linux || darwin

package delivery

import (
	"os"
	"syscall"
)

func openWorkspaceReadOnly(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
