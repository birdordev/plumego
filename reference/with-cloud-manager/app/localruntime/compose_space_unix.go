//go:build linux || darwin

package localruntime

import (
	"errors"
	"math"
	"syscall"
)

func availableBytes(path string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	if stat.Bsize <= 0 || stat.Bavail > math.MaxUint64/uint64(stat.Bsize) {
		return 0, errors.New("invalid filesystem capacity")
	}
	return stat.Bavail * uint64(stat.Bsize), nil
}
