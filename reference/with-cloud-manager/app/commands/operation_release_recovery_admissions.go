package commands

import (
	"bytes"
	"crypto/sha256"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releaseRecoveryAdmissionPolicy struct {
	Source                        string `json:"source"`
	WorkloadSHA256                string `json:"workload_sha256"`
	RequireStandbyVerification    bool   `json:"require_standby_verification,omitempty"`
	RequireAPIStandbyReceipt      bool   `json:"require_api_standby_receipt,omitempty"`
	RequireResourceBinding        bool   `json:"require_resource_binding,omitempty"`
	RequireArchiveResourceBinding bool   `json:"require_archive_resource_binding,omitempty"`
	RequireClientReceiptBinding   bool   `json:"require_client_receipt_binding,omitempty"`
}

func (p releaseRecoveryAdmissionPolicy) valid() bool {
	return releaseIdentifier(p.Source) && validReleaseHex(p.WorkloadSHA256, sha256.Size)
}

type releaseRecoveryAdmissionArchive struct {
	Workload      releaseArtifact `json:"workload"`
	ClientReport  releaseArtifact `json:"client_report"`
	ArchiveExport releaseArtifact `json:"archive_export"`
}

func verifyRecoveryAdmission(archive releaseArchive, policy operationReleasePolicy, timeline releaseRecoveryTimeline,
	approved releaseRecoveryAdmissionPolicy, files releaseRecoveryAdmissionArchive, effects map[string]verifiedRecoveryEffect,
) (*admissionArchiveAudit, string) {
	const invalid = "recovery_admission_unverified"
	workload, workloadOK := archive.readVerified(files.Workload)
	clientReport, clientOK := archive.readVerified(files.ClientReport)
	archiveExport, exportOK := archive.readVerified(files.ArchiveExport)
	if !workloadOK || !clientOK || !exportOK {
		return nil, invalid
	}
	report, digest, err := readClientAdmissionReport(bytes.NewReader(clientReport), timeline.DisruptedAt)
	if err != nil || report.ManifestSHA256 != approved.WorkloadSHA256 || report.Tenant != timeline.Tenant ||
		report.Project != timeline.Project || report.From.Before(policy.From) || report.From.After(timeline.RecoveryPointAt) ||
		report.Until.After(policy.Until) || !report.FinishedAt.Before(timeline.ThawedAt) {
		return nil, invalid
	}
	base, err := projecthttp.BaseURL(policy.APIBase)
	if err != nil || !matchesCapacityBase(report.APIBase, base) {
		return nil, invalid
	}
	manifest, manifestDigest, err := readOperationAdmissionManifest(bytes.NewReader(workload), base, timeline.Tenant, timeline.Project)
	if err != nil || manifestDigest != approved.WorkloadSHA256 || !validRecoveryAdmissionPlan(manifest, report) ||
		(approved.RequireResourceBinding && !manifest.hasExplicitTargets(true)) {
		return nil, invalid
	}
	if _, _, err := planOperationAdmission(manifest, base, report.From, report.Until); err != nil {
		return nil, invalid
	}
	result := newAdmissionArchiveAudit(report, approved.Source, digest, timeline.DisruptedAt)
	result.StandbyVerificationRequired = approved.RequireStandbyVerification
	result.APIStandbyReceiptRequired = approved.RequireAPIStandbyReceipt
	result.ArchiveResourceBindingRequired = approved.RequireArchiveResourceBinding
	result.ClientReceiptBindingRequired = approved.RequireClientReceiptBinding
	if approved.RequireAPIStandbyReceipt && policy.RequireAPIRevision {
		result.expectedAPIRevision = policy.Revision
	}
	expected, _, err := result.collect(report)
	if err != nil {
		return nil, invalid
	}
	receipts, valid := readRecoveryArchiveExport(archiveExport, approved.Source, report, timeline.DisruptedAt)
	if !valid {
		return nil, invalid
	}
	// 发布门禁需要同时核对恢复终态，以便验证创建操作后续分配的目标。
	result.evaluate(expected, receipts, false)
	if !result.Passed {
		return &result, "recovery_admission_coverage_failed"
	}
	if len(expected) != len(effects) {
		result.Passed = false
		return &result, "recovery_admission_operation_set_mismatch"
	}
	for _, item := range expected {
		effect, found := effects[item.id]
		if !found {
			result.Passed = false
			return &result, "recovery_admission_operation_set_mismatch"
		}
		receipt := receipts[item.id]
		scope := manifest.Requests[item.index-1].Expected[item.position]
		terminalScope := operationAdmissionScope{Account: effect.account, Region: effect.region, Action: effect.action,
			AssetID: effect.assetID, ResourceKind: provider.Kind(effect.resourceKind), VolumeID: effect.volumeID}
		var issue string
		switch {
		case receipt.Account != scope.Account || receipt.Region != scope.Region || receipt.Action != scope.Action ||
			receipt.Account != effect.account || receipt.Region != effect.region || receipt.Action != effect.action || receipt.ResourceKind != effect.resourceKind:
			issue = "recovery_admission_scope_mismatch"
		case !receipt.AcceptedAt.Equal(effect.acceptedAt):
			issue = "recovery_admission_timestamp_mismatch"
		case !scope.matches(terminalScope):
			issue = "recovery_admission_target_mismatch"
		case approved.RequireArchiveResourceBinding && receipt.AssetID == nil:
			issue = "recovery_admission_archive_target_unverified"
		case receipt.AssetID != nil && (*receipt.VolumeID != effect.volumeID ||
			((*receipt.AssetID != "" || scope.AssetID != "") && *receipt.AssetID != effect.assetID)):
			issue = "recovery_admission_archive_target_mismatch"
		case approved.RequireClientReceiptBinding && (item.clientDigest == "" || receipt.AssetID == nil):
			issue = "recovery_admission_client_receipt_unverified"
		case item.clientDigest != "" && receipt.AssetID != nil:
			if matchesRecoveryClientReceipt(item.clientDigest, receipt, effect.assetID) {
				result.Counts.ClientReceiptsMatched++
			} else {
				issue = "recovery_admission_client_receipt_mismatch"
			}
		}
		if issue != "" {
			result.Passed = false
			result.Findings = append(result.Findings, admissionAuditEntry{Index: item.index, OperationID: item.id, State: issue})
			return &result, issue
		}
	}
	if approved.RequireClientReceiptBinding {
		// 解冻证明记录嵌入对象的字节。归档引用的完整文件摘要仍单独核对。
		result.clientReportObjectSHA256 = releaseSHA256(bytes.TrimSpace(clientReport))
	}
	return &result, ""
}

func matchesRecoveryClientReceipt(digest string, archive delivery.ArchivedAdmission, terminalAssetID string) bool {
	receipt := archivedOperationReceipt(archive.AdmissionEvent)
	if receipt.digest() == digest {
		return true
	}
	// 归档早于创建分配资产 ID 时，也允许使用经恢复终态核验的实际 ID。
	if receipt.AssetID == "" && terminalAssetID != "" {
		receipt.AssetID = terminalAssetID
		return receipt.digest() == digest
	}
	return false
}

func validRecoveryAdmissionPlan(manifest operationAdmissionManifest, report operationAdmissionReport) bool {
	if !report.From.Equal(manifest.StartAt) || !report.Until.Equal(manifest.StartAt.Add(time.Duration(manifest.DurationSeconds)*time.Second)) ||
		report.Rate != manifest.Rate || report.Workers != manifest.Workers || len(report.Samples) != len(manifest.Requests) {
		return false
	}
	for i, sample := range report.Samples {
		request := manifest.Requests[i]
		at := report.From.Add(time.Duration(i) * time.Second / time.Duration(manifest.Rate))
		if sample.Case != request.Case || (sample.SentAt != nil && sample.SentAt.Before(at)) {
			return false
		}
		if (sample.State == "accepted" || sample.State == "duplicate_receipt") &&
			(len(sample.OperationIDs) != len(request.Expected) || (sample.BatchID != "") != (request.Command == "submit-batch")) {
			return false
		}
	}
	return true
}

func readRecoveryArchiveExport(data []byte, source string, report operationAdmissionReport, cutoff time.Time) (map[string]delivery.ArchivedAdmission, bool) {
	var document delivery.AdmissionExport
	through := report.Until
	if cutoff.Before(through) {
		through = cutoff
	}
	if !models.DecodeUniqueJSONObject(data, &document, true) || document.Version != 1 || document.Source != source ||
		document.From.IsZero() || document.From.After(report.From) || document.Through.Before(through) ||
		document.Receipts == nil || len(document.Receipts) > operations.MaxRecoveryProofOperations {
		return nil, false
	}
	receipts := make(map[string]delivery.ArchivedAdmission, len(document.Receipts))
	deliveries := make(map[string]bool, len(document.Receipts))
	for _, receipt := range document.Receipts {
		if !receipt.Valid() || receipt.Tenant != report.Tenant || receipt.Project != report.Project || !validReleaseHex(receipt.BodySHA256, sha256.Size) ||
			receipt.AcceptedAt.Before(document.From) || receipt.AcceptedAt.After(document.Through) || receipt.ReceivedAt.IsZero() ||
			(receipt.ConfirmedAt != nil && receipt.ConfirmedAt.Before(receipt.ReceivedAt)) ||
			(receipt.StandbyVerifiedAt != nil && (receipt.ConfirmedAt == nil || receipt.StandbyVerifiedAt.Before(*receipt.ConfirmedAt))) ||
			receipts[receipt.OperationID].OperationID != "" || deliveries[receipt.DeliveryID] {
			return nil, false
		}
		receipts[receipt.OperationID], deliveries[receipt.DeliveryID] = receipt, true
	}
	return receipts, true
}
