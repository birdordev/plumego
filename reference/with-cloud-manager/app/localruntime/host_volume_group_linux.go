package localruntime

import (
	"context"
	"errors"
	"fmt"
	"syscall"
)

func publishHostVolumeGroupPlans(ctx context.Context, source linuxHostSource, storage *HostStorage) {
	if len(source.ManagedVolumeGroups) == 0 {
		return
	}
	storage.VolumeGroups = make(map[string]HostVolumeGroup, len(source.ManagedVolumeGroups))
	generation := mountGeneration()
	for _, group := range source.ManagedVolumeGroups {
		entry, err := inspectVolumeGroup(ctx, group, source.SystemUUID, generation)
		if err != nil {
			entry = HostVolumeGroup{State: "unavailable"}
		}
		storage.VolumeGroups[group.Name] = entry
	}
}

func inspectVolumeGroup(ctx context.Context, group managedVolumeGroup, card, generation string) (entry HostVolumeGroup, retErr error) {
	if ctx.Err() != nil || generation == "" {
		return entry, errors.Join(ErrConflict, ctx.Err())
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return entry, err
	}
	defer func() { retErr = errors.Join(retErr, pinned.close()) }()
	observation, err := pinned.observe(ctx)
	if err != nil {
		return entry, err
	}
	entry.State = observation.state
	if observation.state == "present" || observation.state == "in-use" {
		if len(group.ThinPools)+len(group.ThinVolumes)+len(group.ThinSnapshots)+len(group.SnapshotRetention)+len(group.CrossPoolRestores) > 0 {
			rows, reportErr := pinned.thinReport(ctx)
			entry.ThinPools = pinned.thinPoolPlans(card, generation, observation, rows, reportErr)
			entry.ThinVolumes = pinned.thinVolumePlans(card, generation, observation, rows, reportErr)
			entry.ThinSnapshots = pinned.thinSnapshotPlans(card, generation, observation, rows, reportErr)
			entry.SnapshotRetention = pinned.snapshotRetentionPlans(card, generation, observation, rows, reportErr)
			entry.CrossPoolRestores = pinned.crossPoolRestorePlans(card, generation, observation, rows, reportErr)
		}
	}
	action := group.action()
	if !volumeGroupCanWrite(action, observation.state) {
		return entry, nil
	}
	if err := pinned.checkUnused(); err != nil {
		return entry, err
	}
	plan := OperationPlan{Kind: hostMountKind, Target: group.Name, Action: action, Version: "lvm2",
		Resource: "linux-host:" + card, ArtifactSHA256: observation.artifact, BaselineSHA256: observation.baseline,
		Generation: generation, Manifest: observation.manifest.sealed()}
	plan.SHA256 = plan.mountFingerprint()
	if !plan.valid() {
		return entry, ErrConflict
	}
	entry.Plan = &plan
	return entry, nil
}

func (s linuxHostSource) volumeGroup(name string) (managedVolumeGroup, bool) {
	for _, group := range s.ManagedVolumeGroups {
		if group.Name == name {
			return group, true
		}
	}
	return managedVolumeGroup{}, false
}

func (g managedVolumeGroup) action() string {
	if g.Desired == "absent" {
		return retireVolumeGroup
	}
	if g.UUID == "" {
		return createVolumeGroup
	}
	return ""
}

func volumeGroupCanWrite(action, state string) bool {
	return action == createVolumeGroup && state == "absent" || action == retireVolumeGroup && state == "present"
}

func (p pinnedVolumeGroup) checkUnused() error {
	for _, device := range p.devices {
		if err := checkUnconsumedMembership(device.number); err != nil {
			return err
		}
	}
	return nil
}

func runVolumeGroupOperation(ctx context.Context, source linuxHostSource, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	group, found := source.volumeGroup(plan.Target)
	if !found || !group.valid() || group.action() != plan.Action {
		return "", false, operationError("host_vg_profile", ErrConflict)
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return "", false, operationError("host_vg_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_vg_close", pinned.close())) }()
	if execute {
		for _, device := range pinned.devices {
			if err := lockGrowthDisk(ctx, device.file, syscall.LOCK_EX); err != nil {
				return "", false, operationError("host_vg_lock", err)
			}
		}
	}
	matches := func(o volumeGroupObservation) bool {
		return o.artifact == plan.ArtifactSHA256 && o.manifest.sealed() == plan.Manifest
	}
	before, err := pinned.observe(ctx)
	if err != nil || !matches(before) {
		return "", false, operationError("host_vg_precondition", errors.Join(ErrConflict, err))
	}
	if !execute {
		return observedVolumeGroup(plan.Action, before.state), false, nil
	}
	if !volumeGroupCanWrite(plan.Action, before.state) || before.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_vg_precondition", ErrConflict)
	}
	if err := pinned.checkUnused(); err != nil {
		return "", false, operationError("host_vg_precondition", err)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_vg_authorization", err)
	}
	latest, err := pinned.observe(ctx)
	if err != nil || latest != before {
		return "", false, operationError("host_vg_precondition", errors.Join(ErrConflict, err))
	}
	if err := pinned.checkUnused(); err != nil {
		return "", false, operationError("host_vg_precondition", err)
	}
	sent, err = pinned.apply(ctx)
	if err != nil {
		return "", sent, operationError("host_vg_write", err)
	}
	actual, err := pinned.observe(context.WithoutCancel(ctx))
	if err != nil || !matches(actual) || observedVolumeGroup(plan.Action, actual.state) == "" {
		return "", true, operationError("host_vg_readback", errors.Join(ErrConflict, err))
	}
	return observedVolumeGroup(plan.Action, actual.state), true, nil
}

func (p pinnedVolumeGroup) apply(ctx context.Context) (bool, error) {
	for _, device := range p.devices {
		if _, _, err := device.geometry(); err != nil {
			return false, err
		}
	}
	args := []string{"--config", "backup { backup=1 archive=1 }"}
	if p.group.Desired == "absent" {
		selector := fmt.Sprintf("vg_uuid=%s && lv_count=0 && pv_count=%d && vg_missing_pv_count=0",
			p.group.UUID, len(p.devices))
		return executeLVM(ctx, p.config, "vgremove", append(args, "--select", selector, p.group.Name)...)
	}
	args = append(args, "--zero", "n", "--physicalextentsize", fmt.Sprintf("%db", p.group.ExtentBytes), p.group.Name)
	args = append(args, p.config.PhysicalDevices...)
	return executeLVM(ctx, p.config, "vgcreate", args...)
}

func observedVolumeGroup(action, state string) string {
	switch {
	case action == createVolumeGroup && state == "present":
		return volumeGroupCreated
	case action == retireVolumeGroup && state == "absent":
		return volumeGroupRetired
	default:
		return ""
	}
}
