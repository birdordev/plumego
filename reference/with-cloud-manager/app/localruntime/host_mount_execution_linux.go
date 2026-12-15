package localruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
)

func runHostMountOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	plan := op.Plan
	if !plan.valid() || cfg.LinuxHost == nil {
		return "", false, operationError("host_mount_profile", ErrConflict)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return mountNotSent, false, nil
	}
	card, err := linuxHardwareIdentity()
	if err != nil || card != cfg.LinuxHost.SystemUUID || plan.Resource != "linux-host:"+card ||
		plan.Generation != mountGeneration() {
		return "", false, operationError("host_mount_identity", errors.Join(ErrConflict, err))
	}
	if plan.Action == retireThinPool {
		if execute && gate == nil {
			return "", false, operationError("host_pool_retire_authorization", ErrConflict)
		}
		return runThinPoolRetirement(ctx, *cfg.LinuxHost, plan, execute, gate)
	}
	if plan.Action == createThinPool {
		if execute && gate == nil {
			return "", false, operationError("host_pool_authorization", ErrConflict)
		}
		return runThinPoolCreation(ctx, *cfg.LinuxHost, plan, execute, gate)
	}
	if plan.Action == growThinPool {
		if execute && gate == nil {
			return "", false, operationError("host_pool_authorization", ErrConflict)
		}
		return runThinPoolGrowth(ctx, *cfg.LinuxHost, plan, execute, gate)
	}
	if plan.Action == restoreThinCrossPool {
		if execute && gate == nil {
			return "", false, operationError("host_cross_pool_authorization", ErrConflict)
		}
		return runThinCrossPoolRestore(ctx, *cfg.LinuxHost, plan, execute, gate)
	}
	if plan.Action == retireThinSnapshot {
		if execute && gate == nil {
			return "", false, operationError("host_snapshot_retire_authorization", ErrConflict)
		}
		return runThinSnapshotRetirement(ctx, *cfg.LinuxHost, plan, execute, gate)
	}
	if plan.Action == createThinSnapshot || plan.Action == restoreThinSnapshot {
		if execute && gate == nil {
			return "", false, operationError("host_snapshot_authorization", ErrConflict)
		}
		return runThinSnapshotOperation(ctx, *cfg.LinuxHost, plan, execute, gate)
	}
	if plan.Action == createThinVolume {
		if execute && gate == nil {
			return "", false, operationError("host_thin_authorization", ErrConflict)
		}
		return runThinVolumeOperation(ctx, *cfg.LinuxHost, plan, execute, gate)
	}
	if isVolumeGroupAction(plan.Action) {
		if execute && gate == nil {
			return "", false, operationError("host_vg_authorization", ErrConflict)
		}
		return runVolumeGroupOperation(ctx, *cfg.LinuxHost, plan, execute, gate)
	}
	profile, found := cfg.LinuxHost.hostMountProfile(plan.Target)
	if !found || plan.Action != growMount && plan.Action != growLogicalVolume && plan.Action != growPhysicalVolume && !isPhysicalMembershipAction(plan.Action) && !isPartitionGrowthAction(plan.Action) && plan.Manifest != profile.mountManifest() || execute && gate == nil {
		return "", false, operationError("host_mount_authorization", ErrConflict)
	}
	if isPartitionGrowthAction(plan.Action) {
		return runPartitionGrowth(ctx, profile, plan, execute, gate)
	}
	file, number, artifact, err := openMountDevice(profile)
	if err != nil {
		return "", false, operationError("host_mount_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_mount_device", file.Close())) }()
	if plan.Action != growLogicalVolume && plan.Action != growPhysicalVolume && !isPhysicalMembershipAction(plan.Action) && artifact != plan.ArtifactSHA256 ||
		plan.Action != growPhysicalVolume && !isPhysicalMembershipAction(plan.Action) && number != plan.Source {
		return "", false, operationError("host_mount_identity", ErrConflict)
	}
	if isMountBootAction(plan.Action) {
		return runHostMountBootOperation(ctx, hostFstab, profile, plan, execute, gate)
	}
	current, err := inspectMountTarget(profile, number)
	if err != nil {
		return "", false, operationError("host_mount_precondition", err)
	}
	if plan.Action == initializePhysicalVolume {
		return runPhysicalInitialization(ctx, profile, file, current, number, artifact, plan, execute, gate)
	}
	if isPhysicalMembershipAction(plan.Action) {
		return runPhysicalMembership(ctx, profile, file, current, number, artifact, plan, execute, gate)
	}
	if plan.Action == growPhysicalVolume {
		return runPhysicalVolumeGrowth(ctx, profile, file, current, number, artifact, plan, execute, gate)
	}
	if plan.Action == growLogicalVolume {
		return runLogicalGrowth(ctx, profile, file, current, plan, execute, gate)
	}
	if plan.Action == growMount {
		return runMountGrowth(ctx, profile, file, current, plan, execute, gate)
	}
	if !execute {
		return observedHostMount(plan, current), false, nil
	}
	if current.fingerprint() != plan.BaselineSHA256 || (current.binding.id == "") != (plan.Action == "mount") {
		return "", false, operationError("host_mount_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_mount_authorization", err)
	}
	current, err = inspectMountTarget(profile, number)
	if err != nil || current.fingerprint() != plan.BaselineSHA256 || ctx.Err() != nil {
		return "", false, operationError("host_mount_precondition", errors.Join(ErrConflict, err, ctx.Err()))
	}
	sent, err = applyHostMount(profile, plan.Action, file, current.directory)
	if err != nil {
		return "", sent, operationError("host_mount_execute", err)
	}
	actual, err := inspectMountTarget(profile, number)
	if err != nil {
		return "", true, operationError("host_mount_readback", err)
	}
	return observedHostMount(plan, actual), true, nil
}

func applyHostMount(profile managedHostMount, action string, device *os.File, identity string) (bool, error) {
	if action == "unmount" {
		const noFollow = 8 // Linux UMOUNT_NOFOLLOW
		return true, syscall.Unmount(profile.path, noFollow)
	}
	target, err := os.OpenFile(profile.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return false, err
	}
	pinned, err := target.Stat()
	if err != nil {
		return false, errors.Join(err, target.Close())
	}
	stat, ok := pinned.Sys().(*syscall.Stat_t)
	if !ok || mountDirectoryIdentity(stat) != identity {
		return false, errors.Join(ErrConflict, target.Close())
	}
	flags, options := uintptr(syscall.MS_NODEV|syscall.MS_NOSUID|syscall.MS_NOEXEC), ""
	if profile.ReadOnly {
		flags |= syscall.MS_RDONLY
		options = "noload"
	}
	err = syscall.Mount(fmt.Sprintf("/proc/self/fd/%d", device.Fd()), fmt.Sprintf("/proc/self/fd/%d", target.Fd()),
		"ext4", flags, options)
	return true, errors.Join(err, target.Close())
}

func observedHostMount(plan OperationPlan, observation hostMountInspection) string {
	if plan.Action == "mount" && observation.binding.id != "" {
		return volumeMounted
	}
	if plan.Action == "unmount" && observation.binding.id == "" {
		return volumeUnmounted
	}
	return ""
}
