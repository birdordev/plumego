package localruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"syscall"
)

type membershipObservation struct {
	bytes, allocated           int64
	attached                   bool
	number, artifact, baseline string
}

func publishPhysicalMembership(ctx context.Context, profile managedHostMount, slot *HostMount, live OperationPlan) {
	volume, number, artifact, err := openMountDevice(profile)
	if err != nil {
		return
	}
	var observed membershipObservation
	mount, err := inspectMountTarget(profile, number)
	if err == nil && number == live.Source && artifact == live.ArtifactSHA256 && mount.fingerprint() == live.BaselineSHA256 {
		observed, err = inspectLiveMembership(ctx, profile, volume, mount, number, artifact)
	} else {
		err = errors.Join(ErrConflict, err)
	}
	if errors.Join(err, volume.Close()) != nil {
		if profile.LogicalGrowth.Membership.Initialize {
			publishPhysicalInitialization(ctx, profile, slot, live)
		}
		return
	}
	slot.Membership = "detached"
	if observed.attached {
		slot.Membership = "attached"
	}
	if observed.allocated != 0 || slot.Membership == profile.LogicalGrowth.Membership.Desired || checkUnconsumedMembership(observed.number) != nil {
		return
	}
	plan := live
	plan.Action = attachPhysicalVolume
	if observed.attached {
		plan.Action = detachPhysicalVolume
	}
	plan.Source, plan.ArtifactSHA256, plan.BaselineSHA256 = observed.number, observed.artifact, observed.baseline
	plan.Manifest = physicalMembershipManifest(observed.bytes)
	plan.SHA256 = plan.mountFingerprint()
	if plan.valid() {
		slot.MembershipPlan = &plan
	}
}

func inspectLiveMembership(ctx context.Context, profile managedHostMount, lv *os.File, mount hostMountInspection,
	number, artifact string) (observed membershipObservation, retErr error) {
	candidate, err := openPhysicalGrowth(profile.LogicalGrowth.Membership.Device)
	if err != nil {
		return observed, err
	}
	defer func() { retErr = errors.Join(retErr, candidate.Close()) }()
	return observePhysicalMembership(ctx, profile, lv, candidate, mount, number, artifact)
}

func observePhysicalMembership(ctx context.Context, profile managedHostMount, lv, candidate *os.File, mount hostMountInspection,
	number, artifact string) (membershipObservation, error) {
	var result membershipObservation
	c := *profile.LogicalGrowth
	logical, err := observeLogicalGrowth(ctx, profile, lv, mount, number, artifact)
	if err != nil {
		return result, err
	}
	const fields = "pv_name,pv_uuid,vg_uuid,pv_size,pv_pe_count,pv_pe_alloc_count,pe_start,dev_size,pv_attr,pv_mda_count,pv_ba_size"
	rows, err := readLVMReport[physicalGrowthReport](ctx, c, "pvs", "pv", fields, c.Membership.Device)
	if err != nil || len(rows) != 1 {
		return result, errors.Join(ErrConflict, err)
	}
	row := rows[0]
	info, err := candidate.Stat()
	if err != nil {
		return result, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	physicalNumber := linuxDeviceNumber(uint64(stat.Rdev))
	reported, err := physicalLVMNumber(row.Path)
	if err != nil || reported != physicalNumber || row.UUID != c.Membership.UUID ||
		row.GroupUUID != c.GroupUUID && row.GroupUUID != "" {
		return result, errors.Join(ErrConflict, err)
	}
	capacity, seekErr := candidate.Seek(0, io.SeekEnd)
	bytes, bytesErr := strconv.ParseInt(row.DeviceSize, 10, 64)
	allocated, allocErr := strconv.ParseInt(row.Allocated, 10, 64)
	if seekErr != nil || bytesErr != nil || allocErr != nil || bytes != capacity || allocated < 0 ||
		row.GroupUUID == "" && allocated != 0 || !hostValues(bytes) {
		return result, errors.Join(ErrConflict, seekErr, bytesErr, allocErr)
	}
	identity := digest(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d\x00%d\x00%d",
		logical.artifact, physicalNumber, row.UUID, stat.Dev, stat.Ino, bytes))
	baseline := digest(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d", identity, logical.baseline, row.GroupUUID, allocated))
	return membershipObservation{bytes: bytes, allocated: allocated, attached: row.GroupUUID != "",
		number: physicalNumber, artifact: identity, baseline: baseline}, nil
}

func checkUnconsumedMembership(number string) (retErr error) {
	root, err := os.OpenRoot("/sys/dev/block/" + number)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if blockAttribute(root, "dev") != number || blockAttribute(root, "ro") != "0" {
		return ErrConflict
	}
	if err := requireNoBlockHolders(root, "holders"); err != nil {
		return err
	}
	return requireNoBlockConsumers(map[string]bool{number: true})
}

func runPhysicalMembership(ctx context.Context, profile managedHostMount, lv *os.File, mount hostMountInspection,
	number, artifact string, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	c := profile.LogicalGrowth
	approvedBytes, valid := parsePhysicalMembershipManifest(plan.Manifest)
	attaching := plan.Action == attachPhysicalVolume
	if c == nil || c.Membership == nil || !valid || profile.ReadOnly || attaching != (c.Membership.Desired == "attached") {
		return "", false, operationError("host_lvm_membership_profile", ErrConflict)
	}
	candidate, err := openPhysicalGrowth(c.Membership.Device)
	if err != nil {
		return "", false, operationError("host_lvm_membership_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_lvm_membership_close", candidate.Close())) }()
	if execute {
		if err := lockGrowthDisk(ctx, candidate, syscall.LOCK_EX); err != nil {
			return "", false, operationError("host_lvm_membership_lock", err)
		}
	}
	inspect := func() (membershipObservation, error) {
		current, err := inspectMountTarget(profile, number)
		if err != nil || current.fingerprint() != mount.fingerprint() {
			return membershipObservation{}, errors.Join(ErrConflict, err)
		}
		return observePhysicalMembership(ctx, profile, lv, candidate, current, number, artifact)
	}
	matches := func(o membershipObservation) bool {
		return o.artifact == plan.ArtifactSHA256 && o.number == plan.Source && o.bytes == approvedBytes
	}
	before, err := inspect()
	if err != nil || !matches(before) {
		return "", false, operationError("host_lvm_membership_precondition", errors.Join(ErrConflict, err))
	}
	commandName, outcome := "vgreduce", physicalVolumeDetached
	if attaching {
		commandName, outcome = "vgextend", physicalVolumeAttached
	}
	if !execute {
		if before.attached == attaching {
			return outcome, false, nil
		}
		return "", false, nil
	}
	if before.attached == attaching || before.allocated != 0 || before.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_lvm_membership_precondition", ErrConflict)
	}
	if err := checkUnconsumedMembership(before.number); err != nil {
		return "", false, operationError("host_lvm_membership_precondition", err)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_lvm_membership_authorization", err)
	}
	latest, err := inspect()
	if err != nil || latest != before {
		return "", false, operationError("host_lvm_membership_precondition", errors.Join(ErrConflict, err))
	}
	if err := errors.Join(checkUnconsumedMembership(latest.number), ctx.Err()); err != nil {
		return "", false, operationError("host_lvm_membership_precondition", err)
	}
	args := []string{"--config", "backup { backup=1 archive=1 }"}
	if attaching {
		args = append(args, "--zero", "n")
	}
	pinnedConfig, path, err := pinLVMDevice(*c, candidate, c.Membership.Device)
	if err != nil {
		return "", false, operationError("host_lvm_membership_precondition", err)
	}
	sent, err = executeLVM(ctx, pinnedConfig, commandName, append(args, c.Group, path)...)
	if err != nil {
		return "", sent, operationError("host_lvm_membership_write", err)
	}
	actual, err := inspect()
	if err != nil || !matches(actual) || actual.attached != attaching || actual.allocated != 0 {
		return "", true, operationError("host_lvm_membership_readback", errors.Join(ErrConflict, err))
	}
	return outcome, true, nil
}
