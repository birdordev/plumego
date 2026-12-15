package localruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

type partitionGrowthObservation struct {
	backupAtEnd                                            bool
	number, capacity, target, sector, start, tableCapacity int64
	source, partSource, artifact, baseline                 string
}

func publishPartitionGrowthPlan(ctx context.Context, profile managedHostMount, current *HostMount, live OperationPlan) {
	online := profile.PartitionGrowth.Online
	if online && !mountGrowthSupported() {
		return
	}
	disk, stat, err := openGrowthDisk(ctx, profile.PartitionGrowth.Disk, false)
	if err != nil {
		return
	}
	observed, readErr := observePartitionGrowth(ctx, profile, disk, stat, !online, partitionKernelTransition{})
	if errors.Join(readErr, disk.Close()) != nil || observed.partSource != live.Source {
		return
	}
	if observed.capacity >= observed.target {
		current.Growth = "full"
		return
	}
	plan := live
	plan.Action, plan.Source = growPartition, observed.source
	if online {
		plan.Action = growPartitionOnline
	}
	plan.ArtifactSHA256, plan.BaselineSHA256 = observed.artifact, observed.baseline
	plan.Manifest = (mountGrowth{BeforeBytes: observed.capacity, TargetBytes: observed.target}).manifest()
	plan.SHA256 = plan.mountFingerprint()
	if plan.valid() {
		current.Growth, current.GrowthPlan = "ready", &plan
	}
}

func observePartitionGrowth(ctx context.Context, profile managedHostMount, disk *os.File, stat *syscall.Stat_t, requireIdle bool, transition partitionKernelTransition) (partitionGrowthObservation, error) {
	var result partitionGrowthObservation
	diskBytes, err := disk.Seek(0, io.SeekEnd)
	if err != nil || diskBytes <= 0 || !hostValues(diskBytes) {
		return result, errors.Join(ErrConflict, err)
	}
	table, err := readGrowthGPT(ctx, disk)
	if err != nil {
		return result, err
	}
	if err := table.validate(profile.PartitionGrowth.TableUUID, diskBytes); err != nil {
		return result, err
	}
	footer, backupAtEnd, err := readGPTFooter(disk, table, diskBytes)
	if err != nil {
		return result, err
	}
	device, source, _, err := openMountDevice(profile)
	if err != nil {
		return result, err
	}
	capacity, seekErr := device.Seek(0, io.SeekEnd)
	if err := errors.Join(seekErr, device.Close()); err != nil {
		return result, err
	}
	diskNumber := linuxDeviceNumber(uint64(stat.Rdev))
	onlineSource := ""
	if profile.PartitionGrowth.Online {
		onlineSource = source
	}
	kernel, err := readGrowthPartitions(table, diskNumber, onlineSource, requireIdle, transition)
	if err != nil {
		return result, err
	}
	var part growthGPTPart
	for _, candidate := range table.Partitions {
		if kernel[candidate.number()].number == source {
			part = candidate
			break
		}
	}
	const linuxData = "0FC63DAF-8483-4772-8E79-3D69D8477DE4"
	partitionNumber := part.number()
	if partitionNumber == 0 || kernel[partitionNumber].readOnly != "0" || !strings.EqualFold(part.Type, linuxData) ||
		capacity != part.Size*table.SectorSize &&
			(transition.number != partitionNumber || transition.beforeBytes != capacity) {
		return result, ErrConflict
	}
	mount, err := inspectMountTarget(profile, source)
	if err != nil || !profile.PartitionGrowth.Online && mount.binding.id != "" {
		return result, errors.Join(ErrConflict, err)
	}
	tableSHA, err := table.fingerprint(partitionNumber)
	if err != nil {
		return result, err
	}
	artifact := digest(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%s\x00%d\x00%d", profile.UUID, profile.path, tableSHA,
		diskNumber, stat.Dev, stat.Ino))
	baseline := digest(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%d", artifact, mount.fingerprint(), diskBytes, footer))
	target := table.targetEnd(part, diskBytes, footer) - part.Start*table.SectorSize
	return partitionGrowthObservation{backupAtEnd: backupAtEnd, number: partitionNumber, source: diskNumber, partSource: source, capacity: capacity,
		target: target, sector: table.SectorSize, start: part.Start * table.SectorSize, tableCapacity: part.Size * table.SectorSize, artifact: artifact, baseline: baseline}, nil
}

func runPartitionGrowth(ctx context.Context, profile managedHostMount, plan OperationPlan,
	execute bool, gate operationGate) (state string, sent bool, retErr error) {
	growth, valid := parseMountGrowth(plan.Manifest)
	online := plan.Action == growPartitionOnline
	if profile.PartitionGrowth == nil || profile.PartitionGrowth.Online != online || online && !mountGrowthSupported() ||
		profile.ReadOnly || !valid {
		return "", false, operationError("host_partition_profile", ErrConflict)
	}
	disk, stat, err := openGrowthDisk(ctx, profile.PartitionGrowth.Disk, execute)
	if err != nil {
		return "", false, operationError("host_partition_disk", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_partition_disk_close", disk.Close())) }()
	matches := func(observed partitionGrowthObservation) bool {
		return observed.artifact == plan.ArtifactSHA256 && observed.source == plan.Source &&
			observed.baseline == plan.BaselineSHA256 && observed.target == growth.TargetBytes
	}
	before, err := observePartitionGrowth(ctx, profile, disk, stat, execute && !online, partitionKernelTransition{})
	if err != nil || !matches(before) {
		return "", false, operationError("host_partition_precondition", errors.Join(ErrConflict, err))
	}
	if !execute {
		if before.backupAtEnd && before.capacity == growth.TargetBytes {
			return partitionGrown, false, nil
		}
		return "", false, nil
	}
	if before.capacity != growth.BeforeBytes || growth.TargetBytes%before.sector != 0 {
		return "", false, operationError("host_partition_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_partition_authorization", err)
	}
	latest, err := observePartitionGrowth(ctx, profile, disk, stat, !online, partitionKernelTransition{})
	if err != nil || latest != before {
		return "", false, operationError("host_partition_precondition", errors.Join(ErrConflict, err))
	}
	sent, err = writeGrowthGPT(ctx, disk, before.number, growth.TargetBytes/before.sector, online)
	if err != nil {
		return "", sent, operationError("host_partition_write", err)
	}
	if online {
		if err := verifyAndRefreshPartition(ctx, profile, disk, stat, before, matches); err != nil {
			return "", true, operationError("host_partition_kernel_refresh", err)
		}
	}
	actual, err := observePartitionGrowth(ctx, profile, disk, stat, false, partitionKernelTransition{})
	if err != nil || !matches(actual) || !actual.backupAtEnd || actual.capacity != growth.TargetBytes {
		return "", true, operationError("host_partition_readback", errors.Join(ErrConflict, err))
	}
	return partitionGrown, true, nil
}
