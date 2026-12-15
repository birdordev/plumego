package localruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

type physicalInitializationObservation struct {
	bytes                      int64
	number, artifact, baseline string
	initialized                bool
}

func publishPhysicalInitialization(ctx context.Context, profile managedHostMount, slot *HostMount, live OperationPlan) {
	lv, number, artifact, err := openMountDevice(profile)
	if err != nil {
		return
	}
	var observed physicalInitializationObservation
	mount, err := inspectMountTarget(profile, number)
	if err == nil && number == live.Source && artifact == live.ArtifactSHA256 && mount.fingerprint() == live.BaselineSHA256 {
		observed, err = inspectLivePhysicalInitialization(ctx, profile, lv, mount, number, artifact)
	} else {
		err = errors.Join(ErrConflict, err)
	}
	if errors.Join(err, lv.Close()) != nil || observed.initialized {
		return
	}
	plan := live
	plan.Action, plan.Source = initializePhysicalVolume, observed.number
	plan.ArtifactSHA256, plan.BaselineSHA256 = observed.artifact, observed.baseline
	plan.Manifest = physicalMembershipManifest(observed.bytes)
	plan.SHA256 = plan.mountFingerprint()
	if plan.valid() {
		slot.Membership, slot.MembershipPlan = "uninitialized", &plan
	}
}

func inspectLivePhysicalInitialization(ctx context.Context, profile managedHostMount, lv *os.File, mount hostMountInspection,
	number, artifact string) (observed physicalInitializationObservation, retErr error) {
	pv, err := openPhysicalGrowth(profile.LogicalGrowth.Membership.Device)
	if err != nil {
		return observed, err
	}
	defer func() { retErr = errors.Join(retErr, pv.Close()) }()
	return observePhysicalInitialization(ctx, profile, lv, pv, mount, number, artifact)
}

func observePhysicalInitialization(ctx context.Context, profile managedHostMount, lv, pv *os.File, mount hostMountInspection,
	number, artifact string) (physicalInitializationObservation, error) {
	var result physicalInitializationObservation
	c := *profile.LogicalGrowth
	logical, err := observeLogicalGrowth(ctx, profile, lv, mount, number, artifact)
	if err != nil {
		return result, err
	}
	info, err := pv.Stat()
	if err != nil {
		return result, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	source := linuxDeviceNumber(uint64(stat.Rdev))
	capacity, err := pv.Seek(0, io.SeekEnd)
	if err != nil || !hostValues(capacity) || capacity < 16<<20 {
		return result, errors.Join(ErrConflict, err)
	}
	sequence, err := unusedWholeDiskGeneration(ctx, source)
	if err != nil {
		return result, err
	}
	signatures, err := physicalDiskSignatures(ctx, pv)
	if err != nil {
		return result, err
	}
	initialized := len(signatures) == 1 && signatures[0] == "LVM2_member"
	switch {
	case initialized:
		member, err := observePhysicalMembership(ctx, profile, lv, pv, mount, number, artifact)
		if err != nil || member.attached || member.allocated != 0 || member.number != source {
			return result, errors.Join(ErrConflict, err)
		}
	case len(signatures) == 0:
		if err := requireEmptyDiskEdges(pv, capacity); err != nil {
			return result, err
		}
	default:
		return result, ErrConflict
	}
	id := digest(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%s\x00%d\x00%d\x00%d",
		logical.artifact, source, c.Membership.UUID, sequence, stat.Dev, stat.Ino, capacity))
	baseline := digest(fmt.Appendf(nil, "%s\x00%s", id, logical.baseline))
	return physicalInitializationObservation{bytes: capacity, number: source, artifact: id, baseline: baseline,
		initialized: initialized}, nil
}

func runPhysicalInitialization(ctx context.Context, profile managedHostMount, lv *os.File, mount hostMountInspection,
	number, artifact string, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	c := profile.LogicalGrowth
	bytes, valid := parsePhysicalMembershipManifest(plan.Manifest)
	if c == nil || c.Membership == nil || !c.Membership.Initialize || !valid || profile.ReadOnly {
		return "", false, operationError("host_lvm_pv_init_profile", ErrConflict)
	}
	pv, err := openPhysicalGrowth(c.Membership.Device)
	if err != nil {
		return "", false, operationError("host_lvm_pv_init_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_lvm_pv_init_close", pv.Close())) }()
	if execute {
		if err := lockGrowthDisk(ctx, pv, syscall.LOCK_EX); err != nil {
			return "", false, operationError("host_lvm_pv_init_lock", err)
		}
	}
	inspect := func() (physicalInitializationObservation, error) {
		current, err := inspectMountTarget(profile, number)
		if err != nil || current.fingerprint() != mount.fingerprint() {
			return physicalInitializationObservation{}, errors.Join(ErrConflict, err)
		}
		return observePhysicalInitialization(ctx, profile, lv, pv, current, number, artifact)
	}
	matches := func(o physicalInitializationObservation) bool {
		return o.bytes == bytes && o.number == plan.Source && o.artifact == plan.ArtifactSHA256 && o.baseline == plan.BaselineSHA256
	}
	before, err := inspect()
	if err != nil || !matches(before) {
		return "", false, operationError("host_lvm_pv_init_precondition", errors.Join(ErrConflict, err))
	}
	if !execute {
		if before.initialized {
			return physicalVolumeInitialized, false, nil
		}
		return "", false, nil
	}
	if before.initialized {
		return "", false, operationError("host_lvm_pv_init_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_lvm_pv_init_authorization", err)
	}
	latest, err := inspect()
	if err != nil || latest != before || ctx.Err() != nil {
		return "", false, operationError("host_lvm_pv_init_precondition", errors.Join(ErrConflict, err, ctx.Err()))
	}
	pinnedConfig, path, err := pinLVMDevice(*c, pv, c.Membership.Device)
	if err != nil {
		return "", false, operationError("host_lvm_pv_init_precondition", err)
	}
	sent, err = executeLVM(ctx, pinnedConfig, "pvcreate", "--uuid", c.Membership.UUID, "--norestorefile",
		"--zero", "n", "--metadatacopies", "1", "--metadatasize", "1m", "--dataalignment", "1m",
		"--dataalignmentoffset", "0", path)
	if err != nil {
		return "", sent, operationError("host_lvm_pv_init_write", err)
	}
	actual, err := inspect()
	if err != nil || !matches(actual) || !actual.initialized {
		return "", true, operationError("host_lvm_pv_init_readback", errors.Join(ErrConflict, err))
	}
	return physicalVolumeInitialized, true, nil
}
