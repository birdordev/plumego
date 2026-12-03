package commands

import (
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type releaseRedfishChangeCase struct {
	ServiceUUID     string   `json:"service_uuid"`
	BIOSVersion     string   `json:"bios_version,omitempty"`
	BMCFirmware     []string `json:"bmc_firmware_versions"`
	DispatchOutcome string   `json:"dispatch_outcome,omitempty"`
}

func validReleaseRedfishChangeCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	transition := redfishChangeTransition(c.Action)
	if transition.terminalReason == "" {
		return c.RedfishPower == nil && c.RedfishPXE == nil && c.RedfishDeployment == nil
	}
	if c.RedfishDeployment != nil && (!c.RedfishDeployment.valid() || c.Action != "power-on-bare-metal" ||
		c.ExpectedStatus != "succeeded" || c.RedfishPower != nil || c.RedfishPXE != nil) {
		return false
	}
	change := c.redfishChange()
	if change == nil || (transition.pxe && c.RedfishPower != nil) || (!transition.pxe && c.RedfishPXE != nil) ||
		c.Provider != provider.Redfish || c.Target == nil || c.Target.ResourceKind != provider.BareMetal ||
		!redfish.ValidUUID(c.Target.AssetID) || c.Target.VolumeID != "" || !redfish.ValidUUID(change.ServiceUUID) ||
		!redfish.SupportsInventory(c.Region, provider.BareMetal) || !policy.RequireAPIRevision || !policy.RequireWorkerRevision {
		return false
	}
	versions := redfish.HardwareObservation{RedfishVersion: c.ProviderAPIVersion, BIOSVersion: change.BIOSVersion, BMCFirmware: change.BMCFirmware}
	if !versions.VersionsValid() {
		return false
	}
	if c.ExpectedStatus == "succeeded" {
		return change.DispatchOutcome == "accepted" || change.DispatchOutcome == "receipt-lost"
	}
	return c.ExpectNoDispatch && change.DispatchOutcome == ""
}

type releaseRedfishTransition struct {
	before, after, terminalReason string
	pxe                           bool
}

func redfishChangeTransition(action string) releaseRedfishTransition {
	switch action {
	case "power-on-bare-metal":
		return releaseRedfishTransition{before: "off", after: "on", terminalReason: "desired_state_observed"}
	case "shutdown-bare-metal":
		return releaseRedfishTransition{before: "on", after: "off", terminalReason: "desired_state_observed"}
	case provider.StageBareMetalPXE:
		return releaseRedfishTransition{before: "disabled", after: "once-pxe", terminalReason: "desired_boot_override_observed", pxe: true}
	case provider.CancelBareMetalPXE:
		return releaseRedfishTransition{before: "once-pxe", after: "disabled", terminalReason: "desired_boot_override_observed", pxe: true}
	default:
		return releaseRedfishTransition{}
	}
}

func (t releaseRedfishTransition) matches(before, after redfish.HardwareObservation) bool {
	if t.pxe {
		return before.PowerState == "off" && after.PowerState == "off" &&
			before.BootOverride == t.before && after.BootOverride == t.after
	}
	return before.PowerState == t.before && after.PowerState == t.after
}

func (c operationReleaseCase) redfishChange() *releaseRedfishChangeCase {
	if c.RedfishDeployment != nil {
		return &c.RedfishDeployment.releaseRedfishChangeCase
	}
	if c.RedfishPXE != nil {
		return c.RedfishPXE
	}
	return c.RedfishPower
}

func (c operationReleaseCase) redfishIssuePrefix() string {
	if c.RedfishDeployment != nil {
		return "redfish_deployment_"
	}
	if c.RedfishPXE != nil {
		return "redfish_pxe_"
	}
	return "redfish_power_"
}

func (c operationReleaseCase) redfishAdmission(op operations.Operation) *operations.BareMetalChangeAdmission {
	if c.RedfishPXE != nil {
		return op.BareMetalPXEAdmission
	}
	return op.BareMetalPowerAdmission
}

func requiresRedfishChangeEvidence(c operationReleaseCase) bool {
	return c.redfishChange() != nil && c.ExpectedStatus == "succeeded"
}

func releaseRedfishChangeAdmissionIssue(policy operationReleasePolicy, c operationReleaseCase, op operations.Operation) string {
	change := c.redfishChange()
	if change == nil {
		return ""
	}
	admission := c.redfishAdmission(op)
	expectedIdentity := strings.Join([]string{provider.Redfish, change.ServiceUUID, c.Region}, ":")
	if op.ProviderRequestID != "" || admission == nil || admission.DeploymentBoot != (c.RedfishDeployment != nil) ||
		admission.CredentialRevision < 1 || admission.OwnershipRevision < 1 {
		return c.redfishIssuePrefix() + "admission_unverified"
	}
	if admission.CurrentRemoteIdentity != expectedIdentity {
		reclaim := approvedRedfishHandoffReclaim(policy, c.Name)
		if admission.CurrentRemoteIdentity != "" || reclaim == "" || admission.Handoff == nil ||
			admission.Handoff.ReclaimID != reclaim || admission.Handoff.RemoteIdentity != expectedIdentity {
			return c.redfishIssuePrefix() + "admission_unverified"
		}
	}
	if c.RedfishDeployment != nil &&
		(op.BareMetalDeployment == nil || op.BareMetalDeployment.Deployment == nil || op.BareMetalDeployment.Deployment.ID != c.RedfishDeployment.DeploymentID) {
		return "redfish_deployment_binding_unverified"
	}
	if requiresRedfishChangeEvidence(c) && (!admission.IndependentlyApproved || op.OutcomeReason != redfishChangeTransition(c.Action).terminalReason) {
		return c.redfishIssuePrefix() + "readback_unverified"
	}
	return ""
}

type releaseRedfishChangeArchive struct {
	Before releaseArtifact `json:"before"`
	After  releaseArtifact `json:"after"`
}

func (a releaseRedfishChangeArchive) valid() bool {
	return a.Before.valid() && a.After.valid() && a.Before.Path != a.After.Path && a.Before.SHA256 != a.After.SHA256
}

type releaseRedfishChangeResult struct {
	BeforeSHA256      string     `json:"before_sha256"`
	AfterSHA256       string     `json:"after_sha256"`
	BeforeCheckedAt   *time.Time `json:"before_checked_at,omitempty"`
	AfterCheckedAt    *time.Time `json:"after_checked_at,omitempty"`
	DispatchOutcome   string     `json:"dispatch_outcome,omitempty"`
	Issue             string     `json:"issue,omitempty"`
	Passed            bool       `json:"passed"`
	beforeStartedAt   time.Time
	afterBootOverride string
}

func verifyReleaseRedfishChange(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	files releaseRedfishChangeArchive, op releaseVerifiedOperation) releaseRedfishChangeResult {
	result := releaseRedfishChangeResult{BeforeSHA256: files.Before.SHA256, AfterSHA256: files.After.SHA256}
	before, beforeOK := readRedfishChangeReport(archive, files.Before)
	after, afterOK := readRedfishChangeReport(archive, files.After)
	transition := redfishChangeTransition(c.Action)
	prefix := c.redfishIssuePrefix()
	switch {
	case !beforeOK || !afterOK:
		result.Issue = prefix + "artifact_unverified"
	case !redfishChangeReportTarget(before, policy, c, op.operation) || !redfishChangeReportTarget(after, policy, c, op.operation):
		result.Issue = prefix + "target_mismatch"
	case !redfishChangeReportVersions(before.Observation, c) || !redfishChangeReportVersions(after.Observation, c):
		result.Issue = prefix + "version_unverified"
	case !transition.matches(before.Observation, after.Observation) ||
		(c.RedfishDeployment != nil && (before.Observation.BootOverride != "once-pxe" || after.Observation.BootOverride != "disabled")):
		result.Issue = prefix + "state_unverified"
	case before.StartedAt.Before(policy.From) || before.CheckedAt.After(op.operation.CreatedAt) ||
		after.StartedAt.Before(op.terminalEvent.RecordedAt) || after.CheckedAt.After(policy.Until):
		result.Issue = prefix + "window_unverified"
	case !redfishChangeLifecycleValid(c, op, transition.terminalReason):
		result.Issue = prefix + "lifecycle_unverified"
	default:
		result.beforeStartedAt = before.StartedAt
		result.BeforeCheckedAt, result.AfterCheckedAt = &before.CheckedAt, &after.CheckedAt
		result.DispatchOutcome, result.Passed = c.redfishChange().DispatchOutcome, true
		result.afterBootOverride = after.Observation.BootOverride
	}
	return result
}

func readRedfishChangeReport(archive releaseArchive, file releaseArtifact) (cloud.RedfishHardwareEvidence, bool) {
	const limit = 64 << 10
	data, ok := archive.readVerifiedWithin(file, limit)
	var report cloud.RedfishHardwareEvidence
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != 1 ||
		report.StartedAt.IsZero() || report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.Sub(report.StartedAt) > time.Minute {
		return cloud.RedfishHardwareEvidence{}, false
	}
	return report, true
}

func redfishChangeReportTarget(report cloud.RedfishHardwareEvidence, policy operationReleasePolicy, c operationReleaseCase, op operations.Operation) bool {
	admission := c.redfishAdmission(op)
	return admission != nil && report.Tenant == policy.Tenant && report.Project == policy.Project &&
		report.Provider == c.Provider && report.Account == c.Account && report.Site == c.Region &&
		report.BuildRevision == policy.Revision && report.Observation.ServiceUUID == c.redfishChange().ServiceUUID &&
		report.Observation.SystemUUID == c.Target.AssetID && report.CredentialRevision == admission.CredentialRevision &&
		report.OwnershipRevision == admission.OwnershipRevision
}

func redfishChangeReportVersions(report redfish.HardwareObservation, c operationReleaseCase) bool {
	change := c.redfishChange()
	return report.VersionsValid() && report.RedfishVersion == c.ProviderAPIVersion &&
		report.BIOSVersion == change.BIOSVersion && slices.Equal(report.BMCFirmware, change.BMCFirmware)
}

func redfishChangeLifecycleValid(c operationReleaseCase, verified releaseVerifiedOperation, terminalReason string) bool {
	a, d, o, end := verified.approvalEvent, verified.dispatchEvent, verified.redfishChangeReadback.observing, verified.terminalEvent
	id := verified.operation.ID
	if verified.redfishChangeReadback.observations != 1 || a.Status != "queued" || d.Status != "applying" ||
		o.Status != "observing" || end.Status != "succeeded" ||
		a.Sequence <= 0 || a.Sequence >= d.Sequence || d.Sequence >= o.Sequence || o.Sequence >= end.Sequence ||
		d.RecordedAt.Before(a.RecordedAt) || o.RecordedAt.Before(d.RecordedAt) || end.RecordedAt.Before(o.RecordedAt) ||
		!receiptFreePowerEvidence(d, "dispatch_recorded") || !receiptFreePowerEvidence(end, terminalReason) {
		return false
	}
	for _, event := range []operations.OperationEvent{a, d, o, end} {
		if event.CursorFingerprint != event.CursorFingerprintFor(id) {
			return false
		}
	}
	reason := "provider_accepted"
	if c.redfishChange().DispatchOutcome == "receipt-lost" {
		reason = "submission_outcome_unknown"
	}
	return receiptFreePowerEvidence(o, reason)
}
