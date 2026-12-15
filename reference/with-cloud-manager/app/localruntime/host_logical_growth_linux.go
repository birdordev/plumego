package localruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

type logicalGrowthObservation struct {
	capacity, extent, free int64
	artifact, baseline     string
}

func publishLogicalGrowthPlan(ctx context.Context, profile managedHostMount, current *HostMount, live OperationPlan) {
	device, number, artifact, err := openMountDevice(profile)
	if err != nil {
		return
	}
	mount, err := inspectMountTarget(profile, number)
	var observed logicalGrowthObservation
	if err == nil && live.Source == number && live.ArtifactSHA256 == artifact && live.BaselineSHA256 == mount.fingerprint() {
		observed, err = observeLogicalGrowth(ctx, profile, device, mount, number, artifact)
	} else {
		err = errors.Join(ErrConflict, err)
	}
	var physical physicalGrowthObservation
	if err == nil && profile.LogicalGrowth.PhysicalGrowth != nil {
		physical, err = livePhysicalGrowth(ctx, *profile.LogicalGrowth, observed)
	}
	if errors.Join(err, device.Close()) != nil {
		current.Growth = "unavailable"
		return
	}
	if physical.capacity < physical.target {
		plan := live
		plan.Action, plan.Source = growPhysicalVolume, physical.number
		plan.ArtifactSHA256, plan.BaselineSHA256 = physical.artifact, physical.baseline
		plan.Manifest = (mountGrowth{BeforeBytes: physical.capacity, TargetBytes: physical.target}).manifest()
		plan.SHA256 = plan.mountFingerprint()
		if plan.valid() {
			current.Growth, current.GrowthPlan = "ready", &plan
		}
		return
	}
	desired := profile.LogicalGrowth.TargetBytes
	if observed.capacity >= desired {
		current.Growth = "full"
		return
	}
	if desired%observed.extent != 0 || (desired-observed.capacity)/observed.extent > observed.free {
		return
	}
	plan := live
	plan.Action, plan.ArtifactSHA256, plan.BaselineSHA256 = growLogicalVolume, observed.artifact, observed.baseline
	plan.Manifest = (mountGrowth{BeforeBytes: observed.capacity, TargetBytes: desired}).manifest()
	plan.SHA256 = plan.mountFingerprint()
	if plan.valid() {
		current.Growth, current.GrowthPlan = "ready", &plan
	}
}

func observeLogicalGrowth(ctx context.Context, profile managedHostMount, device *os.File, mount hostMountInspection,
	number, deviceArtifact string) (logicalGrowthObservation, error) {
	c := profile.LogicalGrowth
	if c == nil || mount.binding.id == "" || mount.binding.readOnly {
		return logicalGrowthObservation{}, ErrConflict
	}
	root, err := os.OpenRoot("/sys/dev/block/" + number)
	if err != nil {
		return logicalGrowthObservation{}, err
	}
	uuid := blockAttribute(root, "dm/uuid")
	if err := root.Close(); err != nil {
		return logicalGrowthObservation{}, err
	}
	if uuid != "LVM-"+strings.ReplaceAll(c.GroupUUID+c.VolumeUUID, "-", "") {
		return logicalGrowthObservation{}, ErrConflict
	}
	row, size, extent, free, err := readLVGeometry(ctx, *c, number)
	if err != nil {
		return logicalGrowthObservation{}, err
	}
	sizeOnDevice, err := device.Seek(0, io.SeekEnd)
	if err != nil || sizeOnDevice != size {
		return logicalGrowthObservation{}, errors.Join(ErrConflict, err)
	}
	physical, err := physicalLVMIdentity(ctx, *c, row.PVCount)
	if err != nil {
		return logicalGrowthObservation{}, err
	}
	artifact := digest(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%s\x00%d",
		deviceArtifact, uuid, physical, mount.fingerprint(), extent))
	baseline := digest(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%d", artifact, row.Sequence, size, free))
	return logicalGrowthObservation{capacity: size, extent: extent, free: free, artifact: artifact, baseline: baseline}, nil
}

func runLogicalGrowth(ctx context.Context, profile managedHostMount, device *os.File, mount hostMountInspection,
	plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	request, valid := parseMountGrowth(plan.Manifest)
	if !valid || profile.LogicalGrowth == nil || profile.LogicalGrowth.TargetBytes != request.TargetBytes || profile.ReadOnly {
		return "", false, operationError("host_lvm_profile", ErrConflict)
	}
	pinned, err := openGrowthMount(profile.path, mount)
	if err != nil {
		return "", false, operationError("host_lvm_mount", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_lvm_mount_close", pinned.Close())) }()
	if execute {
		if err := lockGrowthDisk(ctx, device, syscall.LOCK_EX); err != nil {
			return "", false, operationError("host_lvm_lock", err)
		}
	}
	info, err := device.Stat()
	if err != nil {
		return "", false, operationError("host_lvm_device", err)
	}
	number, artifact, err := mountDeviceIdentity(device, info, profile)
	if err != nil || number != plan.Source {
		return "", false, operationError("host_lvm_device", errors.Join(ErrConflict, err))
	}
	before, err := observeLogicalGrowth(ctx, profile, device, mount, number, artifact)
	if err != nil || before.artifact != plan.ArtifactSHA256 {
		return "", false, operationError("host_lvm_precondition", errors.Join(ErrConflict, err))
	}
	if !execute {
		if before.capacity == request.TargetBytes {
			return logicalVolumeGrown, false, nil
		}
		return "", false, nil
	}
	if before.capacity != request.BeforeBytes || before.baseline != plan.BaselineSHA256 ||
		request.TargetBytes%before.extent != 0 || (request.TargetBytes-before.capacity)/before.extent > before.free {
		return "", false, operationError("host_lvm_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_lvm_authorization", err)
	}
	inspect := func() (logicalGrowthObservation, error) {
		current, err := inspectMountTarget(profile, number)
		if err != nil || current.fingerprint() != mount.fingerprint() {
			return logicalGrowthObservation{}, errors.Join(ErrConflict, err)
		}
		return observeLogicalGrowth(ctx, profile, device, current, number, artifact)
	}
	latest, err := inspect()
	if err != nil || latest != before || ctx.Err() != nil {
		return "", false, operationError("host_lvm_precondition", errors.Join(ErrConflict, err, ctx.Err()))
	}
	c := profile.LogicalGrowth
	// Use an absolute extent count and leave ext4 resizing to its own approved operation.
	command := exec.Command(c.lvmExecutable(), c.arguments("lvextend", "--type", "linear", "--autobackup", "y",
		"--extents", fmt.Sprint(request.TargetBytes/before.extent), c.Group+"/"+c.Volume)...)
	command.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	if err := command.Start(); err != nil {
		return "", false, operationError("host_lvm_write", err)
	}
	if err := command.Wait(); err != nil {
		return "", true, operationError("host_lvm_write", err)
	}
	actual, err := inspect()
	if err != nil || actual.artifact != plan.ArtifactSHA256 || actual.capacity != request.TargetBytes {
		return "", true, operationError("host_lvm_readback", errors.Join(ErrConflict, err))
	}
	return logicalVolumeGrown, true, nil
}
