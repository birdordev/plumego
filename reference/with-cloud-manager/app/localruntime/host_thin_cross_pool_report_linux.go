package localruntime

import (
	"errors"
	"strconv"
	"strings"
)

type crossPoolObservation struct {
	manifest        crossPoolRestoreManifest
	source, target  thinLVReport
	state, artifact string
}

const crossPoolOwnerPrefix = "plm_copy_"
const crossPoolPendingPrefix = "plm_copy_pending_"
const crossPoolDonePrefix = "plm_copy_done_"

func inspectCrossPoolRestore(group volumeGroupObservation, destinationRows, sourceRows []thinLVReport, intent managedCrossPoolRestore) (crossPoolObservation, error) {
	current := crossPoolObservation{state: "blocked", manifest: crossPoolRestoreManifest{managedCrossPoolRestore: intent}}
	var targetPool thinLVReport
	for _, row := range destinationRows {
		switch row.Name {
		case intent.TargetPool:
			if targetPool.UUID != "" || row.UUID != intent.TargetPoolUUID || row.Segment != "thin-pool" {
				return current, ErrConflict
			}
			targetPool = row
		case intent.Name:
			if current.target.UUID != "" {
				return current, ErrConflict
			}
			current.target = row
		}
	}
	if targetPool.UUID == "" {
		return current, ErrConflict
	}
	var sourcePool thinLVReport
	if current.target.UUID == "" {
		for _, row := range sourceRows {
			switch row.Name {
			case intent.SourcePool:
				if sourcePool.UUID != "" || row.UUID != intent.SourcePoolUUID || row.Segment != "thin-pool" {
					return current, ErrConflict
				}
				sourcePool = row
			case intent.Source:
				if current.source.UUID != "" {
					return current, ErrConflict
				}
				current.source = row
			}
		}
	}
	sizeText := current.source.Size
	if current.target.UUID != "" {
		sizeText = current.target.Size
	}
	size, err := strconv.ParseInt(sizeText, 10, 64)
	if err != nil {
		return current, errors.Join(ErrConflict, err)
	}
	current.manifest.SizeBytes = size
	if !current.manifest.valid() {
		return current, ErrConflict
	}
	current.artifact = digest([]byte(group.artifact + "\x00" + current.manifest.sealed()))
	if current.target.UUID != "" {
		if !current.matchesTarget() {
			return current, nil
		}
		current.state = "incomplete"
		for _, tag := range strings.Split(current.target.Tags, ",") {
			if sha, found := strings.CutPrefix(tag, crossPoolDonePrefix); found && validSHA(sha) && current.completed(sha) {
				current.state = "complete"
				break
			}
		}
		return current, nil
	}
	from := current.source
	if sourcePool.UUID == "" || from.UUID != intent.SourceUUID || from.PoolUUID != intent.SourcePoolUUID ||
		from.Pool != intent.SourcePool || from.Segment != "thin" || len(from.Attributes) != 10 ||
		from.Attributes[4] != 'a' || from.Health != "" || !from.readOnlyRecoveryPoint() {
		return current, nil
	}
	fits, err := thinVolumeFits(destinationRows, targetPool, size)
	if err == nil && fits {
		current.state = "ready"
	}
	return current, err
}

func (o crossPoolObservation) matchesTarget() bool {
	return o.target.matchesThinVolume(managedThinVolume{Name: o.manifest.Name, Pool: o.manifest.TargetPool,
		PoolUUID: o.manifest.TargetPoolUUID, SizeBytes: o.manifest.SizeBytes}) &&
		len(o.target.Attributes) == 10 && o.target.Attributes[1] == 'w' && o.target.Attributes[9] == 'k' &&
		o.target.Health == "" && o.target.OriginUUID == "" && thinLVHasTag(o.target, crossPoolOwnerPrefix+o.artifact)
}

func (o crossPoolObservation) completed(sha string) bool {
	return o.matchesTarget() && thinLVHasTag(o.target, crossPoolPendingPrefix+sha) && thinLVHasTag(o.target, crossPoolDonePrefix+sha)
}

func thinLVHasTag(row thinLVReport, tag string) bool {
	return strings.Contains(","+row.Tags+",", ","+tag+",")
}
