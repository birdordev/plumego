package localruntime

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

func (p pinnedVolumeGroup) crossPoolRestorePlans(ctx context.Context, host linuxHostSource, generation string, group volumeGroupObservation, rows []thinLVReport, reportErr error) map[string]HostCrossPoolRestore {
	if len(p.group.CrossPoolRestores) == 0 {
		return nil
	}
	items := make(map[string]HostCrossPoolRestore, len(p.group.CrossPoolRestores))
	for _, intent := range p.group.CrossPoolRestores {
		entry := HostCrossPoolRestore{State: "unavailable", Source: intent.Source, SourceGroup: intent.SourceGroup,
			SourcePool: intent.SourcePool, TargetPool: intent.TargetPool}
		if reportErr == nil {
			var sourceGroup volumeGroupObservation
			sourceRows := rows
			var sourceErr error
			if intent.SourceGroup != "" && !slices.ContainsFunc(rows, func(row thinLVReport) bool { return row.Name == intent.Name }) {
				sourceGroup, sourceRows, sourceErr = readCrossPoolSource(ctx, host, intent)
			}
			current, err := inspectCrossPoolRestore(group, rows, sourceRows, intent)
			err = errors.Join(err, sourceErr)
			if err == nil {
				entry.State, entry.SizeBytes = current.state, current.manifest.SizeBytes
				if current.state == "ready" {
					plan := OperationPlan{Kind: hostMountKind, Action: restoreThinCrossPool, Target: p.group.Name, Version: "lvm2",
						Resource: "linux-host:" + host.SystemUUID, Generation: generation, ArtifactSHA256: current.artifact,
						BaselineSHA256: crossPoolBaseline(group, sourceGroup), Manifest: current.manifest.sealed()}
					plan.SHA256 = plan.mountFingerprint()
					entry.Plan = &plan
				}
			}
		}
		items[intent.Name] = entry
	}
	return items
}

func runThinCrossPoolRestore(ctx context.Context, source linuxHostSource, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	group, found := source.volumeGroup(plan.Target)
	request, valid := parseCrossPoolRestoreManifest(plan.Manifest)
	if !found || !valid || !group.valid() {
		return "", false, operationError("host_cross_pool_profile", ErrConflict)
	}
	var intent managedCrossPoolRestore
	for _, item := range group.CrossPoolRestores {
		if item == request.managedCrossPoolRestore {
			intent = item
			break
		}
	}
	if intent.Name == "" {
		return "", false, operationError("host_cross_pool_profile", ErrConflict)
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return "", false, operationError("host_cross_pool_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_cross_pool_close", pinned.close())) }()
	var from pinnedVolumeGroup
	if execute {
		if intent.SourceGroup != "" {
			profile, valid := source.crossPoolSourceProfile(intent)
			if !valid {
				return "", false, operationError("host_cross_pool_source_profile", ErrConflict)
			}
			from, err = pinVolumeGroup(profile)
			if err != nil {
				return "", false, operationError("host_cross_pool_source_device", err)
			}
			defer func() { retErr = errors.Join(retErr, operationError("host_cross_pool_source_close", from.close())) }()
		}
		if err := lockCrossPoolDevices(ctx, pinned, from); err != nil {
			return "", false, operationError("host_cross_pool_lock", err)
		}
	}
	inspect := func(ctx context.Context, verifySource bool) (crossPoolObservation, string, error) {
		vg, err := pinned.observe(ctx)
		if err != nil || vg.state != "in-use" {
			return crossPoolObservation{}, "", errors.Join(ErrConflict, err)
		}
		rows, err := pinned.thinReport(ctx)
		if err != nil {
			return crossPoolObservation{}, "", err
		}
		var sourceVG volumeGroupObservation
		sourceRows := rows
		if intent.SourceGroup != "" {
			sourceRows = nil
			if verifySource {
				sourceVG, sourceRows, err = observeCrossPoolSource(ctx, from)
				if err != nil {
					return crossPoolObservation{}, "", err
				}
			} else if !slices.ContainsFunc(rows, func(row thinLVReport) bool { return row.Name == intent.Name }) {
				return crossPoolObservation{}, "", nil
			}
		}
		current, err := inspectCrossPoolRestore(vg, rows, sourceRows, intent)
		if err != nil || current.artifact != plan.ArtifactSHA256 || current.manifest != request {
			return crossPoolObservation{}, "", errors.Join(ErrConflict, err)
		}
		return current, crossPoolBaseline(vg, sourceVG), nil
	}
	current, baseline, err := inspect(ctx, execute)
	if err != nil {
		return "", false, operationError("host_cross_pool_precondition", err)
	}
	if !execute {
		if current.completed(plan.SHA256) {
			return thinCrossPoolRestored, false, nil
		}
		return "", false, nil
	}
	if current.state != "ready" || baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_cross_pool_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_cross_pool_authorization", err)
	}
	current, baseline, err = inspect(ctx, true)
	if err != nil || current.state != "ready" || baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_cross_pool_precondition", errors.Join(ErrConflict, err))
	}
	for _, device := range pinned.devices {
		if _, _, err := device.geometry(); err != nil {
			return "", false, operationError("host_cross_pool_device", err)
		}
	}
	sourceGroup := group.Name
	if intent.SourceGroup != "" {
		sourceGroup = intent.SourceGroup
	}
	sourceFile, err := openCrossPoolDevice(sourceGroup, current.source, request.SizeBytes, false)
	if err != nil {
		return "", false, operationError("host_cross_pool_source", err)
	}
	defer func() {
		retErr = errors.Join(retErr, operationError("host_cross_pool_source_close", sourceFile.Close()))
	}()
	pending := crossPoolPendingPrefix + plan.SHA256
	sent, err = executeLVM(ctx, pinned.config, "lvcreate", "--config", "backup { backup=1 archive=1 }",
		"--type", "thin", "--thinpool", group.Name+"/"+intent.TargetPool, "--name", intent.Name,
		"--virtualsize", fmt.Sprintf("%db", request.SizeBytes), "--activate", "n", "--setactivationskip", "y",
		"--addtag", crossPoolOwnerPrefix+plan.ArtifactSHA256, "--addtag", pending)
	if err != nil {
		return "", sent, operationError("host_cross_pool_create", err)
	}
	created, _, err := inspect(ctx, false)
	if err != nil || !created.matchesTarget() || !inactivePoolDevice(created.target) || !thinLVHasTag(created.target, pending) {
		return "", true, operationError("host_cross_pool_create_readback", errors.Join(ErrConflict, err))
	}
	selector := "vg_uuid=" + group.UUID + " && lv_uuid=" + created.target.UUID + " && lv_tags=" + pending
	activated := true
	deactivate := func() error {
		_, err := executeLVM(context.WithoutCancel(ctx), pinned.config, "lvchange", "--activate", "n", "--select", selector)
		return err
	}
	defer func() {
		if activated {
			retErr = errors.Join(retErr, operationError("host_cross_pool_deactivate", deactivate()))
		}
	}()
	if _, err := executeLVM(ctx, pinned.config, "lvchange", "--activate", "y", "--ignoreactivationskip", "--select", selector); err != nil {
		return "", true, operationError("host_cross_pool_activate", err)
	}
	active, _, err := inspect(ctx, false)
	if err != nil || !active.matchesTarget() || active.target.UUID != created.target.UUID || !thinLVHasTag(active.target, pending) {
		return "", true, operationError("host_cross_pool_target", errors.Join(ErrConflict, err))
	}
	targetFile, err := openCrossPoolDevice(group.Name, active.target, request.SizeBytes, true)
	if err != nil {
		return "", true, operationError("host_cross_pool_target", err)
	}
	if err := errors.Join(copyAndVerifyThinBlocks(ctx, sourceFile, targetFile, request.SizeBytes), targetFile.Close()); err != nil {
		return "", true, operationError("host_cross_pool_copy", err)
	}
	if err := deactivate(); err != nil {
		return "", true, operationError("host_cross_pool_deactivate", err)
	}
	activated = false
	closed, _, err := inspect(ctx, false)
	if err != nil || closed.target.UUID != created.target.UUID || !inactivePoolDevice(closed.target) ||
		!closed.matchesTarget() || !thinLVHasTag(closed.target, pending) {
		return "", true, operationError("host_cross_pool_target", errors.Join(ErrConflict, err))
	}
	if _, err := executeLVM(ctx, pinned.config, "lvchange", "--addtag", crossPoolDonePrefix+plan.SHA256, "--select", selector); err != nil {
		return "", true, operationError("host_cross_pool_complete", err)
	}
	actual, _, err := inspect(context.WithoutCancel(ctx), false)
	if err != nil || !inactivePoolDevice(actual.target) || !actual.completed(plan.SHA256) {
		return "", true, operationError("host_cross_pool_readback", errors.Join(ErrConflict, err))
	}
	return thinCrossPoolRestored, true, nil
}
