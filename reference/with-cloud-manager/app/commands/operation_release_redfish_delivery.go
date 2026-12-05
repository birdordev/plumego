package commands

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type releaseRedfishDeliveryPolicy struct {
	Name                  string   `json:"name"`
	Account               string   `json:"account"`
	Site                  string   `json:"site"`
	Principal             string   `json:"principal"`
	ServiceUUID           string   `json:"service_uuid"`
	SystemUUID            string   `json:"system_uuid"`
	RedfishVersion        string   `json:"redfish_version"`
	BIOSVersion           string   `json:"bios_version,omitempty"`
	BMCFirmware           []string `json:"bmc_firmware_versions"`
	ScheduleID            int64    `json:"schedule_id,string"`
	CredentialRevision    int64    `json:"credential_revision,string"`
	SourceRevision        int64    `json:"source_revision,string"`
	MaxScanLatencySeconds int64    `json:"max_scan_latency_seconds"`
}

func validRedfishDeliveryPolicy(policy operationReleasePolicy) bool {
	plans := policy.RedfishEventDeliveries
	if len(plans) == 0 {
		return true
	}
	if !policy.RequireAPIRevision || len(plans) > maximumReleaseCases {
		return false
	}
	names := make(map[string]bool, len(plans))
	sources := make(map[[3]string]bool, len(plans))
	for _, plan := range plans {
		key := [3]string{plan.Account, plan.Site, plan.Principal}
		versions := redfish.HardwareObservation{
			RedfishVersion: plan.RedfishVersion, BIOSVersion: plan.BIOSVersion, BMCFirmware: plan.BMCFirmware,
		}
		if !releaseIdentifier(plan.Name) || names[plan.Name] || sources[key] || !releaseIdentifier(plan.Account) ||
			!releaseIdentifier(plan.Principal) || !redfish.SupportsInventory(plan.Site, provider.BareMetal) ||
			!validVerificationUUID(plan.ServiceUUID) || !validVerificationUUID(plan.SystemUUID) || !versions.VersionsValid() ||
			plan.ScheduleID <= 0 || plan.CredentialRevision <= 0 || plan.SourceRevision <= 0 ||
			plan.MaxScanLatencySeconds < 1 || plan.MaxScanLatencySeconds > int64((24*time.Hour)/time.Second) {
			return false
		}
		names[plan.Name], sources[key] = true, true
	}
	return true
}

type releaseRedfishDeliveryArchive struct {
	Name         string          `json:"name"`
	Delivery     releaseArtifact `json:"delivery"`
	Verification releaseArtifact `json:"verification"`
	Hardware     releaseArtifact `json:"hardware"`
}

func redfishDeliveryArchiveNamesMatch(plans []releaseRedfishDeliveryPolicy, files []releaseRedfishDeliveryArchive) bool {
	if len(plans) != len(files) {
		return false
	}
	seen := make(map[string]bool, len(plans))
	for _, plan := range plans {
		seen[plan.Name] = true
	}
	for _, file := range files {
		if !seen[file.Name] {
			return false
		}
		delete(seen, file.Name)
	}
	return true
}

func validRedfishDeliveryArchives(bundle signedOperationEvidence) bool {
	if len(bundle.RedfishEventDeliveries) == 0 {
		return true
	}
	var refs releaseProofRefs
	for _, file := range bundle.RedfishEventDeliveries {
		if !refs.add(file.Delivery) || !refs.add(file.Verification) || !refs.add(file.Hardware) {
			return false
		}
	}
	for i := range bundle.Cases {
		for _, a := range releaseCaseArtifacts(&bundle.Cases[i]) {
			if refs.paths[a.ref.Path] || refs.digests[a.ref.SHA256] {
				return false
			}
		}
	}
	return true
}

func prepareRedfishDeliveryArchives(archive releaseArchive, draft []releaseRedfishDeliveryArchive) error {
	for i := range draft {
		file := &draft[i]
		for _, ref := range [...]*releaseArtifact{&file.Delivery, &file.Verification, &file.Hardware} {
			if !validReleaseArtifactPath(ref.Path) {
				return fmt.Errorf("redfish event delivery archive %q has an invalid file reference", file.Name)
			}
			digest := archive.digest(ref.Path)
			if digest == "" || (ref.SHA256 != "" && ref.SHA256 != digest) {
				return fmt.Errorf("redfish event delivery archive %q does not match its file references", file.Name)
			}
			ref.SHA256 = digest
		}
	}
	return nil
}

type releaseRedfishDeliveryResult struct {
	Name      string `json:"name"`
	ReceiptID string `json:"receipt_id,omitempty"`
	Issue     string `json:"issue,omitempty"`
	Passed    bool   `json:"passed"`
}

type redfishDeliveryCheck struct {
	project   *url.URL
	token     string
	transport http.RoundTripper
}

func (check redfishDeliveryCheck) verify(ctx context.Context, archive releaseArchive, policy operationReleasePolicy,
	files []releaseRedfishDeliveryArchive, report *operationReleaseReport,
) {
	if len(files) == 0 {
		return
	}
	byName := make(map[string]releaseRedfishDeliveryArchive, len(files))
	for _, file := range files {
		byName[file.Name] = file
	}
	for _, plan := range policy.RedfishEventDeliveries {
		result := check.verifyDelivery(ctx, archive, policy, plan, byName[plan.Name])
		report.RedfishEventDeliveries = append(report.RedfishEventDeliveries, result)
		report.Passed = report.Passed && result.Passed
	}
}

func (check redfishDeliveryCheck) verifyDelivery(ctx context.Context, archive releaseArchive, policy operationReleasePolicy,
	plan releaseRedfishDeliveryPolicy, files releaseRedfishDeliveryArchive,
) releaseRedfishDeliveryResult {
	result := releaseRedfishDeliveryResult{Name: plan.Name}
	data, ok := archive.readVerifiedWithin(files.Verification, 64<<10)
	var delivery cloud.RedfishDeliveryReport
	if !ok || !models.DecodeUniqueJSONObject(data, &delivery, true) || !matchesReleaseRedfishDelivery(policy, plan, delivery) {
		result.Issue = "redfish_event_delivery_report_unverified"
		return result
	}
	hardware, ok := readRedfishChangeReport(archive, files.Hardware)
	observation := hardware.Observation
	if !ok || hardware.BuildRevision != policy.Revision || hardware.Provider != provider.Redfish ||
		hardware.Tenant != policy.Tenant || hardware.Project != policy.Project || hardware.Account != plan.Account || hardware.Site != plan.Site ||
		hardware.CredentialRevision != plan.CredentialRevision || hardware.OwnershipRevision < 1 ||
		hardware.StartedAt.Before(policy.From) || hardware.CheckedAt.After(delivery.AcceptedAt) ||
		observation.ServiceUUID != plan.ServiceUUID || observation.SystemUUID != plan.SystemUUID ||
		observation.RedfishVersion != plan.RedfishVersion || observation.BIOSVersion != plan.BIOSVersion ||
		!slices.Equal(observation.BMCFirmware, plan.BMCFirmware) {
		result.Issue = "redfish_event_delivery_hardware_unverified"
		return result
	}
	body, ok := archive.readVerifiedWithin(files.Delivery, 1<<20)
	var raw redfish.EventDelivery
	if !ok || !models.DecodeUniqueJSONObject(body, &raw, true) {
		result.Issue = "redfish_event_delivery_payload_unverified"
		return result
	}
	remote := strings.Join([]string{provider.Redfish, plan.ServiceUUID, plan.Site}, ":")
	digest, digestErr := raw.Digest()
	events, eventsErr := raw.InventoryEvents(remote)
	if digestErr != nil || eventsErr != nil || digest != delivery.DeliverySHA256 || !slices.Contains(events.IDs, delivery.ReceiptID) {
		result.Issue = "redfish_event_delivery_payload_unverified"
		return result
	}
	if issue := check.readReceiptIssue(ctx, plan, delivery.RedfishDeliveryEvidence); issue != "" {
		result.Issue = issue
		return result
	}
	result.ReceiptID, result.Passed = delivery.ReceiptID, true
	return result
}

func (check redfishDeliveryCheck) readReceiptIssue(ctx context.Context, plan releaseRedfishDeliveryPolicy,
	approved controller.RedfishDeliveryEvidence,
) string {
	target := check.project.JoinPath("cloud-accounts", url.PathEscape(plan.Account), accounts.RedfishDeliveryEvidencePath)
	target.RawQuery = url.Values{"site": {plan.Site}, "principal": {plan.Principal}, "receipt_id": {approved.ReceiptID}}.Encode()
	request := projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK, ResponseLimit: accounts.RedfishDeliveryEvidenceResponseLimit}
	var current controller.RedfishDeliveryEvidence
	if !readReleaseRequest(ctx, request, check.token, check.transport, &current) {
		return "redfish_event_delivery_live_receipt_unverified"
	}
	if current.AcceptedAt.Equal(approved.AcceptedAt) && current.ScanStartedAt.Equal(approved.ScanStartedAt) &&
		current.ScanCompletedAt.Equal(approved.ScanCompletedAt) {
		current.AcceptedAt, current.ScanStartedAt, current.ScanCompletedAt = approved.AcceptedAt, approved.ScanStartedAt, approved.ScanCompletedAt
	}
	if current != approved {
		return "redfish_event_delivery_live_receipt_mismatch"
	}
	return ""
}

func matchesReleaseRedfishDelivery(policy operationReleasePolicy, plan releaseRedfishDeliveryPolicy, report cloud.RedfishDeliveryReport) bool {
	return report.Version == 1 && report.Verification == "verified" && report.BuildRevision == policy.Revision &&
		report.Tenant == policy.Tenant && report.Project == policy.Project && report.Account == plan.Account && report.Site == plan.Site &&
		report.Principal == plan.Principal && report.ScheduleID == plan.ScheduleID && report.CredentialRevision == plan.CredentialRevision &&
		report.SourceRevision == plan.SourceRevision && redfish.ValidInventoryEventReceiptID(report.ReceiptID) &&
		validReleaseHex(report.DeliverySHA256, sha256.Size) && report.ReceiptFence >= 0 && report.ScanFence > report.ReceiptFence &&
		report.ScanGeneration > 0 && !report.AcceptedAt.Before(policy.From) && !report.ScanStartedAt.Before(report.AcceptedAt) &&
		!report.ScanCompletedAt.Before(report.ScanStartedAt) && !report.ScanCompletedAt.After(policy.Until) &&
		report.ScanCompletedAt.Sub(report.AcceptedAt) <= time.Duration(plan.MaxScanLatencySeconds)*time.Second
}
