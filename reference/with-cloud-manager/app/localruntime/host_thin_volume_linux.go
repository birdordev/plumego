package localruntime

import (
	"context"
	"errors"
	"fmt"
	"syscall"
)

func (p pinnedVolumeGroup) thinVolumePlans(ctx context.Context, card, generation string, group volumeGroupObservation) map[string]HostThinVolume {
	if len(p.group.ThinVolumes) == 0 {
		return nil
	}
	volumes := make(map[string]HostThinVolume, len(p.group.ThinVolumes))
	rows, reportErr := p.thinReport(ctx)
	for _, intent := range p.group.ThinVolumes {
		entry := HostThinVolume{State: "unavailable", Pool: intent.Pool, SizeBytes: intent.SizeBytes}
		if reportErr == nil {
			current, err := inspectThinVolume(group, rows, intent)
			if err == nil {
				entry.State = current.state
				if entry.State == "ready" {
					plan := OperationPlan{Kind: hostMountKind, Action: createThinVolume, Target: p.group.Name, Version: "lvm2",
						Resource: "linux-host:" + card, Generation: generation,
						ArtifactSHA256: current.artifact, BaselineSHA256: group.baseline, Manifest: intent.manifest().sealed()}
					plan.SHA256 = plan.mountFingerprint()
					entry.Plan = &plan
				}
			}
		}
		volumes[intent.Name] = entry
	}
	return volumes
}

func runThinVolumeOperation(ctx context.Context, source linuxHostSource, plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	group, found := source.volumeGroup(plan.Target)
	intent, valid := parseThinVolumeManifest(plan.Manifest)
	if !found || !valid || !group.valid() || !lvmUUID.MatchString(group.UUID) {
		return "", false, operationError("host_thin_profile", ErrConflict)
	}
	var volume managedThinVolume
	for _, candidate := range group.ThinVolumes {
		if candidate.manifest() == intent {
			volume = candidate
			break
		}
	}
	if volume.Name == "" {
		return "", false, operationError("host_thin_profile", ErrConflict)
	}
	pinned, err := pinVolumeGroup(group)
	if err != nil {
		return "", false, operationError("host_thin_device", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_thin_close", pinned.close())) }()
	if execute {
		for _, device := range pinned.devices {
			if err := lockGrowthDisk(ctx, device.file, syscall.LOCK_EX); err != nil {
				return "", false, operationError("host_thin_lock", err)
			}
		}
	}
	inspect := func(ctx context.Context) (thinVolumeObservation, string, error) {
		group, err := pinned.observe(ctx)
		if err != nil || group.state == "absent" {
			return thinVolumeObservation{}, "", errors.Join(ErrConflict, err)
		}
		rows, err := pinned.thinReport(ctx)
		if err != nil {
			return thinVolumeObservation{}, "", err
		}
		current, err := inspectThinVolume(group, rows, volume)
		if err != nil || current.artifact != plan.ArtifactSHA256 {
			return thinVolumeObservation{}, "", errors.Join(ErrConflict, err)
		}
		return current, group.baseline, nil
	}
	tag := "plm_" + plan.SHA256
	current, baseline, err := inspect(ctx)
	if err != nil {
		return "", false, operationError("host_thin_precondition", err)
	}
	if !execute {
		if current.existing.confirmsThinCreation(volume, tag) {
			return thinVolumeCreated, false, nil
		}
		return "", false, nil
	}
	if current.state != "ready" || baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_thin_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_thin_authorization", err)
	}
	current, baseline, err = inspect(ctx)
	if err != nil || current.state != "ready" || baseline != plan.BaselineSHA256 {
		return "", false, operationError("host_thin_precondition", errors.Join(ErrConflict, err))
	}
	for _, device := range pinned.devices {
		if _, _, err := device.geometry(); err != nil {
			return "", false, operationError("host_thin_device", err)
		}
	}
	sent, err = executeLVM(ctx, pinned.config, "lvcreate", "--config", "backup { backup=1 archive=1 }",
		"--type", "thin", "--thinpool", group.Name+"/"+volume.Pool, "--name", volume.Name,
		"--virtualsize", fmt.Sprintf("%db", volume.SizeBytes), "--activate", "n", "--setactivationskip", "y", "--addtag", tag)
	if err != nil {
		return "", sent, operationError("host_thin_write", err)
	}
	actual, _, err := inspect(context.WithoutCancel(ctx))
	if err != nil || !actual.existing.confirmsThinCreation(volume, tag) {
		return "", true, operationError("host_thin_readback", errors.Join(ErrConflict, err))
	}
	return thinVolumeCreated, true, nil
}
