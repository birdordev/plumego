package localruntime

import (
	"context"
	"errors"
	"fmt"
	"syscall"
)

func (p pinnedVolumeGroup) thinPoolPlans(card, generation string, group volumeGroupObservation, rows []thinLVReport, reportErr error) map[string]HostThinPool {
	if len(p.group.ThinPools) == 0 {
		return nil
	}
	pools := make(map[string]HostThinPool, len(p.group.ThinPools))
	for _, intent := range p.group.ThinPools {
		entry := HostThinPool{State: "unavailable"}
		if reportErr == nil {
			current, err := inspectThinPool(group, rows, intent)
			if err == nil {
				entry = thinPoolGrowthEntry(card, generation, p.group.Name, group, current, intent)
			}
		}
		pools[intent.Name] = entry
	}
	return pools
}

func thinPoolGrowthEntry(card, generation, groupName string, group volumeGroupObservation, current thinPoolObservation, intent managedThinPool) HostThinPool {
	entry := HostThinPool{State: "blocked", DataBytes: current.data, MetadataBytes: current.metadata}
	if current.data == intent.DataBytes && current.metadata == intent.MetadataBytes && current.healthy {
		entry.State = "current"
		return entry
	}
	request := thinPoolGrowthManifest{Pool: intent.Name, DataBefore: current.data, DataTarget: intent.DataBytes,
		MetadataBefore: current.metadata, MetadataTarget: intent.MetadataBytes}
	raw := request.sealed()
	if _, valid := parseThinPoolGrowthManifest(raw); !valid || !current.hasGrowthSpace(request, group) {
		return entry
	}
	plan := OperationPlan{Kind: hostMountKind, Action: growThinPool, Target: groupName, Version: "lvm2",
		Resource: "linux-host:" + card, Generation: generation, ArtifactSHA256: current.artifact, BaselineSHA256: group.baseline,
		Manifest: raw}
	plan.SHA256 = plan.mountFingerprint()
	entry.State, entry.Plan = "ready", &plan
	return entry
}

func runThinPoolGrowth(ctx context.Context, source linuxHostSource, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	group, found := source.volumeGroup(plan.Target)
	request, valid := parseThinPoolGrowthManifest(plan.Manifest)
	if !found || !valid || !group.valid() {
		return "", false, operationError("host_pool_profile", ErrConflict)
	}
	var intent managedThinPool
	for _, pool := range group.ThinPools {
		if pool.Name == request.Pool && pool.DataBytes == request.DataTarget && pool.MetadataBytes == request.MetadataTarget {
			intent = pool
			break
		}
	}
	if intent.Name == "" {
		return "", false, operationError("host_pool_profile", ErrConflict)
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return "", false, operationError("host_pool_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_pool_close", pinned.close())) }()
	if execute {
		for _, device := range pinned.devices {
			if err := lockGrowthDisk(ctx, device.file, syscall.LOCK_EX); err != nil {
				return "", false, operationError("host_pool_lock", err)
			}
		}
	}
	inspect := func(ctx context.Context) (thinPoolObservation, volumeGroupObservation, error) {
		group, err := pinned.observe(ctx)
		if err != nil || group.state != "in-use" {
			return thinPoolObservation{}, group, errors.Join(ErrConflict, err)
		}
		rows, err := pinned.thinReport(ctx)
		if err != nil {
			return thinPoolObservation{}, group, err
		}
		pool, err := inspectThinPool(group, rows, intent)
		if err != nil || pool.artifact != plan.ArtifactSHA256 {
			return thinPoolObservation{}, group, errors.Join(ErrConflict, err)
		}
		return pool, group, nil
	}
	atTarget := func(pool thinPoolObservation) bool {
		return pool.healthy && pool.data == request.DataTarget && pool.metadata == request.MetadataTarget
	}
	current, liveGroup, err := inspect(ctx)
	if err != nil {
		return "", false, operationError("host_pool_precondition", err)
	}
	if !execute {
		if atTarget(current) {
			return thinPoolGrown, false, nil
		}
		return "", false, nil
	}
	if !current.hasGrowthSpace(request, liveGroup) || liveGroup.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_pool_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_pool_authorization", err)
	}
	current, liveGroup, err = inspect(ctx)
	if err != nil || !current.hasGrowthSpace(request, liveGroup) || liveGroup.baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_pool_precondition", errors.Join(ErrConflict, err))
	}
	for _, device := range pinned.devices {
		if _, _, err := device.geometry(); err != nil {
			return "", false, operationError("host_pool_device", err)
		}
	}
	args := []string{"--config", "backup { backup=1 archive=1 }", "--poolmetadatasize", fmt.Sprintf("%db", request.MetadataTarget)}
	if request.DataTarget != request.DataBefore {
		args = append(args, "--size", fmt.Sprintf("%db", request.DataTarget))
	}
	sent, err = executeLVM(ctx, pinned.config, "lvextend", append(args, group.Name+"/"+intent.Name)...)
	if err != nil {
		return "", sent, operationError("host_pool_write", err)
	}
	actual, _, err := inspect(context.WithoutCancel(ctx))
	if err != nil || !atTarget(actual) {
		return "", true, operationError("host_pool_readback", errors.Join(ErrConflict, err))
	}
	return thinPoolGrown, true, nil
}
