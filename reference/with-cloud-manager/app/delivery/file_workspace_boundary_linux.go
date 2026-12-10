package delivery

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func workspaceRangeStat(info os.FileInfo) (string, string) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", ""
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino), fmt.Sprintf("%d:%d", stat.Ctim.Sec, stat.Ctim.Nsec)
}

func detectWorkspaceMount(file *os.File) (workspaceBoundary, error) {
	raw, err := os.ReadFile("/proc/self/fdinfo/" + strconv.FormatUint(uint64(file.Fd()), 10))
	runtime.KeepAlive(file)
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if value, found := strings.CutPrefix(line, "mnt_id:"); found {
			id := strings.TrimSpace(value)
			if number, err := strconv.ParseUint(id, 10, 64); err == nil && number != 0 {
				return workspaceBoundary(id), nil
			}
			break
		}
	}
	return "", errSiteFiles
}
