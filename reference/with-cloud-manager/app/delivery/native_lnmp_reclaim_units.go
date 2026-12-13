package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func (j nativeReclaimJob) unitNames() [3]string {
	base := "plumego-lnmp-" + j.Site
	return [3]string{base + "-mysql.service", base + "-php.service", base + "-nginx.service"}
}

func (j nativeReclaimJob) checkUnitsStopped(ctx context.Context, units *os.Root, allowRemoved bool) error {
	for i, name := range j.unitNames() {
		body, exists, err := readLNMPInstalledFile(units, name)
		if err != nil || exists && sum([]byte(body)) != j.Units[i] {
			return fmt.Errorf("verify reclamation unit %s: %w", name, errors.Join(errNativeReclaim, err))
		}
		fields, err := lnmpUnitRuntimeFields(ctx, name)
		if err != nil || fields["ActiveState"] != "inactive" || fields["SubState"] != "dead" || fields["DropInPaths"] != "" {
			return fmt.Errorf("observe stopped unit %s: %w", name, errors.Join(errNativeReclaim, err))
		}
		fragment := filepath.Join(lnmpSystemUnitDirectory, name)
		if exists {
			if fields["FragmentPath"] != fragment || fields["LoadState"] != "loaded" ||
				fields["UnitFileState"] != "disabled" || fields["NeedDaemonReload"] != "no" {
				return errNativeReclaim
			}
		} else if !allowRemoved || !reclaimedUnitState(fields, fragment) {
			return errNativeReclaim
		}
	}
	return nil
}

func reclaimedUnitState(fields map[string]string, fragment string) bool {
	return fields["LoadState"] == "not-found" && fields["FragmentPath"] == "" && fields["UnitFileState"] == "" ||
		fields["LoadState"] == "loaded" && fields["FragmentPath"] == fragment &&
			(fields["UnitFileState"] == "" || fields["UnitFileState"] == "disabled")
}

func (j nativeReclaimJob) removeUnits(ctx context.Context, units *os.Root) error {
	if err := j.checkUnitsStopped(ctx, units, true); err != nil {
		return err
	}
	for i, name := range j.unitNames() {
		if err := ctx.Err(); err != nil {
			return err
		}
		body, exists, err := readLNMPInstalledFile(units, name)
		if err != nil || exists && sum([]byte(body)) != j.Units[i] {
			return errors.Join(errNativeReclaim, err)
		}
		if exists {
			if err := units.Remove(name); err != nil {
				return err
			}
		}
	}
	if err := syncWorkspaceFolder(units); err != nil {
		return err
	}
	if err := runLNMPSystemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	for _, name := range j.unitNames() {
		fields, err := lnmpUnitRuntimeFields(ctx, name)
		if err != nil || fields["LoadState"] != "not-found" || fields["ActiveState"] != "inactive" {
			return errors.Join(errNativeReclaim, err)
		}
	}
	return nil
}
