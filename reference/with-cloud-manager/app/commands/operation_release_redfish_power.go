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

type releaseRedfishPowerCase struct {
	ServiceUUID     string   `json:"service_uuid"`
	BIOSVersion     string   `json:"bios_version,omitempty"`
	BMCFirmware     []string `json:"bmc_firmware_versions"`
	DispatchOutcome string   `json:"dispatch_outcome,omitempty"`
}

func validReleaseRedfishPowerCase(policy operationReleasePolicy, c operationReleaseCase) bool {
	_, _, powerAction := redfishPowerTransition(c.Action)
	if !powerAction {
		return c.RedfishPower == nil
	}
	power := c.RedfishPower
	if c.Provider != provider.Redfish || power == nil || c.Target == nil || c.Target.ResourceKind != provider.BareMetal ||
		!redfish.ValidUUID(c.Target.AssetID) || c.Target.VolumeID != "" || !redfish.ValidUUID(power.ServiceUUID) ||
		!redfish.SupportsInventory(c.Region, provider.BareMetal) || !policy.RequireAPIRevision || !policy.RequireWorkerRevision {
		return false
	}
	versions := redfish.HardwareObservation{RedfishVersion: c.ProviderAPIVersion, BIOSVersion: power.BIOSVersion, BMCFirmware: power.BMCFirmware}
	if !versions.VersionsValid() {
		return false
	}
	if c.ExpectedStatus == "succeeded" {
		return power.DispatchOutcome == "accepted" || power.DispatchOutcome == "receipt-lost"
	}
	return c.ExpectNoDispatch && power.DispatchOutcome == ""
}

func redfishPowerTransition(action string) (before, after string, ok bool) {
	switch action {
	case "power-on-bare-metal":
		return "off", "on", true
	case "shutdown-bare-metal":
		return "on", "off", true
	default:
		return "", "", false
	}
}

func requiresRedfishPowerEvidence(c operationReleaseCase) bool {
	return c.RedfishPower != nil && c.ExpectedStatus == "succeeded"
}

func releaseRedfishPowerAdmissionIssue(c operationReleaseCase, op operations.Operation) string {
	if c.RedfishPower == nil {
		return ""
	}
	admission := op.BareMetalPowerAdmission
	expectedIdentity := strings.Join([]string{provider.Redfish, c.RedfishPower.ServiceUUID, c.Region}, ":")
	if op.ProviderRequestID != "" || admission == nil || admission.DeploymentBoot || admission.CurrentRemoteIdentity != expectedIdentity ||
		admission.CredentialRevision < 1 || admission.OwnershipRevision < 1 {
		return "redfish_power_admission_unverified"
	}
	if requiresRedfishPowerEvidence(c) && (!admission.IndependentlyApproved || op.OutcomeReason != "desired_state_observed") {
		return "redfish_power_readback_unverified"
	}
	return ""
}

type releaseRedfishPowerArchive struct {
	Before releaseArtifact `json:"before"`
	After  releaseArtifact `json:"after"`
}

func (a releaseRedfishPowerArchive) valid() bool {
	return a.Before.valid() && a.After.valid() && a.Before.Path != a.After.Path && a.Before.SHA256 != a.After.SHA256
}

type releaseRedfishPowerResult struct {
	BeforeSHA256    string     `json:"before_sha256"`
	AfterSHA256     string     `json:"after_sha256"`
	BeforeCheckedAt *time.Time `json:"before_checked_at,omitempty"`
	AfterCheckedAt  *time.Time `json:"after_checked_at,omitempty"`
	DispatchOutcome string     `json:"dispatch_outcome,omitempty"`
	Issue           string     `json:"issue,omitempty"`
	Passed          bool       `json:"passed"`
}

func verifyReleaseRedfishPower(archive releaseArchive, policy operationReleasePolicy, c operationReleaseCase,
	files releaseRedfishPowerArchive, op releaseVerifiedOperation) releaseRedfishPowerResult {
	result := releaseRedfishPowerResult{BeforeSHA256: files.Before.SHA256, AfterSHA256: files.After.SHA256}
	before, beforeOK := readRedfishPowerReport(archive, files.Before)
	after, afterOK := readRedfishPowerReport(archive, files.After)
	from, to, _ := redfishPowerTransition(c.Action)
	switch {
	case !beforeOK || !afterOK:
		result.Issue = "redfish_power_artifact_unverified"
	case !redfishPowerReportTarget(before, policy, c, op.operation) || !redfishPowerReportTarget(after, policy, c, op.operation):
		result.Issue = "redfish_power_target_mismatch"
	case !redfishPowerReportVersions(before.Observation, c) || !redfishPowerReportVersions(after.Observation, c):
		result.Issue = "redfish_power_version_unverified"
	case before.Observation.PowerState != from || after.Observation.PowerState != to:
		result.Issue = "redfish_power_state_unverified"
	case before.StartedAt.Before(policy.From) || before.CheckedAt.After(op.operation.CreatedAt) ||
		after.StartedAt.Before(op.terminalEvent.RecordedAt) || after.CheckedAt.After(policy.Until):
		result.Issue = "redfish_power_window_unverified"
	case !redfishPowerLifecycleValid(c, op):
		result.Issue = "redfish_power_lifecycle_unverified"
	default:
		result.BeforeCheckedAt, result.AfterCheckedAt = &before.CheckedAt, &after.CheckedAt
		result.DispatchOutcome, result.Passed = c.RedfishPower.DispatchOutcome, true
	}
	return result
}

func readRedfishPowerReport(archive releaseArchive, file releaseArtifact) (cloud.RedfishHardwareEvidence, bool) {
	const limit = 64 << 10
	data, ok := archive.readVerifiedWithin(file, limit)
	var report cloud.RedfishHardwareEvidence
	if !ok || !models.DecodeUniqueJSONObject(data, &report, true) || report.Version != 1 ||
		report.StartedAt.IsZero() || report.CheckedAt.Before(report.StartedAt) || report.CheckedAt.Sub(report.StartedAt) > time.Minute {
		return cloud.RedfishHardwareEvidence{}, false
	}
	return report, true
}

func redfishPowerReportTarget(report cloud.RedfishHardwareEvidence, policy operationReleasePolicy, c operationReleaseCase, op operations.Operation) bool {
	admission := op.BareMetalPowerAdmission
	return admission != nil && report.Tenant == policy.Tenant && report.Project == policy.Project &&
		report.Provider == c.Provider && report.Account == c.Account && report.Site == c.Region &&
		report.BuildRevision == policy.Revision && report.Observation.ServiceUUID == c.RedfishPower.ServiceUUID &&
		report.Observation.SystemUUID == c.Target.AssetID && report.CredentialRevision == admission.CredentialRevision &&
		report.OwnershipRevision == admission.OwnershipRevision
}

func redfishPowerReportVersions(report redfish.HardwareObservation, c operationReleaseCase) bool {
	return report.VersionsValid() && report.RedfishVersion == c.ProviderAPIVersion &&
		report.BIOSVersion == c.RedfishPower.BIOSVersion && slices.Equal(report.BMCFirmware, c.RedfishPower.BMCFirmware)
}

func redfishPowerLifecycleValid(c operationReleaseCase, verified releaseVerifiedOperation) bool {
	a, d, o, end := verified.approvalEvent, verified.dispatchEvent, verified.redfishPowerReadback.observing, verified.terminalEvent
	id := verified.operation.ID
	if verified.redfishPowerReadback.observations != 1 || a.Status != "queued" || d.Status != "applying" ||
		o.Status != "observing" || end.Status != "succeeded" ||
		a.Sequence <= 0 || a.Sequence >= d.Sequence || d.Sequence >= o.Sequence || o.Sequence >= end.Sequence ||
		d.RecordedAt.Before(a.RecordedAt) || o.RecordedAt.Before(d.RecordedAt) || end.RecordedAt.Before(o.RecordedAt) ||
		!receiptFreePowerEvidence(d, "dispatch_recorded") || !receiptFreePowerEvidence(end, "desired_state_observed") {
		return false
	}
	for _, event := range []operations.OperationEvent{a, d, o, end} {
		if event.CursorFingerprint != event.CursorFingerprintFor(id) {
			return false
		}
	}
	reason := "provider_accepted"
	if c.RedfishPower.DispatchOutcome == "receipt-lost" {
		reason = "submission_outcome_unknown"
	}
	return receiptFreePowerEvidence(o, reason)
}
