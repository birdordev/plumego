package commands

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/birdordev/plumego/contract"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type sharedStorageObservedFile struct {
	At   time.Time       `json:"at"`
	File releaseArtifact `json:"file"`
}

type sharedStorageHostTrial struct {
	Host        string                    `json:"host"`
	Before      sharedStorageObservedFile `json:"before"`
	Unavailable sharedStorageObservedFile `json:"unavailable"`
	Withdrawal  string                    `json:"withdrawal"`
	Rejected    sharedStorageObservedFile `json:"rejected"`
	Recovered   sharedStorageObservedFile `json:"recovered"`
	MountInfo   sharedStorageObservedFile `json:"mountinfo"`
	Readback    sharedStorageObservedFile `json:"readback"`
	Placement   string                    `json:"placement_id"`
	PlacementAt time.Time                 `json:"placement_at"`
}

type sharedStorageLockStep struct {
	sharedStorageObservedFile
	Host    string `json:"host"`
	Action  string `json:"action"`
	Outcome string `json:"outcome"`
	Witness string `json:"witness"`
}

type sharedStorageTrialTrace struct {
	Version       int                       `json:"version"`
	Trial         string                    `json:"trial_id"`
	FailedAt      time.Time                 `json:"fault_at"`
	ReconnectedAt time.Time                 `json:"reconnected_at"`
	FaultLog      releaseArtifact           `json:"fault_log"`
	DataBefore    sharedStorageObservedFile `json:"data_before"`
	WitnessFormat string                    `json:"witness_format,omitempty"`
	CheckpointLog *releaseArtifact          `json:"checkpoint_log,omitempty"`
	Hosts         []sharedStorageHostTrial  `json:"hosts"`
	Locks         []sharedStorageLockStep   `json:"locks"`
}

type sharedStorageProofs struct {
	archive releaseArchive
	refs    releaseProofRefs
}

func (p *sharedStorageProofs) verify(a releaseArtifact) bool {
	return p.refs.add(a) && p.archive.verify(a)
}

// verifySameBytes 仅允许需要证明相同内容的材料共用摘要，原件路径仍须独立。
func (p *sharedStorageProofs) verifySameBytes(a releaseArtifact, expected string) bool {
	if !a.valid() || a.SHA256 != expected || !p.refs.digests[expected] || p.refs.paths[a.Path] || !p.archive.verify(a) {
		return false
	}
	p.refs.paths[a.Path] = true
	return true
}

func verifySharedStorageTrace(archive releaseArchive, policy sharedStorageReleasePolicy,
	signed signedSharedStorageRelease) ([]sharedStorageHostResult, error) {
	proof := sharedStorageProofs{archive: archive}
	if !proof.refs.add(signed.Trace) || !proof.verify(signed.Rollback) {
		return nil, errors.New("invalid or repeated shared storage release artifacts")
	}
	raw, ok := archive.readVerifiedWithin(signed.Trace, maxReleaseEvidence)
	var trace sharedStorageTrialTrace
	if !ok || !models.DecodeUniqueJSONObject(raw, &trace, true) || trace.Version != 1 || trace.Trial != policy.Trial ||
		!hostFenceObservedBetween(trace.FailedAt, policy.From, policy.Until) || !trace.ReconnectedAt.After(trace.FailedAt) ||
		!trace.ReconnectedAt.Before(policy.Until) || !hostFenceObservedBetween(trace.DataBefore.At, policy.From, trace.FailedAt) ||
		!trace.DataBefore.At.Before(trace.FailedAt) || !proof.verify(trace.FaultLog) ||
		trace.DataBefore.File.SHA256 != policy.DataSHA256 || !proof.verify(trace.DataBefore.File) ||
		len(trace.Hosts) != len(policy.Hosts) || trace.Hosts[0].Placement == trace.Hosts[1].Placement {
		return nil, errors.New("shared storage trace does not match the approved drill or durable checkpoint")
	}
	if !verifySharedStorageLocks(policy, trace, &proof) || trace.DataBefore.At.Before(trace.Locks[0].At) ||
		!verifySharedStorageCheckpoint(policy, trace, &proof) {
		return nil, errors.New("shared storage lock trace does not prove cross-host exclusion and handoff")
	}
	results := make([]sharedStorageHostResult, len(policy.Hosts))
	for i, host := range trace.Hosts {
		result, err := verifySharedStorageHostTrial(policy, policy.Hosts[i], trace, host, &proof)
		if err != nil {
			return nil, err
		}
		results[i] = result
	}
	return results, nil
}

func verifySharedStorageHostTrial(policy sharedStorageReleasePolicy, approved sharedStorageReleaseHost, trace sharedStorageTrialTrace,
	trial sharedStorageHostTrial, proof *sharedStorageProofs) (sharedStorageHostResult, error) {
	var result sharedStorageHostResult
	if trial.Host != approved.Host || !releaseIdentifier(trial.Placement) ||
		!hostFenceObservedBetween(trial.Before.At, policy.From, trace.FailedAt) || !trial.Before.At.Before(trace.FailedAt) ||
		!hostFenceObservedBetween(trial.Unavailable.At, trace.FailedAt, trace.ReconnectedAt) || !trial.Unavailable.At.Before(trace.ReconnectedAt) ||
		!hostFenceObservedBetween(trial.Rejected.At, trial.Unavailable.At, trace.ReconnectedAt) || !trial.Rejected.At.Before(trace.ReconnectedAt) ||
		!hostFenceObservedBetween(trial.Recovered.At, trace.ReconnectedAt, policy.Until) ||
		!hostFenceObservedBetween(trial.MountInfo.At, trace.ReconnectedAt, policy.Until) ||
		!hostFenceObservedBetween(trial.Readback.At, trial.MountInfo.At, policy.Until) ||
		trial.Readback.At.Before(trace.Locks[5].At) ||
		!hostFenceObservedBetween(trial.PlacementAt, trial.Recovered.At, policy.Until) {
		return result, errors.New("shared storage host observations do not cover withdrawal and restored placement")
	}
	if !proof.refs.add(trial.MountInfo.File) {
		return result, errors.New("shared storage mount evidence is repeated or invalid")
	}
	mount, ok := proof.archive.readVerifiedWithin(trial.MountInfo.File, maxReleaseArtifact)
	if !ok || kvmapp.VerifyKVMSharedStorageMount(mount, approved.Mount, policy.Pool.SharedStorageSource) != nil ||
		!proof.verifySameBytes(trial.Readback.File, policy.DataSHA256) {
		return result, errors.New("shared storage mount or durable readback does not match the approved export")
	}
	baseline, latest, ok := verifySharedStorageCapacityTrail(policy, approved, trace, trial, proof)
	if !ok {
		return result, errors.New("shared storage capacity trail does not prove withdrawal and a fresh recovery report")
	}
	request, ok := verifySharedStorageRejection(policy, approved, trial, proof)
	if !ok || !sharedStorageProbeFits(request, baseline) || !sharedStorageProbeFits(request, latest) {
		return result, errors.New("shared storage rejection does not match the approved placement probe")
	}
	withdrawal := ceilDurationMS(trial.Rejected.At.Sub(trace.FailedAt))
	recoveredAt := trial.PlacementAt
	if trial.Readback.At.After(recoveredAt) {
		recoveredAt = trial.Readback.At
	}
	recovery := ceilDurationMS(recoveredAt.Sub(trace.ReconnectedAt))
	if withdrawal > policy.MaxWithdrawalMillis || recovery > policy.MaxRecoveryMillis {
		return result, errors.New("observed shared storage recovery exceeds the approved time limits")
	}
	return sharedStorageHostResult{Host: approved.Host, UUID: approved.UUID, PlacementID: trial.Placement,
		Withdrawal: trial.Withdrawal, WithdrawalMillis: withdrawal, RecoveryMillis: recovery,
		BaselineReportAt: *baseline.ReportedAt, RecoveryReport: latest, Probe: request}, nil
}

func sharedStorageProbeFits(request kvm.PlacementInput, reported kvm.Host) bool {
	return slices.Contains(reported.Networks, request.Network) && request.VCPU <= reported.Capacity.VCPU &&
		request.MemoryMiB <= reported.Capacity.MemoryMiB && request.DiskMiB <= reported.Capacity.DiskMiB
}

func verifySharedStorageRejection(policy sharedStorageReleasePolicy, approved sharedStorageReleaseHost,
	trial sharedStorageHostTrial, proof *sharedStorageProofs) (kvm.PlacementInput, bool) {
	var rejected struct {
		Status   int                `json:"status"`
		Request  kvm.PlacementInput `json:"request"`
		Response struct {
			Error struct {
				Code     string                 `json:"code"`
				Message  string                 `json:"message"`
				Category contract.ErrorCategory `json:"category"`
				Type     contract.ErrorType     `json:"type"`
				Details  map[string]any         `json:"details,omitempty"`
			} `json:"error"`
			RequestID string `json:"request_id,omitempty"`
		} `json:"response"`
	}
	if !proof.refs.add(trial.Rejected.File) {
		return rejected.Request, false
	}
	raw, ok := proof.archive.readVerifiedWithin(trial.Rejected.File, maxReleaseEvidence)
	if !ok || !models.DecodeUniqueJSONObject(raw, &rejected, true) || rejected.Status != http.StatusConflict ||
		rejected.Response.Error.Code != contract.CodeConflict || rejected.Response.Error.Type != contract.TypeConflict {
		return rejected.Request, false
	}
	r := rejected.Request
	return r, r.RequiredHost == approved.Host && r.SharedStoragePool == policy.Pool.ID && r.StoragePool == approved.LocalPool &&
		r.DiskMiB == policy.WitnessDiskMiB && r.VCPU > 0 && r.MemoryMiB > 0 && r.GPU == 0 && r.GPUModel == "" &&
		releaseIdentifier(r.Network) && r.IPv4 == "" && r.EvacuationVM == "" && r.Group == nil &&
		r.FailureDomain == "" && r.ExcludedFailureDomain == "" && r.TTLSeconds > 0
}

func verifySharedStorageLocks(p sharedStorageReleasePolicy, trace sharedStorageTrialTrace, proof *sharedStorageProofs) bool {
	if trace.WitnessFormat != "" && trace.WitnessFormat != kvm.StorageWitnessFormat {
		return false
	}
	holder, other := p.Hosts[0].Host, p.Hosts[1].Host
	expected := []struct{ host, action, outcome string }{
		{holder, "acquire", "acquired"},
		{other, "contend", "blocked"},
		{other, "contend", "blocked"},
		{holder, "release", "released"},
		{other, "acquire", "acquired"},
		{holder, "contend", "blocked"},
		{other, "release", "released"},
	}
	if len(trace.Locks) != len(expected) {
		return false
	}
	last := p.From
	for i, step := range trace.Locks {
		want := expected[i]
		if step.Host != want.host || step.Action != want.action || step.Outcome != want.outcome || step.Witness != p.Trial+".lock" ||
			!step.At.After(last) || step.At.After(p.Until) {
			return false
		}
		if i < 2 && !step.At.Before(trace.FailedAt) || i >= 2 && step.At.Before(trace.ReconnectedAt) {
			return false
		}
		if trace.WitnessFormat == kvm.StorageWitnessFormat {
			host := p.Hosts[0]
			if step.Host == p.Hosts[1].Host {
				host = p.Hosts[1]
			}
			if !verifyStorageWitnessObservation(proof, step.sharedStorageObservedFile, p, host, step.Action, step.Outcome, "") {
				return false
			}
		} else if !proof.verify(step.File) {
			return false
		}
		last = step.At
	}
	return ceilDurationMS(trace.Locks[5].At.Sub(trace.ReconnectedAt)) <= p.MaxRecoveryMillis
}

func verifySharedStorageCheckpoint(p sharedStorageReleasePolicy, trace sharedStorageTrialTrace, proof *sharedStorageProofs) bool {
	if trace.WitnessFormat == "" {
		return trace.CheckpointLog == nil
	}
	return trace.CheckpointLog != nil && verifyStorageWitnessObservation(proof,
		sharedStorageObservedFile{At: trace.DataBefore.At, File: *trace.CheckpointLog}, p, p.Hosts[0], "checkpoint", "synced", p.DataSHA256)
}

func verifyStorageWitnessObservation(proof *sharedStorageProofs, expected sharedStorageObservedFile, p sharedStorageReleasePolicy,
	host sharedStorageReleaseHost, action, outcome, digest string) bool {
	if !proof.refs.add(expected.File) {
		return false
	}
	raw, ok := proof.archive.readVerifiedWithin(expected.File, maxReleaseEvidence)
	var event kvm.StorageWitnessObservation
	return ok && models.DecodeUniqueJSONObject(raw, &event, true) && event.At.Equal(expected.At) &&
		event.Host == host.Host && event.UUID == host.UUID && event.Generation == host.Generation && event.Pool == p.Pool.ID &&
		event.Trial == p.Trial && event.Witness == p.Trial+".lock" && event.Action == action && event.Outcome == outcome && event.Digest == digest
}
