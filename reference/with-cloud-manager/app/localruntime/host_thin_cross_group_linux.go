package localruntime

import (
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"
)

func observeCrossPoolSource(ctx context.Context, source pinnedVolumeGroup) (volumeGroupObservation, []thinLVReport, error) {
	group, err := source.observe(ctx)
	if err != nil || group.state != "in-use" {
		return volumeGroupObservation{}, nil, errors.Join(ErrConflict, err)
	}
	rows, err := source.thinReport(ctx)
	return group, rows, err
}

func readCrossPoolSource(ctx context.Context, host linuxHostSource, intent managedCrossPoolRestore) (_ volumeGroupObservation, _ []thinLVReport, retErr error) {
	profile, valid := host.crossPoolSourceProfile(intent)
	if !valid {
		return volumeGroupObservation{}, nil, ErrConflict
	}
	pinned, err := pinVolumeGroup(profile)
	if err != nil {
		return volumeGroupObservation{}, nil, err
	}
	defer func() { retErr = errors.Join(retErr, pinned.close()) }()
	return observeCrossPoolSource(ctx, pinned)
}

func lockCrossPoolDevices(ctx context.Context, target, source pinnedVolumeGroup) error {
	devices := slices.Concat(target.devices, source.devices)
	slices.SortFunc(devices, func(a, b pinnedVolumeGroupPV) int { return strings.Compare(a.number, b.number) })
	for i := 1; i < len(devices); i++ {
		if devices[i-1].number == devices[i].number {
			return ErrConflict
		}
	}
	for _, device := range devices {
		if err := lockGrowthDisk(ctx, device.file, syscall.LOCK_EX); err != nil {
			return err
		}
	}
	return nil
}

func crossPoolBaseline(destination, source volumeGroupObservation) string {
	if source.baseline == "" {
		return destination.baseline
	}
	return digest([]byte(destination.baseline + "\x00" + source.baseline))
}
