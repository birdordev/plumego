package commands

import (
	"errors"
	"time"

	"with-cloud-manager/app/models"
)

type evacuationCleanupEvidence struct {
	hostFenceTarget
	Version                int             `json:"version"`
	Generation             int64           `json:"generation"`
	VM                     string          `json:"vm_id"`
	Migration              string          `json:"migration_id"`
	InspectedAt            time.Time       `json:"inspected_at"`
	DomainAbsent           *bool           `json:"domain_absent"`
	AutostartRemoved       *bool           `json:"autostart_removed"`
	NetworkMappingsRemoved *bool           `json:"network_mappings_removed"`
	Raw                    releaseArtifact `json:"raw"`
}

type evacuationProofs struct {
	isolation []byte
	cleanup   evacuationCleanupEvidence
	refs      releaseProofRefs
}

func readEvacuationProofs(archive releaseArchive, p evacuationReleasePolicy, e signedEvacuationEvidence) (evacuationProofs, error) {
	var proof evacuationProofs
	for _, a := range []releaseArtifact{e.CheckpointRecord, e.FailureRecord, e.Isolation, e.RequestEvidence, e.RestoredData, e.Cleanup, e.Rollback} {
		if !proof.refs.add(a) || !archive.verify(a) {
			return proof, errors.New("evacuation release artifacts do not match distinct signed references")
		}
	}
	var verified bool
	proof.isolation, verified = archive.readVerifiedWithin(e.Isolation, maxReleaseEvidence)
	if !verified {
		return proof, errors.New("cannot read the structured evacuation isolation evidence")
	}
	cleanup, verified := archive.readVerifiedWithin(e.Cleanup, maxReleaseEvidence)
	if !verified || !models.DecodeUniqueJSONObject(cleanup, &proof.cleanup, true) ||
		proof.cleanup.Version != 1 || proof.cleanup.hostFenceTarget != (hostFenceTarget{p.Site, p.SourceHost, p.SourceUUID}) ||
		proof.cleanup.Generation != p.FenceGeneration || proof.cleanup.VM != p.VM || proof.cleanup.Migration != p.Migration ||
		proof.cleanup.DomainAbsent == nil || !*proof.cleanup.DomainAbsent || proof.cleanup.AutostartRemoved == nil ||
		!*proof.cleanup.AutostartRemoved || proof.cleanup.NetworkMappingsRemoved == nil || !*proof.cleanup.NetworkMappingsRemoved ||
		!proof.refs.add(proof.cleanup.Raw) || !archive.verify(proof.cleanup.Raw) {
		return proof, errors.New("invalid source cleanup evidence for the approved evacuation")
	}
	return proof, nil
}

type evacuationMeasurements struct {
	ObservedRPOMillis  int64     `json:"observed_rpo_ms"`
	ObservedRTOMillis  int64     `json:"observed_rto_ms"`
	FencePoweredOffAt  time.Time `json:"source_powered_off_at"`
	TargetRunningAt    time.Time `json:"target_running_at"`
	CleanupInspectedAt time.Time `json:"source_cleanup_inspected_at"`
}

func verifyEvacuationRelease(archive releaseArchive, p evacuationReleasePolicy, e signedEvacuationEvidence,
	r evacuationRecords, proof evacuationProofs) (evacuationMeasurements, error) {
	var summary evacuationMeasurements
	verify := func(a releaseArtifact) bool { return proof.refs.add(a) && archive.verify(a) }
	isolation, err := verifyHostIsolation(proof.isolation, proof.cleanup.hostFenceTarget,
		p.BMCSystemUUID, p.Networks, r.FenceRequest, r.FenceConfirmation, verify)
	if err != nil {
		return summary, err
	}
	if !hostFenceObservedBetween(proof.cleanup.InspectedAt, *r.Migration.ReviewedAt, *r.Migration.CleanupAt) {
		return summary, errors.New("source cleanup observation is outside the approved evacuation timeline")
	}
	rpo := ceilDurationMS(e.FailedAt.Sub(e.CheckpointAt))
	rto := ceilDurationMS(e.RestoredAt.Sub(e.FailedAt))
	if rpo > *p.MaxRPOMillis || rto > p.MaxRTOMillis {
		return summary, errors.New("observed KVM evacuation exceeds the approved recovery window")
	}
	return evacuationMeasurements{rpo, rto, isolation.OffAt, r.Running.OccurredAt, proof.cleanup.InspectedAt}, nil
}
