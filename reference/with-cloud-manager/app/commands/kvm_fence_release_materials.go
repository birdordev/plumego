package commands

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type hostFenceNetworkObservation struct {
	Network    string          `json:"network"`
	Blocked    *bool           `json:"blocked"`
	ObservedAt time.Time       `json:"observed_at"`
	Raw        releaseArtifact `json:"raw"`
}

type hostFenceIsolationEvidence struct {
	hostFenceTarget
	Version       int                           `json:"version"`
	Generation    int64                         `json:"generation"`
	BMCSystemUUID string                        `json:"bmc_system_uuid"`
	PoweredOff    *bool                         `json:"powered_off"`
	OffAt         time.Time                     `json:"off_at"`
	PowerRaw      releaseArtifact               `json:"power_raw"`
	Networks      []hostFenceNetworkObservation `json:"networks"`
}

type hostFenceRejoinEvidence struct {
	hostFenceTarget
	Version          int             `json:"version"`
	Generation       int64           `json:"generation"`
	ReplacementAgent string          `json:"replacement_agent"`
	InspectedAt      time.Time       `json:"inspected_at"`
	OldGuestsCleared *bool           `json:"old_guests_cleared"`
	Raw              releaseArtifact `json:"raw"`
}

type hostAgentProbe struct {
	Agent       string          `json:"agent"`
	RequestUUID string          `json:"request_uuid"`
	Generation  int64           `json:"generation"`
	Status      int             `json:"status"`
	ObservedAt  time.Time       `json:"observed_at"`
	Raw         releaseArtifact `json:"raw"`
}

type acceptedHostAgentReport struct {
	hostAgentProbe
	HostRevision int64     `json:"host_revision"`
	Sequence     int64     `json:"sequence"`
	ReportedAt   time.Time `json:"reported_at"`
}

type hostFenceAgentTransition struct {
	hostFenceTarget
	Version   int                     `json:"version"`
	Old       hostAgentProbe          `json:"old_agent"`
	WrongHost hostAgentProbe          `json:"wrong_host"`
	New       acceptedHostAgentReport `json:"replacement_agent"`
}

type hostFenceMeasurements struct {
	PoweredOffAt          time.Time `json:"powered_off_at"`
	IsolatedNetworks      int       `json:"isolated_networks"`
	RejoinInspectedAt     time.Time `json:"rejoin_inspected_at"`
	OldAgentRejectedAt    time.Time `json:"old_agent_rejected_at"`
	WrongTargetRejectedAt time.Time `json:"wrong_target_rejected_at"`
	ReplacementReportedAt time.Time `json:"replacement_reported_at"`
	ReplacementSequence   int64     `json:"replacement_sequence"`
}

func verifyHostFenceMaterials(archive releaseArchive, p hostFenceReleasePolicy, files signedHostFenceFiles,
	events fenceEvidenceReport, host kvm.Host) (hostFenceMeasurements, error) {
	var summary hostFenceMeasurements
	var refs releaseProofRefs
	for _, f := range []releaseArtifact{files.Isolation, files.Rejoin, files.Agents, files.Rollback} {
		if !refs.add(f) {
			return summary, errors.New("host fence release has invalid or repeated artifacts")
		}
	}
	verify := func(f releaseArtifact) bool { return refs.add(f) && archive.verify(f) }
	isolation, isolated := archive.readVerifiedWithin(files.Isolation, maxReleaseEvidence)
	rejoin, rejoined := archive.readVerifiedWithin(files.Rejoin, maxReleaseEvidence)
	agentTrace, traced := archive.readVerifiedWithin(files.Agents, maxReleaseEvidence)
	if !isolated || !rejoined || !traced || !archive.verify(files.Rollback) {
		return summary, errors.New("host fence release artifacts do not match signed references")
	}
	off, err := verifyHostIsolation(isolation, p.hostFenceTarget, p.BMCSystemUUID, p.Networks, events.Request, events.Confirmation, verify)
	if err != nil {
		return summary, err
	}
	var inspection hostFenceRejoinEvidence
	if !models.DecodeUniqueJSONObject(rejoin, &inspection, true) || inspection.Version != 1 || inspection.hostFenceTarget != p.hostFenceTarget ||
		inspection.Generation != p.FenceGeneration || inspection.ReplacementAgent != p.ReplacementAgent ||
		inspection.OldGuestsCleared == nil || !*inspection.OldGuestsCleared ||
		!hostFenceObservedBetween(inspection.InspectedAt, events.Confirmation.OccurredAt, events.RejoinRequest.OccurredAt) || !verify(inspection.Raw) {
		return summary, errors.New("invalid rejoin inspection for the approved KVM host")
	}
	var agents hostFenceAgentTransition
	if !models.DecodeUniqueJSONObject(agentTrace, &agents, true) || agents.Version != 1 || agents.hostFenceTarget != p.hostFenceTarget ||
		!hostFenceAgentTransitionValid(agents, p, events.RejoinApproval, verify) {
		return summary, errors.New("agent probes do not verify the approved KVM generation handoff")
	}
	if !hostFenceLiveBindingMatches(host, p, events, agents.New) {
		return summary, errors.New("live KVM host does not retain the approved replacement agent and capacity report")
	}
	return hostFenceMeasurements{PoweredOffAt: off.OffAt, IsolatedNetworks: len(off.Networks), RejoinInspectedAt: inspection.InspectedAt,
		OldAgentRejectedAt: agents.Old.ObservedAt, WrongTargetRejectedAt: agents.WrongHost.ObservedAt,
		ReplacementReportedAt: agents.New.ReportedAt, ReplacementSequence: agents.New.Sequence}, nil
}

func verifyHostIsolation(raw []byte, target hostFenceTarget, bmc string, networks []string,
	request, confirmation kvm.HostFenceEvent, verify func(releaseArtifact) bool) (hostFenceIsolationEvidence, error) {
	var off hostFenceIsolationEvidence
	if !models.DecodeUniqueJSONObject(raw, &off, true) || off.Version != 1 || off.hostFenceTarget != target ||
		off.Generation != confirmation.Generation || off.BMCSystemUUID != bmc || off.PoweredOff == nil || !*off.PoweredOff ||
		!hostFenceObservedBetween(off.OffAt, request.OccurredAt, confirmation.OccurredAt) || !verify(off.PowerRaw) {
		return off, errors.New("invalid power isolation evidence for the approved KVM host")
	}
	if !hostFenceNetworksMatch(off.Networks, networks, request.OccurredAt, confirmation.OccurredAt, verify) {
		return off, errors.New("approved KVM host networks lack verified isolation observations")
	}
	return off, nil
}

func hostFenceNetworksMatch(observations []hostFenceNetworkObservation, approved []string, from, until time.Time, verify func(releaseArtifact) bool) bool {
	if len(observations) != len(approved) {
		return false
	}
	remaining := make(map[string]bool, len(approved))
	for _, network := range approved {
		remaining[network] = true
	}
	for _, o := range observations {
		if !remaining[o.Network] || o.Blocked == nil || !*o.Blocked ||
			!hostFenceObservedBetween(o.ObservedAt, from, until) || !verify(o.Raw) {
			return false
		}
		delete(remaining, o.Network)
	}
	return true
}

func hostFenceAgentTransitionValid(a hostFenceAgentTransition, p hostFenceReleasePolicy, approved kvm.HostFenceEvent, verify func(releaseArtifact) bool) bool {
	if a.Old.Agent != p.OldAgent || a.Old.RequestUUID != p.HostUUID || a.Old.Status != http.StatusForbidden ||
		a.WrongHost.Agent != p.ReplacementAgent || !validVerificationUUID(a.WrongHost.RequestUUID) ||
		a.WrongHost.RequestUUID == p.HostUUID || a.WrongHost.RequestUUID == "00000000-0000-0000-0000-000000000000" ||
		a.WrongHost.Status != http.StatusForbidden || a.New.Agent != p.ReplacementAgent || a.New.RequestUUID != p.HostUUID ||
		a.New.Status != http.StatusOK || a.New.Sequence < 1 || a.New.HostRevision <= approved.Revision ||
		!hostFenceObservedBetween(a.New.ReportedAt, approved.OccurredAt, a.New.ObservedAt) ||
		a.New.ReportedAt.Before(a.Old.ObservedAt) || a.New.ReportedAt.Before(a.WrongHost.ObservedAt) {
		return false
	}
	for _, probe := range []hostAgentProbe{a.Old, a.WrongHost, a.New.hostAgentProbe} {
		if probe.Generation != approved.Generation || !hostFenceObservedBetween(probe.ObservedAt, approved.OccurredAt, p.Until) ||
			!verify(probe.Raw) {
			return false
		}
	}
	return true
}

func hostFenceLiveBindingMatches(host kvm.Host, p hostFenceReleasePolicy, events fenceEvidenceReport, accepted acceptedHostAgentReport) bool {
	if host.ID != p.Host || host.Site != p.Site || host.UUID != p.HostUUID || host.Agent != p.ReplacementAgent ||
		host.Generation != events.RejoinApproval.Generation || host.Revision < max(events.SnapshotRevision, accepted.HostRevision) ||
		host.Draining || host.FenceState != "" || host.Sequence < accepted.Sequence || host.ReportedAt == nil ||
		host.ReportedAt.Before(accepted.ReportedAt) || (host.Sequence == accepted.Sequence && !host.ReportedAt.Equal(accepted.ReportedAt)) ||
		host.Capacity.VCPU <= 0 || host.Capacity.MemoryMiB <= 0 || host.Capacity.DiskMiB <= 0 {
		return false
	}
	for _, network := range p.Networks {
		if !slices.Contains(host.Networks, network) {
			return false
		}
	}
	return true
}

func hostFenceObservedBetween(at, from, until time.Time) bool {
	return !at.IsZero() && !at.Before(from) && !at.After(until)
}
