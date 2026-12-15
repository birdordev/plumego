package localruntime

import (
	"context"
	"errors"
	"fmt"
	"syscall"
)

type thinPoolRetireObservation struct {
	request thinPoolRetireManifest
	state   string
}

func observeThinPoolRetirement(group volumeGroupObservation, rows []thinLVReport, intent managedThinPool) (thinPoolRetireObservation, error) {
	pool, err := findThinPoolCreationTarget(rows, intent.Name)
	if err != nil {
		return thinPoolRetireObservation{}, err
	}
	if pool.UUID == "" {
		for _, lv := range rows {
			if lv.UUID == intent.UUID || lv.PoolUUID == intent.UUID || lv.Pool == intent.Name {
				return thinPoolRetireObservation{}, ErrConflict
			}
		}
		return thinPoolRetireObservation{state: "retired"}, nil
	}
	geometry, err := inspectThinPool(group, rows, intent)
	if err != nil {
		return thinPoolRetireObservation{}, err
	}
	request := thinPoolRetireManifest{Pool: pool.Name, UUID: pool.UUID, DataUUID: pool.DataUUID, MetadataUUID: pool.MetadataUUID,
		DataBytes: geometry.data, MetadataBytes: geometry.metadata}
	current := thinPoolRetireObservation{request: request, state: "retire-blocked"}
	if !request.matchesTarget(intent) || !inactivePoolDevice(pool) || pool.Health != "" {
		return current, nil
	}
	for _, lv := range rows {
		if lv.PoolUUID == pool.UUID || lv.Pool == pool.Name ||
			(lv.UUID == pool.DataUUID || lv.UUID == pool.MetadataUUID) && !inactivePoolDevice(lv) {
			return current, nil
		}
	}
	current.state = "ready"
	return current, nil
}

func (m thinPoolRetireManifest) matchesTarget(pool managedThinPool) bool {
	return pool.Retire && pool.Name == m.Pool && pool.UUID == m.UUID &&
		pool.DataBytes == m.DataBytes && pool.MetadataBytes == m.MetadataBytes
}

func inactivePoolDevice(row thinLVReport) bool {
	return len(row.Attributes) == 10 && row.Attributes[4] == '-' && row.Attributes[5] == '-' &&
		row.Major == "-1" && row.Minor == "-1"
}

func thinPoolRetirementArtifact(group volumeGroupObservation, request thinPoolRetireManifest) string {
	return digest([]byte(group.artifact + "\x00" + request.sealed()))
}

func thinPoolRetireEntry(card, generation, groupName string, group volumeGroupObservation, rows []thinLVReport, intent managedThinPool) HostThinPool {
	current, err := observeThinPoolRetirement(group, rows, intent)
	if err != nil {
		return HostThinPool{State: "unavailable"}
	}
	entry := HostThinPool{State: current.state}
	if current.state == "retired" {
		return entry
	}
	entry.UUID, entry.DataBytes, entry.MetadataBytes = current.request.UUID, current.request.DataBytes, current.request.MetadataBytes
	if current.state == "ready" {
		plan := OperationPlan{Kind: hostMountKind, Action: retireThinPool, Target: groupName, Version: "lvm2",
			Resource: "linux-host:" + card, Generation: generation, ArtifactSHA256: thinPoolRetirementArtifact(group, current.request),
			BaselineSHA256: group.baseline, Manifest: current.request.sealed()}
		plan.SHA256 = plan.mountFingerprint()
		if !plan.valid() {
			return HostThinPool{State: "unavailable"}
		}
		entry.Plan = &plan
	}
	return entry
}

func runThinPoolRetirement(ctx context.Context, source linuxHostSource, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	group, found := source.volumeGroup(plan.Target)
	request, valid := parseThinPoolRetireManifest(plan.Manifest)
	if !found || !valid || !group.valid() {
		return "", false, operationError("host_pool_retire_profile", ErrConflict)
	}
	var intent managedThinPool
	for _, pool := range group.ThinPools {
		if request.matchesTarget(pool) {
			intent = pool
			break
		}
	}
	if intent.Name == "" {
		return "", false, operationError("host_pool_retire_profile", ErrConflict)
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return "", false, operationError("host_pool_retire_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_pool_retire_close", pinned.close())) }()
	if execute {
		for _, device := range pinned.devices {
			if err := lockGrowthDisk(ctx, device.file, syscall.LOCK_EX); err != nil {
				return "", false, operationError("host_pool_retire_lock", err)
			}
		}
	}
	inspect := func(ctx context.Context) (thinPoolRetireObservation, volumeGroupObservation, error) {
		vg, err := pinned.observe(ctx)
		if err != nil || vg.state == "absent" || thinPoolRetirementArtifact(vg, request) != plan.ArtifactSHA256 {
			return thinPoolRetireObservation{}, vg, errors.Join(ErrConflict, err)
		}
		rows, err := pinned.thinReport(ctx)
		if err != nil {
			return thinPoolRetireObservation{}, vg, err
		}
		current, err := observeThinPoolRetirement(vg, rows, intent)
		if err != nil || current.state != "retired" && current.request != request {
			return thinPoolRetireObservation{}, vg, errors.Join(ErrConflict, err)
		}
		if current.state == "retired" {
			for _, lv := range rows {
				if lv.UUID == request.DataUUID || lv.UUID == request.MetadataUUID {
					return thinPoolRetireObservation{}, vg, ErrConflict
				}
			}
		}
		return current, vg, nil
	}
	current, before, err := inspect(ctx)
	if err != nil {
		return "", false, operationError("host_pool_retire_precondition", err)
	}
	if !execute {
		if current.state == "retired" {
			return thinPoolRetired, false, nil
		}
		return "", false, nil
	}
	if current.state != "ready" || before.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_pool_retire_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_pool_retire_authorization", err)
	}
	current, latest, err := inspect(ctx)
	if err != nil || current.state != "ready" || latest.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_pool_retire_precondition", errors.Join(ErrConflict, err))
	}
	for _, device := range pinned.devices {
		if _, _, err := device.geometry(); err != nil {
			return "", false, operationError("host_pool_retire_device", err)
		}
	}
	sent, err = removeInactiveThinPool(ctx, pinned.config, group.UUID, latest.sequence, request.UUID)
	if err != nil {
		return "", sent, operationError("host_pool_retire_write", err)
	}
	actual, _, err := inspect(context.WithoutCancel(ctx))
	if err != nil || actual.state != "retired" {
		return "", true, operationError("host_pool_retire_readback", errors.Join(ErrConflict, err))
	}
	return thinPoolRetired, true, nil
}

func removeInactiveThinPool(ctx context.Context, config managedLogicalGrowth, groupUUID, sequence, poolUUID string) (bool, error) {
	selector := fmt.Sprintf("vg_uuid=%s && vg_seqno=%s && lv_uuid=%s && lv_kernel_major=-1 && lv_kernel_minor=-1",
		groupUUID, sequence, poolUUID)
	return executeLVM(ctx, config, "lvremove", "--config", "backup { backup=1 archive=1 }", "--select", selector)
}
