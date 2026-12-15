package localruntime

import (
	"context"
	"errors"
	"os"
	"syscall"
	"unsafe"
)

func refreshPartitionKernel(ctx context.Context, disk *os.File, number, start, capacity int64) (bool, error) {
	if !mountGrowthSupported() || number <= 0 || number > maxGrowthPartitions || start <= 0 || capacity <= 0 {
		return false, ErrConflict
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// Linux UAPI BLKPG and BLKPG_RESIZE_PARTITION on the native amd64/arm64 ABI.
	const request, resize = 0x1269, 3
	partition := struct {
		start, length int64
		number        int32
		names         [128]byte
	}{start: start, length: capacity, number: int32(number)}
	args := struct {
		op, flags, length int32
		data              unsafe.Pointer
	}{op: resize, length: int32(unsafe.Sizeof(partition)), data: unsafe.Pointer(&partition)}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, disk.Fd(), request, uintptr(unsafe.Pointer(&args)))
	if errno != 0 {
		return true, errno
	}
	return true, nil
}

func verifyAndRefreshPartition(ctx context.Context, profile managedHostMount, disk *os.File, stat *syscall.Stat_t,
	before partitionGrowthObservation, matches func(partitionGrowthObservation) bool) error {
	if err := disk.Sync(); err != nil {
		return err
	}
	persisted, err := observePartitionGrowth(ctx, profile, disk, stat, false, partitionKernelTransition{
		number: before.number, beforeBytes: before.capacity, discover: true,
	})
	if err != nil || !matches(persisted) || persisted.persisted == "" || persisted.tableCapacity != before.target ||
		persisted.partSource != before.partSource || persisted.capacity != before.capacity && persisted.capacity != before.target {
		return errors.Join(ErrConflict, err)
	}
	if persisted.capacity == before.target {
		return nil
	}
	_, err = refreshPartitionKernel(ctx, disk, persisted.number, persisted.start, persisted.target)
	return err
}
