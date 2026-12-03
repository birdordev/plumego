package commands

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type sharedStorageHostResult struct {
	Host             string             `json:"host"`
	UUID             string             `json:"host_uuid"`
	PlacementID      string             `json:"placement_id"`
	Withdrawal       string             `json:"withdrawal"`
	WithdrawalMillis int64              `json:"withdrawal_ms"`
	RecoveryMillis   int64              `json:"recovery_ms"`
	BaselineReportAt time.Time          `json:"baseline_reported_at"`
	RecoveryReport   kvm.Host           `json:"recovery_report"`
	Probe            kvm.PlacementInput `json:"placement_probe"`
}

func verifySharedStorageCapacityTrail(p sharedStorageReleasePolicy, approved sharedStorageReleaseHost, trace sharedStorageTrialTrace,
	trial sharedStorageHostTrial, proof *sharedStorageProofs) (kvm.Host, kvm.Host, bool) {
	before, ok := readSharedStorageHostSnapshot(proof, trial.Before, approved, p)
	if !ok || !positiveSharedStorageCapacity(before) ||
		!hostFenceObservedBetween(*before.ReportedAt, p.From, trial.Before.At) ||
		trace.FailedAt.Sub(*before.ReportedAt) >= kvm.ReportFreshness {
		return before, kvm.Host{}, false
	}
	lastSequence := before.Sequence
	switch trial.Withdrawal {
	case "reported_zero":
		unavailable, ok := readSharedStorageHostSnapshot(proof, trial.Unavailable, approved, p)
		if !ok || !sameSharedStorageHost(before, unavailable) || unavailable.Capacity != (kvm.Capacity{}) ||
			unavailable.Sequence <= before.Sequence ||
			!hostFenceObservedBetween(*unavailable.ReportedAt, trace.FailedAt, trial.Unavailable.At) {
			return before, kvm.Host{}, false
		}
		lastSequence = unavailable.Sequence
	case "heartbeat_expired":
		if trial.Unavailable.At.Sub(*before.ReportedAt) < kvm.ReportFreshness ||
			!proof.verifySameBytes(trial.Unavailable.File, trial.Before.File.SHA256) {
			return before, kvm.Host{}, false
		}
	default:
		return before, kvm.Host{}, false
	}
	latest, ok := readSharedStorageHostSnapshot(proof, trial.Recovered, approved, p)
	if !ok || !sameSharedStorageHost(before, latest) || !positiveSharedStorageCapacity(latest) ||
		latest.Sequence <= lastSequence || !hostFenceObservedBetween(*latest.ReportedAt, trace.ReconnectedAt, trial.Recovered.At) ||
		trial.PlacementAt.Sub(*latest.ReportedAt) >= kvm.ReportFreshness {
		return before, latest, false
	}
	return before, latest, true
}

func readSharedStorageHostSnapshot(proof *sharedStorageProofs, observation sharedStorageObservedFile,
	approved sharedStorageReleaseHost, policy sharedStorageReleasePolicy) (kvm.Host, bool) {
	var h kvm.Host
	if !proof.refs.add(observation.File) {
		return h, false
	}
	raw, ok := proof.archive.readVerifiedWithin(observation.File, maxReleaseEvidence)
	if !ok || !models.DecodeUniqueJSONObject(raw, &h, true) {
		return h, false
	}
	return h, sharedStorageHostMatches(h, approved, policy) && !h.ReportedAt.After(observation.At)
}

func sharedStorageHostMatches(h kvm.Host, approved sharedStorageReleaseHost, p sharedStorageReleasePolicy) bool {
	return h.ID == approved.Host && h.UUID == approved.UUID && h.Generation == approved.Generation &&
		h.Revision > 0 && h.Sequence > 0 && h.Agent != "" && h.StoragePool == approved.LocalPool &&
		h.SharedStoragePool == p.Pool.ID && h.Site == p.Site && h.FenceState == "" && !h.Draining && h.ReportedAt != nil
}

func positiveSharedStorageCapacity(h kvm.Host) bool {
	return h.Capacity.VCPU > 0 && h.Capacity.MemoryMiB > 0 && h.Capacity.DiskMiB > 0
}

func sameSharedStorageHost(a, b kvm.Host) bool {
	return a.Revision == b.Revision && a.Agent == b.Agent
}

func verifySharedStorageLive(ctx context.Context, base *url.URL, token string, check *releaseRevisionTransport,
	p sharedStorageReleasePolicy, reports []sharedStorageHostResult) (kvm.SharedStorage, error) {
	args := func(command, id string) []string { return []string{command, p.Tenant, p.Project, p.Site, id} }
	pool, err := readKVMVerificationRecord[kvm.SharedStorage](ctx, base, token, check, args("get-shared-storage", p.Pool.ID))
	if err != nil {
		return pool, err
	}
	if pool.SharedStorageSpec != p.Pool || pool.RegisteredAt.IsZero() {
		return pool, errors.New("live KVM shared pool identity or capacity differs from the approved export")
	}
	for i, result := range reports {
		approved := p.Hosts[i]
		current, err := readKVMVerificationRecord[kvm.Host](ctx, base, token, check, args("get-host", approved.Host))
		if err != nil {
			return pool, err
		}
		previous := result.RecoveryReport
		if pool.RegisteredAt.After(result.BaselineReportAt) || !sharedStorageHostMatches(current, approved, p) ||
			!sameSharedStorageHost(previous, current) || !positiveSharedStorageCapacity(current) ||
			current.Sequence < previous.Sequence || current.ReportedAt.Before(*previous.ReportedAt) ||
			(current.Sequence == previous.Sequence && (!current.ReportedAt.Equal(*previous.ReportedAt) || current.Capacity != previous.Capacity)) {
			return pool, errors.New("live KVM host does not retain the approved recovery report and generation")
		}
		witness, err := readKVMVerificationRecord[kvm.Placement](ctx, base, token, check, args("get", result.PlacementID))
		if err != nil {
			return pool, err
		}
		if witness.ID != result.PlacementID || witness.Site != p.Site || witness.Host != approved.Host ||
			witness.Generation != approved.Generation || witness.SharedStoragePool != p.Pool.ID ||
			witness.StoragePool != approved.LocalPool || !slices.Contains(current.Networks, witness.Network) ||
			witness.State != "released" || witness.BootVolumeRetained || witness.EvacuationVM != "" ||
			witness.Capacity != result.Probe.Capacity || witness.Network != result.Probe.Network {
			return pool, errors.New("live KVM placement does not verify a released recovery witness")
		}
	}
	return pool, nil
}
