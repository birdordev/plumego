package commands

import (
	"math"
	"net/url"
	"slices"
	"time"
)

type releaseCapacityAdmissionArchivePolicy struct {
	Source                     string `json:"source"`
	RequireStandbyVerification bool   `json:"require_standby_verification,omitempty"`
}

type releaseCapacityReceipt struct {
	id string
	operationAdmissionScope
}

func (m operationAdmissionManifest) hasExplicitTargets(bindResources bool) bool {
	for _, request := range m.Requests {
		for _, expected := range request.Expected {
			if expected.AssetID == "" || (bindResources && !expected.validResourceTarget()) {
				return false
			}
		}
	}
	return true
}

func releaseAdmissionReceipts(report operationAdmissionReport, base *url.URL, policy operationReleasePolicy,
	manifest operationAdmissionManifest,
) (map[[3]string][]releaseCapacityReceipt, bool) {
	window := policy.Capacity
	maxP95 := 0
	for _, c := range manifest.Cases {
		maxP95 = max(maxP95, c.MaxP95MS)
	}
	plan := AssetArrivalPlan(manifest.DurationSeconds, manifest.Rate, manifest.Workers, time.Duration(maxP95)*time.Millisecond)
	if !matchesCapacityBase(report.APIBase, base) || report.Version != 1 ||
		report.Tenant != policy.Tenant || report.Project != policy.Project || report.ManifestSHA256 != window.AdmissionWorkloadSHA256 ||
		!report.From.Equal(window.From) || !report.Until.Equal(window.Until) || report.FinishedAt.After(policy.Until) ||
		report.APIRevision != manifest.APIRevision || report.UnverifiedAPIResponses != 0 ||
		report.Interrupted || !report.ThresholdMet || report.Rate != manifest.Rate || report.Workers != manifest.Workers ||
		report.QueueLimit != plan.waiting || len(report.Samples) != len(manifest.Requests) {
		return nil, false
	}
	receipts := make(map[[3]string][]releaseCapacityReceipt)
	for i, request := range manifest.Requests {
		sample := &report.Samples[i]
		at := window.From.Add(time.Duration(i) * time.Second / time.Duration(manifest.Rate))
		if sample.Case != request.Case || sample.State != "accepted" || len(sample.OperationIDs) != len(request.Expected) ||
			(request.Command == "submit-batch" && !releaseIdentifier(sample.BatchID)) ||
			(request.Command != "submit-batch" && sample.BatchID != "") {
			return nil, false
		}
		observedAt, valid := observedAdmissionResponse(report, i, *sample)
		if !valid || sample.SentAt.Before(at) || math.Abs(sample.QueueMS-durationMS(sample.SentAt.Sub(at))) > 0.001 {
			return nil, false
		}
		sample.rtt = observedAt.Sub(*sample.SentAt)
		for j, id := range sample.OperationIDs {
			if !releaseIdentifier(id) {
				return nil, false
			}
			expected := request.Expected[j]
			key := capacityCohortKey(expected.Account, expected.Region, expected.Action)
			receipts[key] = append(receipts[key], releaseCapacityReceipt{id: id, operationAdmissionScope: expected})
		}
	}
	saved := report.Cases
	report.Cases = nil
	report.summarize(manifest.Cases)
	return receipts, report.ThresholdMet && slices.Equal(report.Cases, saved)
}

func verifyCapacityAdmissionArchive(archive releaseArchive, policy operationReleasePolicy, files releaseCapacityArchive,
	manifest operationAdmissionManifest, report operationAdmissionReport,
) (*admissionArchiveAudit, string) {
	const invalid = "capacity_admission_archive_unverified"
	data, ok := archive.readVerified(*files.AdmissionArchive)
	if !ok {
		return nil, invalid
	}
	approved := policy.Capacity.AdmissionArchive
	byID, valid := readRecoveryArchiveExport(data, approved.Source, report, policy.Until)
	if !valid {
		return nil, invalid
	}
	result := newAdmissionArchiveAudit(report, approved.Source, files.AdmissionReport.SHA256, policy.Until)
	result.StandbyVerificationRequired = approved.RequireStandbyVerification
	result.ClientReceiptBindingRequired = true
	expected, _, err := result.collect(report)
	if err != nil {
		return nil, invalid
	}
	result.evaluate(expected, byID, true)
	for _, item := range expected {
		receipt, found := byID[item.id]
		if !found || receipt.AssetID == nil {
			continue
		}
		planned := manifest.Requests[item.index-1].Expected[item.position]
		var issue string
		switch {
		case !planned.matches(archivedOperationReceipt(receipt.AdmissionEvent).operationAdmissionScope):
			issue = "capacity_admission_archive_scope_mismatch"
		case receipt.AcceptedAt.After(report.Samples[item.index-1].observedAt()):
			issue = "capacity_admission_archive_timestamp_mismatch"
		}
		if issue != "" {
			result.Counts.Conflicts++
			result.Findings = append(result.Findings, admissionAuditEntry{Index: item.index, OperationID: item.id, State: issue})
			result.Passed = false
		}
	}
	if !result.Passed {
		return &result, "capacity_admission_archive_failed"
	}
	return &result, ""
}
