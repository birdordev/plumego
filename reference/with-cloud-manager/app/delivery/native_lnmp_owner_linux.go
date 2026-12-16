//go:build linux

package delivery

import (
	"fmt"
	"os"
	"syscall"
)

func lnmpRootOwned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}

func lnmpDirectoryIdentity(info os.FileInfo, uid int) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm()&0022 != 0 || int(stat.Uid) != uid {
		return ""
	}
	return sum([]byte(fmt.Sprintf("native-lnmp-directory-v1\x00%d\x00%d", stat.Dev, stat.Ino)))
}
