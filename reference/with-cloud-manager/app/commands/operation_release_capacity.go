package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type releaseCapacityPolicy struct {
	From                             time.Time                              `json:"from"`
	Until                            time.Time                              `json:"until"`
	AssetWorkloadSHA256              string                                 `json:"asset_workload_sha256"`
	AdmissionWorkloadSHA256          string                                 `json:"admission_workload_sha256"`
	InventoryDispatch                *releaseDispatchPolicy                 `json:"inventory_dispatch,omitempty"`
	AdmissionArchive                 *releaseCapacityAdmissionArchivePolicy `json:"admission_archive,omitempty"`
	WorkerLoss                       []releaseCapacityWorkerLossPlan        `json:"worker_loss,omitempty"`
	RequireInventoryContinuity       bool                                   `json:"require_inventory_continuity,omitempty"`
	RequireWorkloadAPIRevision       bool                                   `json:"require_workload_api_revision,omitempty"`
	RequireExportPressure            bool                                   `json:"require_export_pressure,omitempty"`
	RequireOperationTargetBinding    bool                                   `json:"require_operation_target_binding,omitempty"`
	RequireOperationResourceBinding  bool                                   `json:"require_operation_resource_binding,omitempty"`
	RequireOperationProviderCoverage bool                                   `json:"require_operation_provider_coverage,omitempty"`
}

func (p releaseCapacityPolicy) valid(from, until time.Time) bool {
	window := operations.LatencyFilter{From: p.From, Until: p.Until}
	return window.Valid() && p.Until.Sub(p.From) <= 600*time.Second && !p.From.Before(from) && !p.Until.After(until) &&
		validReleaseHex(p.AssetWorkloadSHA256, 32) && validReleaseHex(p.AdmissionWorkloadSHA256, 32) &&
		(!p.RequireExportPressure || p.RequireWorkloadAPIRevision) &&
		(p.AdmissionArchive == nil || (p.RequireWorkloadAPIRevision && releaseIdentifier(p.AdmissionArchive.Source))) &&
		(p.WorkerLoss == nil || (p.AdmissionArchive != nil && validCapacityWorkerLossPlans(p.WorkerLoss))) &&
		(p.InventoryDispatch == nil || (p.InventoryDispatch.valid() &&
			(!p.InventoryDispatch.RequireScopeBinding || p.RequireInventoryContinuity) &&
			(p.RequireExportPressure || (!p.InventoryDispatch.RequireExportOverlap && !p.InventoryDispatch.RequirePeerClaimOverlap))))
}

type releaseCapacityArchive struct {
	AssetWorkload        releaseArtifact  `json:"asset_workload"`
	AssetReport          releaseArtifact  `json:"asset_report"`
	AdmissionWorkload    releaseArtifact  `json:"admission_workload"`
	AdmissionReport      releaseArtifact  `json:"admission_report"`
	InventoryDispatchLog *releaseArtifact `json:"inventory_dispatch_log,omitempty"`
	AdmissionArchive     *releaseArtifact `json:"admission_archive,omitempty"`
	WorkerLoss           *releaseArtifact `json:"worker_loss,omitempty"`
}

type capacityArchiveArtifact struct {
	role string
	ref  *releaseArtifact
}

func (a *releaseCapacityArchive) artifacts() []capacityArchiveArtifact {
	files := []capacityArchiveArtifact{
		{role: "asset_workload", ref: &a.AssetWorkload},
		{role: "asset_report", ref: &a.AssetReport},
		{role: "admission_workload", ref: &a.AdmissionWorkload},
		{role: "admission_report", ref: &a.AdmissionReport},
	}
	if a.InventoryDispatchLog != nil {
		files = append(files, capacityArchiveArtifact{role: "inventory_dispatch_log", ref: a.InventoryDispatchLog})
	}
	if a.AdmissionArchive != nil {
		files = append(files, capacityArchiveArtifact{role: "admission_archive", ref: a.AdmissionArchive})
	}
	if a.WorkerLoss != nil {
		files = append(files, capacityArchiveArtifact{role: "worker_loss", ref: a.WorkerLoss})
	}
	return files
}

func (a *releaseCapacityArchive) matches(policy *releaseCapacityPolicy, allowMissingDigest bool) bool {
	if a == nil || policy == nil {
		return a == nil && policy == nil
	}
	if (a.InventoryDispatchLog != nil) != (policy.InventoryDispatch != nil) || (a.AdmissionArchive != nil) != (policy.AdmissionArchive != nil) ||
		(a.WorkerLoss != nil) != (len(policy.WorkerLoss) > 0) {
		return false
	}
	files := a.artifacts()
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		ref := file.ref
		if !validReleaseArtifactPath(ref.Path) || seen[ref.Path] {
			return false
		}
		if (!allowMissingDigest || ref.SHA256 != "") && !validReleaseHex(ref.SHA256, sha256.Size) {
			return false
		}
		seen[ref.Path] = true
	}
	return true
}

type releaseCapacityResult struct {
	From                      time.Time                         `json:"from"`
	Until                     time.Time                         `json:"until"`
	Cases                     []releaseCapacityCaseResult       `json:"cases,omitempty"`
	InventoryDispatch         *releaseDispatchResult            `json:"inventory_dispatch,omitempty"`
	InventoryContinuity       []releaseInventoryContinuityCase  `json:"inventory_continuity,omitempty"`
	AdmissionArchive          *admissionArchiveAudit            `json:"admission_archive,omitempty"`
	WorkerLoss                []releaseCapacityWorkerLossResult `json:"worker_loss,omitempty"`
	WorkloadAPIRevision       string                            `json:"workload_api_revision,omitempty"`
	ExportPressure            *assetCapacityExportEvidence      `json:"export_pressure,omitempty"`
	MissingOperationProviders []string                          `json:"missing_operation_providers,omitempty"`
	Issues                    []string                          `json:"issues"`
	Passed                    bool                              `json:"passed"`
}

type releaseCapacityCaseResult struct {
	Name                     string                             `json:"name"`
	OperationIDsSHA256       string                             `json:"operation_ids_sha256"`
	OperationTargetsSHA256   string                             `json:"operation_targets_sha256,omitempty"`
	OperationResourcesSHA256 string                             `json:"operation_resources_sha256,omitempty"`
	Accepted                 int                                `json:"accepted"`
	Issue                    string                             `json:"issue,omitempty"`
	WorkerRevisionEvidence   *operations.WorkerRevisionEvidence `json:"worker_revision_evidence,omitempty"`
}

func verifyReleaseCapacity(ctx context.Context, archive releaseArchive, base, project *url.URL, policy operationReleasePolicy,
	files releaseCapacityArchive, records map[string]operationEvidenceRecord, verified map[string]releaseVerifiedOperation,
	token string, transport http.RoundTripper,
) *releaseCapacityResult {
	window := policy.Capacity
	result := &releaseCapacityResult{From: window.From.UTC(), Until: window.Until.UTC(), Issues: []string{}}
	assetData, assetInputOK := archive.readVerified(files.AssetWorkload)
	admissionData, admissionInputOK := archive.readVerified(files.AdmissionWorkload)
	assetJSON, assetReportOK := archive.readVerified(files.AssetReport)
	admissionJSON, admissionReportOK := archive.readVerified(files.AdmissionReport)
	if !assetInputOK || !admissionInputOK || !assetReportOK || !admissionReportOK {
		result.Issues = append(result.Issues, "capacity_archive_unverified")
		return result
	}
	assets, digest, err := ReadAssetCapacityManifest(bytes.NewReader(assetData), policy.Tenant, policy.Project)
	if err != nil || digest != window.AssetWorkloadSHA256 || !validReleaseAssetWorkload(assets, *window) {
		result.Issues = append(result.Issues, "asset_workload_mismatch")
		return result
	}
	// Asset-operation evidence is only collected after the settle moment, so the capacity
	// window end plus settle must fall strictly before the release window end; otherwise the
	// ledger query's AsOf inevitably exceeds policy.Until even for valid evidence and the gate
	// fails with the misleading asset_report_mismatch. Surface a specific issue code instead.
	if !window.Until.Add(time.Duration(assets.Operations.SettleSeconds) * time.Second).Before(policy.Until) {
		result.Issues = append(result.Issues, "capacity_settle_window_exceeds_release")
		return result
	}
	admission, digest, err := readOperationAdmissionManifest(bytes.NewReader(admissionData), base, policy.Tenant, policy.Project)
	if err != nil || digest != window.AdmissionWorkloadSHA256 || !admission.StartAt.Equal(window.From) ||
		admission.DurationSeconds != assets.DurationSeconds ||
		((window.RequireOperationTargetBinding || window.RequireOperationResourceBinding) && !admission.hasExplicitTargets(window.RequireOperationResourceBinding)) {
		result.Issues = append(result.Issues, "admission_workload_mismatch")
		return result
	}
	if window.RequireWorkloadAPIRevision && (assets.APIRevision != policy.Revision || admission.APIRevision != policy.Revision) {
		result.Issues = append(result.Issues, "capacity_workload_api_revision_mismatch")
		return result
	}
	if _, _, err := planOperationAdmission(admission, base, window.From, window.Until); err != nil {
		result.Issues = append(result.Issues, "admission_workload_mismatch")
		return result
	}
	monitor, err := prepareCapacityInventory(assets.Inventory, project, policy.Tenant, policy.Project, token, transport)
	if err != nil {
		result.Issues = append(result.Issues, "asset_workload_mismatch")
		return result
	}
	assetReport, valid := releaseAssetReport(assetJSON, base, policy, assets, monitor)
	if !valid {
		result.Issues = append(result.Issues, "asset_report_mismatch")
		return result
	}
	saved := assetReport.Operations
	var admissionReport operationAdmissionReport
	if !models.DecodeUniqueJSONObject(admissionJSON, &admissionReport, false) {
		result.Issues = append(result.Issues, "admission_report_mismatch")
		return result
	}
	receipts, valid := releaseAdmissionReceipts(admissionReport, base, policy, admission)
	if !valid {
		result.Issues = append(result.Issues, "admission_report_mismatch")
		return result
	}
	if !capacityCoversCases(policy.Cases, records, saved.Cases, receipts) {
		result.Issues = append(result.Issues, "capacity_scope_mismatch")
		return result
	}
	if window.RequireOperationProviderCoverage {
		result.MissingOperationProviders = missingCapacityOperationProviders(assets.Inventory, saved.Cases)
		if len(result.MissingOperationProviders) > 0 {
			result.Issues = append(result.Issues, "capacity_operation_provider_coverage_missing")
			return result
		}
	}
	if window.RequireWorkloadAPIRevision {
		result.WorkloadAPIRevision = policy.Revision
	}
	result.ExportPressure = assetReport.ExportPressure
	result.Passed = true
	if window.AdmissionArchive != nil {
		var issue string
		result.AdmissionArchive, issue = verifyCapacityAdmissionArchive(archive, policy, files, admission, admissionReport)
		if issue != "" {
			result.Issues = append(result.Issues, issue)
			result.Passed = false
		}
	}
	if files.WorkerLoss != nil {
		var issue string
		result.WorkerLoss, issue = verifyCapacityWorkerLoss(archive, policy, files, admissionReport, verified)
		if issue != "" {
			result.Issues = append(result.Issues, issue)
			result.Passed = false
		}
	}
	if window.RequireInventoryContinuity {
		result.InventoryContinuity = verifyReleaseInventoryContinuity(ctx, monitor, assetReport.Inventory)
		if slices.ContainsFunc(result.InventoryContinuity, func(check releaseInventoryContinuityCase) bool { return check.Issue != "" }) {
			result.Issues = append(result.Issues, "capacity_inventory_continuity_failed")
			result.Passed = false
		}
	}
	if window.InventoryDispatch != nil {
		var bindings map[string]string
		if window.InventoryDispatch.RequireScopeBinding {
			last := assetReport.Inventory.Rounds[len(assetReport.Inventory.Rounds)-1]
			bindings = make(map[string]string, len(last.Providers))
			for _, provider := range last.Providers {
				bindings[provider.Provider] = provider.Sample.ScopeBindingFingerprint
			}
		}
		result.InventoryDispatch = verifyReleaseDispatch(ctx, archive, *window, *files.InventoryDispatchLog, assets,
			policy.Tenant, policy.Revision, bindings, assetReport.ExportPressure)
		if !result.InventoryDispatch.Passed {
			result.Issues = append(result.Issues, "capacity_dispatch_failed")
			result.Passed = false
		}
	}
	target := project.JoinPath("operation-latency")
	gate := OperationLatencyGateManifest{Tenant: policy.Tenant, Project: policy.Project, From: saved.From, Until: saved.Until}
	for _, resultCase := range saved.Cases {
		cohort := resultCase.Case
		cohortReceipts := receipts[capacityCohortKey(cohort.Account, cohort.Region, cohort.Action)]
		check := releaseCapacityCaseEvidence(cohort.Name, cohortReceipts, window)
		query := cohort.Target(target, gate.From, gate.Until)
		params := query.Query()
		params.Set("operation_ids_sha256", "true")
		if window.RequireOperationTargetBinding {
			params.Set("operation_targets_sha256", "true")
		}
		if window.RequireOperationResourceBinding {
			params.Set("operation_resources_sha256", "true")
		}
		if policy.RequireWorkerRevision {
			params.Set("worker_revision", policy.Revision)
		}
		query.RawQuery = params.Encode()
		var current operations.LatencyReport
		switch {
		case !readReleaseAPI(ctx, query, token, transport, &current) || !matchesOperationLatencyCase(current, gate, cohort) || current.AsOf.Before(saved.SettledAfter):
			check.Issue = "capacity_ledger_unverified"
		case resultCase.Observed.Accepted != int64(check.Accepted) || current.Summary.Accepted != int64(check.Accepted) || current.OperationIDsSHA256 != check.OperationIDsSHA256:
			check.Issue = "capacity_operation_set_mismatch"
		case window.RequireOperationTargetBinding && !validReleaseHex(current.OperationTargetsSHA256, 32):
			check.Issue = "capacity_operation_target_unverified"
		case window.RequireOperationTargetBinding && current.OperationTargetsSHA256 != check.OperationTargetsSHA256:
			check.Issue = "capacity_operation_target_mismatch"
		case window.RequireOperationResourceBinding && !validReleaseHex(current.OperationResourcesSHA256, 32):
			check.Issue = "capacity_operation_resource_unverified"
		case window.RequireOperationResourceBinding && current.OperationResourcesSHA256 != check.OperationResourcesSHA256:
			check.Issue = "capacity_operation_resource_mismatch"
		case len(latencyGateIssues(cohort, current.Summary)) != 0:
			check.Issue = "capacity_ledger_threshold_failed"
		case policy.RequireWorkerRevision:
			check.WorkerRevisionEvidence = releaseCapacityWorkerEvidence(current, policy.Revision)
			if check.WorkerRevisionEvidence == nil || check.WorkerRevisionEvidence.Matched == 0 || check.WorkerRevisionEvidence.Unverified != 0 {
				check.Issue = "capacity_worker_revision_unverified"
			}
		}
		result.Cases = append(result.Cases, check)
		result.Passed = result.Passed && check.Issue == ""
	}
	return result
}

func releaseCapacityCaseEvidence(name string, receipts []releaseCapacityReceipt, policy *releaseCapacityPolicy) releaseCapacityCaseResult {
	slices.SortFunc(receipts, func(a, b releaseCapacityReceipt) int { return strings.Compare(a.id, b.id) })
	ids := make([]string, len(receipts))
	for i, receipt := range receipts {
		ids[i] = receipt.id
	}
	result := releaseCapacityCaseResult{Name: name, Accepted: len(ids), OperationIDsSHA256: releaseSHA256([]byte(strings.Join(ids, "\n")))}
	if policy.RequireOperationTargetBinding {
		bindings := make([]string, len(receipts))
		for i, receipt := range receipts {
			bindings[i] = receipt.id + ":" + hex.EncodeToString([]byte(receipt.AssetID))
		}
		result.OperationTargetsSHA256 = releaseSHA256([]byte(strings.Join(bindings, "\n")))
	}
	if policy.RequireOperationResourceBinding {
		bindings := make([]string, len(receipts))
		for i, receipt := range receipts {
			bindings[i] = fmt.Sprintf("%x:%x:%x:%x", receipt.id, receipt.ResourceKind, receipt.AssetID, receipt.VolumeID)
		}
		result.OperationResourcesSHA256 = releaseSHA256([]byte(strings.Join(bindings, "\n")))
	}
	return result
}

func releaseCapacityWorkerEvidence(report operations.LatencyReport, revision string) *operations.WorkerRevisionEvidence {
	evidence := report.WorkerRevisionEvidence
	if evidence == nil || evidence.Revision != revision || evidence.Matched < 0 || evidence.Unverified < 0 ||
		evidence.NotDispatched < 0 || evidence.NotDispatched > report.Summary.Failed ||
		evidence.Matched > report.Summary.Accepted-evidence.NotDispatched ||
		evidence.Unverified != report.Summary.Accepted-evidence.NotDispatched-evidence.Matched {
		return nil
	}
	return evidence
}

func capacityCohortKey(account, region, action string) [3]string {
	return [3]string{account, region, action}
}

func capacityCoversCases(policy []operationReleaseCase, records map[string]operationEvidenceRecord,
	capacity []operationLatencyGateResult, receipts map[[3]string][]releaseCapacityReceipt,
) bool {
	if len(receipts) != len(capacity) {
		return false
	}
	for _, entry := range capacity {
		c := entry.Case
		cohortReceipts := receipts[capacityCohortKey(c.Account, c.Region, c.Action)]
		if len(cohortReceipts) == 0 {
			return false
		}
		approved := slices.ContainsFunc(policy, func(p operationReleaseCase) bool {
			return p.Provider == c.Provider && p.Account == c.Account && p.Region == c.Region && p.Action == c.Action &&
				p.ExpectedStatus == "succeeded" && slices.ContainsFunc(cohortReceipts, func(r releaseCapacityReceipt) bool { return r.id == records[p.Name].Operation })
		})
		if !approved {
			return false
		}
	}
	return true
}

func missingCapacityOperationProviders(inventory *AssetCapacityInventoryManifest, cohorts []operationLatencyGateResult) []string {
	operationScopes := make(map[[3]string]bool, len(cohorts))
	for _, entry := range cohorts {
		cohort := entry.Case
		operationScopes[[3]string{cohort.Provider, cohort.Account, cohort.Region}] = true
	}
	covered := make(map[string]bool)
	for _, scope := range inventory.Scopes {
		covered[scope.Provider] = covered[scope.Provider] || operationScopes[[3]string{scope.Provider, scope.Account, scope.Region}]
	}
	var missing []string
	for provider, present := range covered {
		if !present {
			missing = append(missing, provider)
		}
	}
	slices.Sort(missing)
	return missing
}

func matchesCapacityBase(archived string, wanted *url.URL) bool {
	return strings.TrimSuffix(archived, "/") == strings.TrimSuffix(wanted.String(), "/")
}
