package localruntime

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"
)

func thinPoolEntry(card, generation, groupName string, group volumeGroupObservation, rows []thinLVReport, intent managedThinPool) HostThinPool {
	if intent.Retire {
		return thinPoolRetireEntry(card, generation, groupName, group, rows, intent)
	}
	unavailable := HostThinPool{State: "unavailable"}
	if intent.UUID != "" {
		current, err := inspectThinPool(group, rows, intent)
		if err != nil {
			return unavailable
		}
		return thinPoolGrowthEntry(card, generation, groupName, group, current, intent)
	}
	existing, err := findThinPoolCreationTarget(rows, intent.Name)
	if err != nil {
		return unavailable
	}
	if existing.UUID != "" {
		if !createdThinPoolMatches(group, rows, intent, existing, thinPoolOwnerTag(existing.GroupUUID, intent.Name)) {
			return unavailable
		}
		return HostThinPool{State: "current", UUID: existing.UUID, DataBytes: intent.DataBytes, MetadataBytes: intent.MetadataBytes}
	}
	entry := HostThinPool{State: "absent"}
	if thinPoolCreationFits(group, intent) {
		plan := OperationPlan{Kind: hostMountKind, Action: createThinPool, Target: groupName, Version: "lvm2",
			Resource: "linux-host:" + card, Generation: generation, ArtifactSHA256: thinPoolCreationArtifact(group, intent),
			BaselineSHA256: group.baseline, Manifest: intent.createManifest().sealed()}
		plan.SHA256 = plan.mountFingerprint()
		if plan.valid() {
			entry.Plan = &plan
		}
	}
	return entry
}

func findThinPoolCreationTarget(rows []thinLVReport, name string) (thinLVReport, error) {
	var found thinLVReport
	for _, row := range rows {
		if row.Name == name {
			if found.UUID != "" || row.Segment != "thin-pool" {
				return thinLVReport{}, ErrConflict
			}
			found = row
		}
	}
	return found, nil
}

func thinPoolCreationFits(group volumeGroupObservation, intent managedThinPool) bool {
	extent := group.manifest.ExtentBytes
	return (intent.DataBytes+2*intent.MetadataBytes)/extent <= group.freeExtents
}

func thinPoolCreationArtifact(group volumeGroupObservation, intent managedThinPool) string {
	return digest([]byte(group.artifact + "\x00" + intent.createManifest().sealed()))
}

func thinPoolOwnerTag(groupUUID, name string) string {
	return "plm_pool_" + digest([]byte(groupUUID+"\x00"+name))
}

func createdThinPoolMatches(group volumeGroupObservation, rows []thinLVReport, intent managedThinPool, existing thinLVReport, tag string) bool {
	if existing.UUID == "" || existing.Zero != "zero" || existing.ChunkSize != strconv.FormatInt(intent.ChunkBytes, 10) ||
		!strings.Contains(","+existing.Tags+",", ","+tag+",") {
		return false
	}
	intent.UUID = existing.UUID
	actual, err := inspectThinPool(group, rows, intent)
	return err == nil && actual.healthy && actual.data == intent.DataBytes &&
		actual.metadata == intent.MetadataBytes && actual.spare >= intent.MetadataBytes
}

func runThinPoolCreation(ctx context.Context, source linuxHostSource, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	group, found := source.volumeGroup(plan.Target)
	request, valid := parseThinPoolCreateManifest(plan.Manifest)
	if !found || !valid || !group.valid() {
		return "", false, operationError("host_pool_create_profile", ErrConflict)
	}
	var intent managedThinPool
	for _, pool := range group.ThinPools {
		if pool.UUID == "" && pool.createManifest() == request {
			intent = pool
			break
		}
	}
	if intent.Name == "" {
		return "", false, operationError("host_pool_create_profile", ErrConflict)
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return "", false, operationError("host_pool_create_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_pool_create_close", pinned.close())) }()
	if execute {
		for _, device := range pinned.devices {
			if err := lockGrowthDisk(ctx, device.file, syscall.LOCK_EX); err != nil {
				return "", false, operationError("host_pool_create_lock", err)
			}
		}
	}
	tag := "plm_" + plan.SHA256
	inspect := func(ctx context.Context) (existing, confirmed, authorizedBaseline bool, err error) {
		vg, err := pinned.observe(ctx)
		if err != nil || vg.state == "absent" || thinPoolCreationArtifact(vg, intent) != plan.ArtifactSHA256 {
			return false, false, false, errors.Join(ErrConflict, err)
		}
		rows, err := pinned.thinReport(ctx)
		if err != nil {
			return false, false, false, err
		}
		lv, err := findThinPoolCreationTarget(rows, intent.Name)
		if err != nil {
			return false, false, false, err
		}
		return lv.UUID != "", createdThinPoolMatches(vg, rows, intent, lv, tag),
			vg.baseline == plan.BaselineSHA256 && thinPoolCreationFits(vg, intent), nil
	}
	existing, confirmed, allowed, err := inspect(ctx)
	if err != nil {
		return "", false, operationError("host_pool_create_precondition", err)
	}
	if !execute {
		if confirmed {
			return thinPoolCreated, false, nil
		}
		return "", false, nil
	}
	if existing || !allowed {
		return "", false, operationError("host_pool_create_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_pool_create_authorization", err)
	}
	existing, _, allowed, err = inspect(ctx)
	if err != nil || existing || !allowed {
		return "", false, operationError("host_pool_create_precondition", errors.Join(ErrConflict, err))
	}
	for _, device := range pinned.devices {
		if _, _, err := device.geometry(); err != nil {
			return "", false, operationError("host_pool_create_device", err)
		}
	}
	sent, err = executeLVM(ctx, pinned.config, "lvcreate", "--config", "backup { backup=1 archive=1 }",
		"--type", "thin-pool", "--name", intent.Name, "--size", fmt.Sprintf("%db", intent.DataBytes),
		"--poolmetadatasize", fmt.Sprintf("%db", intent.MetadataBytes), "--chunksize", fmt.Sprintf("%db", intent.ChunkBytes),
		"--zero", "y", "--poolmetadataspare", "y", "--activate", "y",
		"--addtag", thinPoolOwnerTag(group.UUID, intent.Name), "--addtag", tag, group.Name)
	if err != nil {
		return "", sent, operationError("host_pool_create_write", err)
	}
	_, confirmed, _, err = inspect(context.WithoutCancel(ctx))
	if err != nil || !confirmed {
		return "", true, operationError("host_pool_create_readback", errors.Join(ErrConflict, err))
	}
	return thinPoolCreated, true, nil
}
