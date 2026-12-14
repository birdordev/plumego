package localruntime

import (
	"context"
	"errors"
	"os"
	"syscall"
)

const hostFstab = "/etc/fstab"

func publishHostMountBootPlan(profile managedHostMount, card, generation string, current *HostMount) {
	current.Boot = "unavailable"
	plan, err := inspectHostMountBootPlan(hostFstab, profile, card, generation)
	if err != nil {
		return
	}
	current.BootPlan = &plan
	current.Boot = "disabled"
	if plan.Action == disableMountBoot {
		current.Boot = "enabled"
	}
}

func inspectHostMountBootPlan(path string, profile managedHostMount, card, generation string) (plan OperationPlan, retErr error) {
	device, number, artifact, err := openMountDevice(profile)
	if err != nil {
		return plan, err
	}
	defer func() { retErr = errors.Join(retErr, device.Close()) }()
	if err := checkBootMountDevice(profile, number); err != nil {
		return plan, err
	}
	if _, err := inspectMountTarget(profile, number); err != nil {
		return plan, err
	}
	config, err := openMountTable(path, profile, number, false)
	if err != nil {
		return plan, err
	}
	defer func() { retErr = errors.Join(retErr, config.file.Close()) }()
	action := enableMountBoot
	if config.enabled {
		action = disableMountBoot
	}
	plan = OperationPlan{Kind: hostMountKind, Target: profile.Name, Action: action, Version: "ext4",
		Resource: "linux-host:" + card, Source: number, ArtifactSHA256: artifact, BaselineSHA256: config.fingerprint(),
		Generation: generation, Manifest: profile.mountManifest()}
	plan.SHA256 = plan.mountFingerprint()
	return plan, nil
}

func runHostMountBootOperation(ctx context.Context, path string, profile managedHostMount, plan OperationPlan,
	execute bool, gate operationGate) (state string, sent bool, retErr error) {
	if !profile.ManageBoot {
		return "", false, operationError("host_mount_boot_profile", ErrConflict)
	}
	config, err := openMountTable(path, profile, plan.Source, execute)
	if err != nil {
		return "", false, operationError("host_mount_boot_precondition", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_mount_boot_close", config.file.Close())) }()
	if !execute {
		return observedMountBoot(plan.Action, config.enabled), false, nil
	}
	if config.fingerprint() != plan.BaselineSHA256 || config.enabled != (plan.Action == disableMountBoot) {
		return "", false, operationError("host_mount_boot_precondition", ErrConflict)
	}
	before, err := inspectMountTarget(profile, plan.Source)
	if err != nil {
		return "", false, operationError("host_mount_boot_precondition", err)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_mount_authorization", err)
	}
	if err := ctx.Err(); err != nil {
		return "", false, operationError("host_mount_boot_precondition", err)
	}
	device, number, artifact, err := openMountDevice(profile)
	if err != nil {
		return "", false, operationError("host_mount_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_mount_device", device.Close())) }()
	if number != plan.Source || artifact != plan.ArtifactSHA256 {
		return "", false, operationError("host_mount_identity", ErrConflict)
	}
	if err := checkBootMountDevice(profile, number); err != nil {
		return "", false, operationError("host_mount_device", err)
	}
	after, err := inspectMountTarget(profile, plan.Source)
	if err != nil || before.fingerprint() != after.fingerprint() {
		return "", false, operationError("host_mount_boot_precondition", errors.Join(ErrConflict, err))
	}
	sent, err = config.replace(ctx, path, profile, plan.Source)
	if err != nil {
		return "", sent, operationError("host_mount_boot_write", err)
	}
	actual, err := openMountTable(path, profile, plan.Source, false)
	if err != nil {
		return "", true, operationError("host_mount_boot_readback", err)
	}
	return observedMountBoot(plan.Action, actual.enabled), true, operationError("host_mount_boot_close", actual.file.Close())
}

func observedMountBoot(action string, enabled bool) string {
	switch {
	case action == enableMountBoot && enabled:
		return mountBootEnabled
	case action == disableMountBoot && !enabled:
		return mountBootDisabled
	default:
		return ""
	}
}

func checkBootMountDevice(profile managedHostMount, number string) error {
	info, err := os.Stat("/dev/disk/by-uuid/" + profile.UUID)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 ||
		linuxDeviceNumber(info.Sys().(*syscall.Stat_t).Rdev) != number {
		return ErrConflict
	}
	return nil
}
