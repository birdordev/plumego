package localruntime

import "syscall"

func hostFilesystemProbe(path string) *HostFilesystem {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return nil
	}
	blockSize := int64(stat.Frsize)
	if blockSize == 0 {
		blockSize = int64(stat.Bsize)
	}
	if blockSize <= 0 || stat.Bfree > stat.Blocks || stat.Bavail > stat.Bfree || stat.Ffree > stat.Files ||
		stat.Blocks > maxHostValue/uint64(blockSize) || stat.Files > maxHostValue {
		return nil
	}
	return &HostFilesystem{UsedBytes: int64(stat.Blocks-stat.Bfree) * blockSize, AvailableBytes: int64(stat.Bavail) * blockSize,
		TotalBytes: int64(stat.Blocks) * blockSize, UsedInodes: int64(stat.Files - stat.Ffree), TotalInodes: int64(stat.Files)}
}
