package localruntime

import (
	"errors"
	"strconv"
	"strings"
)

type thinSnapshotObservation struct {
	manifest thinSnapshotManifest
	existing thinLVReport
	artifact string
	state    string
}

func inspectThinSnapshot(vg volumeGroupObservation, rows []thinLVReport, intent managedThinSnapshot) (thinSnapshotObservation, error) {
	current := thinSnapshotObservation{state: "blocked", manifest: thinSnapshotManifest{managedThinSnapshot: intent}}
	var pool, origin thinLVReport
	for _, row := range rows {
		switch row.Name {
		case intent.Pool:
			if pool.UUID != "" || row.UUID != intent.PoolUUID || row.Segment != "thin-pool" {
				return current, ErrConflict
			}
			pool = row
		case intent.Origin:
			if origin.UUID != "" || row.UUID != intent.OriginUUID || row.Segment != "thin" ||
				row.PoolUUID != intent.PoolUUID || row.Pool != intent.Pool || row.Health != "" {
				return current, ErrConflict
			}
			origin = row
		case intent.Name:
			if current.existing.UUID != "" {
				return current, ErrConflict
			}
			current.existing = row
		}
	}
	if pool.UUID == "" || origin.UUID == "" || intent.Restore && !origin.readOnlyRecoveryPoint() {
		return current, ErrConflict
	}
	size, err := strconv.ParseInt(origin.Size, 10, 64)
	if err != nil {
		return current, errors.Join(ErrConflict, err)
	}
	current.manifest.SizeBytes = size
	if !current.manifest.valid() {
		return current, ErrConflict
	}
	if current.existing.UUID != "" {
		existingSize, err := strconv.ParseInt(current.existing.Size, 10, 64)
		observed := thinSnapshotManifest{managedThinSnapshot: intent, SizeBytes: existingSize}
		if err == nil && observed.valid() && current.existing.matchesThinSnapshot(intent) {
			current.manifest, current.state = observed, "present"
		}
	} else {
		fits, err := thinVolumeFits(rows, pool, size)
		if err != nil {
			return current, err
		}
		if fits {
			current.state = "ready"
		}
	}
	current.artifact = digest([]byte(vg.artifact + "\x00" + current.manifest.sealed()))
	return current, nil
}

func (r thinLVReport) matchesThinSnapshot(intent managedThinSnapshot) bool {
	return r.Segment == "thin" && r.Pool == intent.Pool && r.PoolUUID == intent.PoolUUID &&
		r.Origin == intent.Origin && r.OriginUUID == intent.OriginUUID &&
		len(r.Attributes) == 10 && (intent.Restore && r.Attributes[1] == 'w' || !intent.Restore && r.Attributes[1] == 'r')
}

func (r thinLVReport) readOnlyRecoveryPoint() bool {
	return len(r.Attributes) == 10 && r.Attributes[1] == 'r' &&
		(r.Origin == "" && r.OriginUUID == "" || validLabel.MatchString(r.Origin) && lvmUUID.MatchString(r.OriginUUID))
}

func (o thinSnapshotObservation) confirmsCreation(tag string) bool {
	row := o.existing
	return o.state == "present" && inactivePoolDevice(row) && row.Attributes[9] == 'k' &&
		row.Health == "" && strings.Contains(","+row.Tags+",", ","+tag+",")
}
