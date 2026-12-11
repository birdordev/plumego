//go:build linux

package delivery

import (
	"os"
	"syscall"
)

func lnmpRootOwned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}
