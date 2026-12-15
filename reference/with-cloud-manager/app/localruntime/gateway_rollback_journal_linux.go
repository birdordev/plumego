package localruntime

import (
	"os"
	"path/filepath"
	"syscall"
)

func protectedGatewayJournal(root *os.Root) bool {
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() || !gatewayJournalRootOwned(info) || info.Mode().Perm()&0077 != 0 {
		return false
	}
	path := root.Name()
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		return false
	}
	for {
		path = filepath.Dir(path)
		parent, err := os.Lstat(path)
		if err != nil || !parent.IsDir() || !gatewayJournalRootOwned(parent) || parent.Mode().Perm()&0022 != 0 {
			return false
		}
		if path == "/" {
			return true
		}
	}
}

func gatewayJournalRootOwned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}
