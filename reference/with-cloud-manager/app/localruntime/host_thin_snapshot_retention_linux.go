package localruntime

import (
	"context"
	"errors"
	"strconv"
	"syscall"
	"time"
)

type snapshotRetentionObservation struct {
	manifest thinSnapshotRetireManifest
	state    string
}

func inspectSnapshotRetention(rows []thinLVReport, target managedSnapshotRetention, now time.Time) (snapshotRetentionObservation, error) {
	current := snapshotRetentionObservation{manifest: thinSnapshotRetireManifest{managedSnapshotRetention: target.normalized()}}
	var lv, pool thinLVReport
	hasDependents := false
	for _, row := range rows {
		if row.Name == target.Name {
			if lv.UUID != "" || row.UUID != target.UUID || row.Segment != "thin" ||
				row.Pool != target.Pool || row.PoolUUID != target.PoolUUID || !row.readOnlyRecoveryPoint() || row.Health != "" {
				return current, ErrConflict
			}
			lv = row
		} else if row.UUID == target.UUID {
			return current, ErrConflict
		}
		if row.Name == target.Pool {
			if pool.UUID != "" || row.UUID != target.PoolUUID || row.Segment != "thin-pool" {
				return current, ErrConflict
			}
			pool = row
		}
		hasDependents = hasDependents || row.OriginUUID == target.UUID || row.Origin == target.Name
	}
	if pool.UUID == "" {
		return current, ErrConflict
	}
	if lv.UUID == "" {
		if hasDependents {
			return current, ErrConflict
		}
		current.state = "removed"
		return current, nil
	}
	size, err := strconv.ParseInt(lv.Size, 10, 64)
	if err != nil || size <= 0 || !hostValues(size) || size%(128<<10) != 0 {
		return current, errors.Join(ErrConflict, err)
	}
	current.manifest.SizeBytes = size
	switch {
	case now.Before(target.RetainUntil):
		current.state = "protected"
	case hasDependents || !inactivePoolDevice(lv):
		current.state = "blocked"
	default:
		current.state = "ready"
	}
	return current, nil
}

func snapshotRetirementArtifact(vg volumeGroupObservation, manifest thinSnapshotRetireManifest) string {
	return digest([]byte(vg.artifact + "\x00" + manifest.sealed()))
}

func (p pinnedVolumeGroup) snapshotRetentionPlans(card, generation string, group volumeGroupObservation, rows []thinLVReport, reportErr error) map[string]HostSnapshotRetention {
	if len(p.group.SnapshotRetention) == 0 {
		return nil
	}
	now := time.Now()
	items := make(map[string]HostSnapshotRetention, len(p.group.SnapshotRetention))
	for _, target := range p.group.SnapshotRetention {
		entry := HostSnapshotRetention{State: "unavailable", UUID: target.UUID, Pool: target.Pool, RetainUntil: target.RetainUntil.UTC()}
		if reportErr == nil {
			current, err := inspectSnapshotRetention(rows, target, now)
			if err == nil {
				entry.State, entry.SizeBytes = current.state, current.manifest.SizeBytes
				if current.state == "ready" {
					plan := OperationPlan{Kind: hostMountKind, Action: retireThinSnapshot, Target: p.group.Name, Version: "lvm2",
						Resource: "linux-host:" + card, Generation: generation,
						ArtifactSHA256: snapshotRetirementArtifact(group, current.manifest), BaselineSHA256: group.baseline,
						Manifest: current.manifest.sealed()}
					plan.SHA256 = plan.mountFingerprint()
					entry.Plan = &plan
				}
			}
		}
		items[target.Name] = entry
	}
	return items
}

func runThinSnapshotRetirement(ctx context.Context, source linuxHostSource, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	group, found := source.volumeGroup(plan.Target)
	request, valid := parseThinSnapshotRetireManifest(plan.Manifest)
	if !found || !valid || !group.valid() {
		return "", false, operationError("host_snapshot_retire_profile", ErrConflict)
	}
	var target managedSnapshotRetention
	for _, candidate := range group.SnapshotRetention {
		if candidate.normalized() == request.normalized() {
			target = candidate
			break
		}
	}
	if target.Name == "" {
		return "", false, operationError("host_snapshot_retire_profile", ErrConflict)
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return "", false, operationError("host_snapshot_retire_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_snapshot_retire_close", pinned.close())) }()
	if execute {
		for _, device := range pinned.devices {
			if err := lockGrowthDisk(ctx, device.file, syscall.LOCK_EX); err != nil {
				return "", false, operationError("host_snapshot_retire_lock", err)
			}
		}
	}
	inspect := func(ctx context.Context) (string, volumeGroupObservation, error) {
		vg, err := pinned.observe(ctx)
		if err != nil || vg.state == "absent" || snapshotRetirementArtifact(vg, request) != plan.ArtifactSHA256 {
			return "", vg, errors.Join(ErrConflict, err)
		}
		rows, err := pinned.thinReport(ctx)
		if err != nil {
			return "", vg, err
		}
		current, err := inspectSnapshotRetention(rows, target, time.Now())
		if err != nil || current.state != "removed" && current.manifest.sealed() != plan.Manifest {
			return "", vg, errors.Join(ErrConflict, err)
		}
		return current.state, vg, nil
	}
	current, before, err := inspect(ctx)
	if err != nil {
		return "", false, operationError("host_snapshot_retire_precondition", err)
	}
	if !execute {
		if current == "removed" {
			return thinSnapshotRetired, false, nil
		}
		return "", false, nil
	}
	if current != "ready" || before.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_snapshot_retire_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_snapshot_retire_authorization", err)
	}
	current, latest, err := inspect(ctx)
	if err != nil || current != "ready" || latest.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_snapshot_retire_precondition", errors.Join(ErrConflict, err))
	}
	for _, device := range pinned.devices {
		if _, _, err := device.geometry(); err != nil {
			return "", false, operationError("host_snapshot_retire_device", err)
		}
	}
	sent, err = removeInactiveThinLV(ctx, pinned.config, group.UUID, latest.sequence, target.UUID)
	if err != nil {
		return "", sent, operationError("host_snapshot_retire_write", err)
	}
	stateAfter, _, err := inspect(context.WithoutCancel(ctx))
	if err != nil || stateAfter != "removed" {
		return "", true, operationError("host_snapshot_retire_readback", errors.Join(ErrConflict, err))
	}
	return thinSnapshotRetired, true, nil
}
