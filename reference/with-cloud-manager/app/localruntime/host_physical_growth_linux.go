package localruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

type physicalGrowthReport struct {
	Path       string `json:"pv_name"`
	UUID       string `json:"pv_uuid"`
	GroupUUID  string `json:"vg_uuid"`
	Size       string `json:"pv_size"`
	Extents    string `json:"pv_pe_count"`
	Allocated  string `json:"pv_pe_alloc_count"`
	Start      string `json:"pe_start"`
	DeviceSize string `json:"dev_size"`
	Attributes string `json:"pv_attr"`
	Metadata   string `json:"pv_mda_count"`
	BootArea   string `json:"pv_ba_size"`
}

type physicalGrowthObservation struct {
	capacity, target, deviceBytes int64
	number, artifact, baseline    string
}

func livePhysicalGrowth(ctx context.Context, c managedLogicalGrowth, logical logicalGrowthObservation) (observed physicalGrowthObservation, retErr error) {
	pinned, err := openPhysicalGrowth(c.PhysicalGrowth.Device)
	if err != nil {
		return observed, err
	}
	defer func() { retErr = errors.Join(retErr, pinned.Close()) }()
	return observePhysicalGrowth(ctx, c, pinned, logical)
}

func openPhysicalGrowth(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil || info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return nil, errors.Join(ErrConflict, err)
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	pinned, err := file.Stat()
	if err != nil || !os.SameFile(info, pinned) {
		return nil, errors.Join(ErrConflict, err, file.Close())
	}
	return file, nil
}

func observePhysicalGrowth(ctx context.Context, c managedLogicalGrowth, device *os.File,
	logical logicalGrowthObservation) (physicalGrowthObservation, error) {
	var result physicalGrowthObservation
	const fields = "pv_name,pv_uuid,vg_uuid,pv_size,pv_pe_count,pv_pe_alloc_count,pe_start,dev_size,pv_attr,pv_mda_count,pv_ba_size"
	rows, err := readLVMReport[physicalGrowthReport](ctx, c, "pvs", "pv", fields, c.PhysicalGrowth.Device)
	if err != nil || len(rows) != 1 {
		return result, errors.Join(ErrConflict, err)
	}
	row := rows[0]
	pinned, err := device.Stat()
	if err != nil {
		return result, err
	}
	stat := pinned.Sys().(*syscall.Stat_t)
	number := linuxDeviceNumber(uint64(stat.Rdev))
	reported, err := physicalLVMNumber(row.Path)
	if err != nil || number != reported || row.UUID != c.PhysicalGrowth.UUID || row.GroupUUID != c.GroupUUID {
		return result, errors.Join(ErrConflict, err)
	}
	actual, err := device.Seek(0, io.SeekEnd)
	if err != nil {
		return result, err
	}
	capacity, target, err := physicalGrowthGeometry(row, actual, logical.extent)
	if err != nil {
		return result, err
	}
	artifact := digest(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d\x00%d\x00%s\x00%s", logical.artifact,
		number, row.UUID, stat.Dev, stat.Ino, row.Start, row.Allocated))
	baseline := digest(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%d", artifact, logical.baseline, actual, capacity))
	return physicalGrowthObservation{capacity: capacity, target: target, deviceBytes: actual,
		number: number, artifact: artifact, baseline: baseline}, nil
}

func physicalGrowthGeometry(row physicalGrowthReport, actual, extent int64) (int64, int64, error) {
	start, startErr := strconv.ParseInt(row.Start, 10, 64)
	extents, countErr := strconv.ParseInt(row.Extents, 10, 64)
	allocated, allocatedErr := strconv.ParseInt(row.Allocated, 10, 64)
	size, sizeErr := strconv.ParseInt(row.Size, 10, 64)
	reported, deviceErr := strconv.ParseInt(row.DeviceSize, 10, 64)
	if startErr != nil || countErr != nil || allocatedErr != nil || sizeErr != nil || deviceErr != nil ||
		!hostValues(actual) || start < 512 || actual <= start || actual%512 != 0 || reported != actual ||
		extent < 1024 || extents < 1 || extents > (actual-start)/extent || allocated < 0 || allocated > extents ||
		size != extents*extent || row.Attributes != "a--" || row.Metadata != "1" || row.BootArea != "0" {
		return 0, 0, errors.Join(ErrConflict, startErr, countErr, allocatedErr, sizeErr, deviceErr)
	}
	return size, (actual - start) / extent * extent, nil
}

func runPhysicalVolumeGrowth(ctx context.Context, profile managedHostMount, lv *os.File, mount hostMountInspection,
	lvNumber, lvArtifact string, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	c := profile.LogicalGrowth
	request, valid := parseMountGrowth(plan.Manifest)
	if c == nil || c.PhysicalGrowth == nil || !valid || profile.ReadOnly {
		return "", false, operationError("host_lvm_pv_profile", ErrConflict)
	}
	pv, err := openPhysicalGrowth(c.PhysicalGrowth.Device)
	if err != nil {
		return "", false, operationError("host_lvm_pv_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_lvm_pv_close", pv.Close())) }()
	if execute {
		if err := lockGrowthDisk(ctx, pv, syscall.LOCK_EX); err != nil {
			return "", false, operationError("host_lvm_pv_lock", err)
		}
	}
	inspect := func() (physicalGrowthObservation, error) {
		current, err := inspectMountTarget(profile, lvNumber)
		if err != nil || current.fingerprint() != mount.fingerprint() {
			return physicalGrowthObservation{}, errors.Join(ErrConflict, err)
		}
		logical, err := observeLogicalGrowth(ctx, profile, lv, current, lvNumber, lvArtifact)
		if err != nil {
			return physicalGrowthObservation{}, err
		}
		return observePhysicalGrowth(ctx, *c, pv, logical)
	}
	matches := func(o physicalGrowthObservation) bool {
		return o.artifact == plan.ArtifactSHA256 && o.number == plan.Source && o.target == request.TargetBytes
	}
	before, err := inspect()
	if err != nil || !matches(before) {
		return "", false, operationError("host_lvm_pv_precondition", errors.Join(ErrConflict, err))
	}
	if !execute {
		if before.capacity == request.TargetBytes {
			return physicalVolumeGrown, false, nil
		}
		return "", false, nil
	}
	if before.capacity != request.BeforeBytes || before.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_lvm_pv_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_lvm_pv_authorization", err)
	}
	latest, err := inspect()
	if err != nil || latest != before || ctx.Err() != nil {
		return "", false, operationError("host_lvm_pv_precondition", errors.Join(ErrConflict, err, ctx.Err()))
	}
	command := exec.Command(c.lvmExecutable(), c.arguments("pvresize", "--config", "backup { backup=1 archive=1 }",
		"--setphysicalvolumesize", fmt.Sprintf("%db", before.deviceBytes), c.PhysicalGrowth.Device)...)
	command.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	if err := command.Start(); err != nil {
		return "", false, operationError("host_lvm_pv_write", err)
	}
	if err := command.Wait(); err != nil {
		return "", true, operationError("host_lvm_pv_write", err)
	}
	actual, err := inspect()
	if err != nil || !matches(actual) || actual.capacity != request.TargetBytes {
		return "", true, operationError("host_lvm_pv_readback", errors.Join(ErrConflict, err))
	}
	return physicalVolumeGrown, true, nil
}
