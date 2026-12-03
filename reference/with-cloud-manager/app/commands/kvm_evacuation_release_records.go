package commands

import (
	"context"
	"errors"
	"net/url"
	"slices"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

type evacuationRecords struct {
	FenceRequest      kvm.HostFenceEvent `json:"fence_request"`
	FenceConfirmation kvm.HostFenceEvent `json:"fence_confirmation"`
	Migration         kvm.ColdMigration  `json:"migration"`
	SourcePlacement   kvm.Placement      `json:"source_placement"`
	TargetPlacement   kvm.Placement      `json:"target_placement"`
	Handoff           kvm.VMHistoryEvent `json:"handoff"`
	Running           kvm.VMHistoryEvent `json:"running"`
}

func readEvacuationRecords(ctx context.Context, base *url.URL, token string, check *releaseRevisionTransport,
	p evacuationReleasePolicy, e signedEvacuationEvidence) (evacuationRecords, error) {
	var r evacuationRecords
	args := func(command, target string, extra ...string) []string {
		return append([]string{command, p.Tenant, p.Project, p.Site, target}, extra...)
	}
	plan, err := kvmapp.PlanKVMRequest(base, args("get-host-fence", p.SourceHost))
	if err != nil {
		return r, err
	}
	fence := fenceEvidenceReport{Host: p.SourceHost, Site: p.Site, HostUUID: p.SourceUUID}
	events, err := fence.readFenceHistory(ctx, plan, token, check, []int64{e.ConfirmationRevision - 1, e.ConfirmationRevision})
	if err != nil {
		if check.hasRejected() {
			return r, errors.New("KVM API build revision was not verified")
		}
		return r, err
	}
	r.FenceRequest, r.FenceConfirmation = events[e.ConfirmationRevision-1], events[e.ConfirmationRevision]
	if r.FenceRequest.Action != "request" || r.FenceConfirmation.Action != "confirm" ||
		r.FenceRequest.Generation != p.FenceGeneration || r.FenceConfirmation.Generation != p.FenceGeneration ||
		r.FenceRequest.Actor == r.FenceConfirmation.Actor || r.FenceConfirmation.EvidenceSHA256 != e.Isolation.SHA256 ||
		r.FenceRequest.OccurredAt.Before(e.FailedAt) || !r.FenceRequest.OccurredAt.Before(r.FenceConfirmation.OccurredAt) {
		return r, errors.New("source fence history does not match the approved KVM evacuation")
	}
	r.Migration, err = readKVMVerificationRecord[kvm.ColdMigration](ctx, base, token, check, args("get-cold-migration", p.VM, p.Migration))
	if err != nil {
		return r, err
	}
	if !r.migrationMatches(p, e) {
		return r, errors.New("evacuation receipt or independent cleanup does not match the approved operation")
	}
	r.SourcePlacement, err = readKVMVerificationRecord[kvm.Placement](ctx, base, token, check, args("get", r.Migration.SourcePlacement))
	if err != nil {
		return r, err
	}
	r.TargetPlacement, err = readKVMVerificationRecord[kvm.Placement](ctx, base, token, check, args("get", r.Migration.Placement))
	if err != nil {
		return r, err
	}
	if !r.placementsMatch(p) {
		return r, errors.New("evacuation did not retain the old volume and transfer the approved network identity")
	}
	target, err := readKVMVerificationRecord[kvm.Host](ctx, base, token, check, args("get-host", p.TargetHost))
	if err != nil {
		return r, err
	}
	if target.ID != p.TargetHost || target.Site != p.Site || target.UUID != p.TargetUUID || target.Generation != r.Migration.TargetGeneration ||
		target.FenceState != "" || !slices.Contains(target.Networks, r.TargetPlacement.Network) {
		return r, errors.New("evacuation target host identity or generation changed")
	}
	history, err := readKVMVerificationRecord[kvm.VMHistory](ctx, base, token, check, args("list-vm-history", p.VM))
	if err != nil {
		return r, err
	}
	if !r.bindTargetHistory(history, target, p, e) {
		return r, errors.New("live VM history does not verify target handoff and recovery")
	}
	vm, err := readKVMVerificationRecord[kvm.VM](ctx, base, token, check, args("get-vm", p.VM))
	if err != nil {
		return r, err
	}
	if vm.ID != p.VM || vm.Host != p.TargetHost || vm.Placement != r.Migration.Placement || vm.Generation != target.Generation ||
		vm.Revision != e.RunningRevision || vm.State != "running" || vm.Observation != "running" || vm.ImageID != p.Image ||
		vm.ImageSHA256 != p.ImageSHA256 || vm.ImageSizeBytes <= 0 || vm.IPv4Assignment != r.TargetPlacement.IPv4Assignment ||
		vm.Network != r.TargetPlacement.Network || vm.Volume != kvm.ImageVolumeName(r.Migration.Placement) {
		return r, errors.New("current VM is not running from the approved recovery image and placement")
	}
	return r, nil
}

func (r evacuationRecords) migrationMatches(p evacuationReleasePolicy, e signedEvacuationEvidence) bool {
	m := r.Migration
	return m.VM == p.VM && m.ID == p.Migration && m.Status == "approved" && m.SourceHost == p.SourceHost &&
		m.TargetHost == p.TargetHost && m.SourceFenceGeneration == p.FenceGeneration && m.TargetGeneration > 0 &&
		m.Image == p.Image && m.Evidence == e.RequestEvidence.SHA256 && m.CleanupSHA256 == e.Cleanup.SHA256 &&
		releaseIdentifier(m.SourcePlacement) && releaseIdentifier(m.Placement) && m.SourcePlacement != m.Placement &&
		m.VMRevision > 0 && e.RunningRevision-m.VMRevision > 1 && m.Requester != "" && m.Reviewer != "" &&
		m.Requester != m.Reviewer && m.CleanupReviewer != "" && m.CleanupReviewer != m.Requester &&
		hostFenceObservedBetween(m.RequestedAt, r.FenceConfirmation.OccurredAt, e.RestoredAt) &&
		m.ReviewedAt != nil && hostFenceObservedBetween(*m.ReviewedAt, m.RequestedAt, e.RestoredAt) &&
		m.CleanupAt != nil && hostFenceObservedBetween(*m.CleanupAt, *m.ReviewedAt, p.Until)
}

func (r evacuationRecords) placementsMatch(p evacuationReleasePolicy) bool {
	old, target := r.SourcePlacement, r.TargetPlacement
	return old.ID == r.Migration.SourcePlacement && old.Site == p.Site && old.Host == p.SourceHost &&
		old.Generation > 0 && old.Generation < p.FenceGeneration && old.State == "released" && old.BootVolumeRetained &&
		target.ID == r.Migration.Placement && target.Site == p.Site && target.Host == p.TargetHost &&
		target.Generation == r.Migration.TargetGeneration && target.State == "bound" && target.EvacuationVM == p.VM &&
		!target.BootVolumeRetained && slices.Contains(p.Networks, old.Network) && old.Network == target.Network &&
		old.Capacity == target.Capacity && old.Address == p.IPv4 && old.MAC == kvm.IPv4MAC(p.IPv4) &&
		old.IPv4Assignment == target.IPv4Assignment
}

func (r *evacuationRecords) bindTargetHistory(history kvm.VMHistory, target kvm.Host,
	p evacuationReleasePolicy, e signedEvacuationEvidence) bool {
	if history.VM != p.VM || history.SnapshotRevision != e.RunningRevision || len(history.Events) < 2 {
		return false
	}
	r.Running = history.Events[0]
	if r.Running.Revision != e.RunningRevision || r.Running.Action != "vm_running" || r.Running.State != "running" ||
		r.Running.Observation != "running" || r.Running.Actor == "" || r.Running.Actor != target.Agent ||
		r.Running.Host != p.TargetHost || r.Running.Placement != r.Migration.Placement ||
		!hostFenceObservedBetween(r.Running.OccurredAt, *r.Migration.ReviewedAt, e.RestoredAt) {
		return false
	}
	handoffRevision := r.Migration.VMRevision + 1
	previous := r.Running.Revision
	for _, event := range history.Events[1:] {
		if event.Revision >= previous || event.Revision < handoffRevision || event.Placement != r.Migration.Placement ||
			event.Host != p.TargetHost || !hostFenceObservedBetween(event.OccurredAt, r.Migration.RequestedAt, r.Running.OccurredAt) {
			return false
		}
		if event.Revision == handoffRevision {
			r.Handoff = event
			return event.Action == "vm_cold_handoff" && event.State == "queued" && event.Actor == r.Migration.Reviewer &&
				!event.OccurredAt.After(*r.Migration.ReviewedAt)
		}
		previous = event.Revision
	}
	return false
}
