package localruntime

import (
	"context"
	"errors"
	"syscall"
)

func (p pinnedVolumeGroup) thinSnapshotPlans(card, generation string, group volumeGroupObservation, rows []thinLVReport, reportErr error) map[string]HostThinSnapshot {
	if len(p.group.ThinSnapshots) == 0 {
		return nil
	}
	items := make(map[string]HostThinSnapshot, len(p.group.ThinSnapshots))
	for _, intent := range p.group.ThinSnapshots {
		entry := HostThinSnapshot{State: "unavailable", Pool: intent.Pool, Origin: intent.Origin, Restore: intent.Restore}
		if reportErr == nil {
			current, err := inspectThinSnapshot(group, rows, intent)
			if err == nil {
				entry.State, entry.SizeBytes = current.state, current.manifest.SizeBytes
				if current.state == "ready" {
					plan := OperationPlan{Kind: hostMountKind, Action: thinSnapshotAction(intent.Restore), Target: p.group.Name, Version: "lvm2",
						Resource: "linux-host:" + card, Generation: generation, ArtifactSHA256: current.artifact,
						BaselineSHA256: group.baseline, Manifest: current.manifest.sealed()}
					plan.SHA256 = plan.mountFingerprint()
					entry.Plan = &plan
				}
			}
		}
		items[intent.Name] = entry
	}
	return items
}

func runThinSnapshotOperation(ctx context.Context, source linuxHostSource, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	group, found := source.volumeGroup(plan.Target)
	intent, valid := parseThinSnapshotManifest(plan.Manifest)
	if !found || !valid || plan.Action != thinSnapshotAction(intent.Restore) || !group.valid() {
		return "", false, operationError("host_snapshot_profile", ErrConflict)
	}
	var snapshot managedThinSnapshot
	for _, candidate := range group.ThinSnapshots {
		if candidate == intent.managedThinSnapshot {
			snapshot = candidate
			break
		}
	}
	if snapshot.Name == "" {
		return "", false, operationError("host_snapshot_profile", ErrConflict)
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return "", false, operationError("host_snapshot_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_snapshot_close", pinned.close())) }()
	if execute {
		for _, device := range pinned.devices {
			if err := lockGrowthDisk(ctx, device.file, syscall.LOCK_EX); err != nil {
				return "", false, operationError("host_snapshot_lock", err)
			}
		}
	}
	inspect := func(ctx context.Context) (thinSnapshotObservation, string, error) {
		vg, err := pinned.observe(ctx)
		if err != nil || vg.state == "absent" {
			return thinSnapshotObservation{}, "", errors.Join(ErrConflict, err)
		}
		rows, err := pinned.thinReport(ctx)
		if err != nil {
			return thinSnapshotObservation{}, "", err
		}
		current, err := inspectThinSnapshot(vg, rows, snapshot)
		if err != nil || current.artifact != plan.ArtifactSHA256 || current.manifest != intent {
			return thinSnapshotObservation{}, "", errors.Join(ErrConflict, err)
		}
		return current, vg.baseline, nil
	}
	tag := "plm_" + plan.SHA256
	permission, result := "r", thinSnapshotCreated
	if snapshot.Restore {
		permission, result = "rw", thinSnapshotRestored
	}
	current, baseline, err := inspect(ctx)
	if err != nil {
		return "", false, operationError("host_snapshot_precondition", err)
	}
	if !execute {
		if current.confirmsCreation(tag) {
			return result, false, nil
		}
		return "", false, nil
	}
	if current.state != "ready" || baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_snapshot_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_snapshot_authorization", err)
	}
	current, baseline, err = inspect(ctx)
	if err != nil || current.state != "ready" || baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_snapshot_precondition", errors.Join(ErrConflict, err))
	}
	for _, device := range pinned.devices {
		if _, _, err := device.geometry(); err != nil {
			return "", false, operationError("host_snapshot_device", err)
		}
	}
	sent, err = executeLVM(ctx, pinned.config, "lvcreate", "--config", "backup { backup=1 archive=1 }",
		"--snapshot", "--name", snapshot.Name, "--permission", permission,
		"--activate", "n", "--setactivationskip", "y", "--addtag", tag, group.Name+"/"+snapshot.Origin)
	if err != nil {
		return "", sent, operationError("host_snapshot_write", err)
	}
	actual, _, err := inspect(context.WithoutCancel(ctx))
	if err != nil || !actual.confirmsCreation(tag) {
		return "", true, operationError("host_snapshot_readback", errors.Join(ErrConflict, err))
	}
	return result, true, nil
}
