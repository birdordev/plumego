package commands

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

const (
	maxReleasePolicy   = 128 << 10
	maxReleaseEvidence = 256 << 10
)

type operationReleaseReport struct {
	From                   time.Time                      `json:"from"`
	Until                  time.Time                      `json:"until"`
	Revision               string                         `json:"revision"`
	Environment            string                         `json:"environment"`
	Tenant                 string                         `json:"tenant"`
	Project                string                         `json:"project"`
	PolicySHA256           string                         `json:"policy_sha256"`
	EvidenceSHA256         string                         `json:"evidence_sha256"`
	Cases                  []operationReleaseResult       `json:"cases"`
	Capacity               *releaseCapacityResult         `json:"capacity,omitempty"`
	ProjectIsolation       *releaseProjectIsolationResult `json:"project_isolation,omitempty"`
	CloudPreflight         []releaseCloudPreflightResult  `json:"cloud_preflight,omitempty"`
	Recovery               []releaseRecoveryResult        `json:"recovery,omitempty"`
	RolloutCoverage        *releaseRolloutCoverage        `json:"rollout_coverage,omitempty"`
	RolloutSnapshotIssue   string                         `json:"rollout_snapshot_issue,omitempty"`
	APIRevisionVerified    *bool                          `json:"api_revision_verified,omitempty"`
	WorkerRevisionRequired bool                           `json:"worker_revision_required,omitempty"`
	Version                int                            `json:"version"`
	Passed                 bool                           `json:"passed"`

	InstanceLifecycles     []releaseInstanceLifecycleResult `json:"instance_lifecycles,omitempty"`
	NodeMaintenance        []releaseNodeMaintenanceResult   `json:"node_maintenance,omitempty"`
	RedfishHandoffs        []releaseRedfishHandoffResult    `json:"redfish_handoffs,omitempty"`
	RedfishEventDeliveries []releaseRedfishDeliveryResult   `json:"redfish_event_deliveries,omitempty"`

	InventoryPreservation         *releaseInventoryPreservationResult `json:"inventory_preservation,omitempty"`
	BillingClose                  *releaseBillingCloseResult          `json:"billing_close,omitempty"`
	PreflightBindingSnapshotIssue string                              `json:"preflight_binding_snapshot_issue,omitempty"`
}

type operationReleaseResult struct {
	Case                    operationReleaseCase                `json:"case"`
	Operation               string                              `json:"operation_id"`
	ProviderAPIVersion      string                              `json:"provider_api_version"`
	Issues                  []string                            `json:"issues"`
	Passed                  bool                                `json:"passed"`
	RolloutBinding          *operations.OperationRolloutBinding `json:"rollout_binding,omitempty"`
	WorkloadIsolation       *releaseWorkloadIsolationResult     `json:"workload_isolation,omitempty"`
	WorkloadAccessPreflight *releaseWorkloadPreflightResult     `json:"workload_access_preflight,omitempty"`
	WorkloadConvergence     *releaseWorkloadConvergenceResult   `json:"workload_convergence,omitempty"`
	WorkloadRestart         *releaseWorkloadRestartResult       `json:"workload_restart,omitempty"`
	CronJobSuspension       *releaseCronJobSuspensionResult     `json:"cronjob_suspension,omitempty"`
	CronJobResume           *releaseCronJobResumeResult         `json:"cronjob_resume,omitempty"`
	NodeDrain               *releaseNodeDrainResult             `json:"node_drain,omitempty"`
	NodeScheduling          *releaseNodeSchedulingResult        `json:"node_scheduling,omitempty"`
	RedfishPower            *releaseRedfishChangeResult         `json:"redfish_power,omitempty"`
	RedfishPXE              *releaseRedfishChangeResult         `json:"redfish_pxe,omitempty"`
	RedfishDeployment       *releaseRedfishDeploymentResult     `json:"redfish_deployment,omitempty"`
	WorkloadRestore         *releaseWorkloadRestoreResult       `json:"workload_restore,omitempty"`
	ReceiptLossWitness      *releaseReceiptLossWitnessResult    `json:"receipt_loss_witness,omitempty"`
	RecoveryTimings         *releaseRecoveryTimings             `json:"recovery_timings,omitempty"`
}

func runOperationReleaseGate(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations verify-release", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	archivePath := flags.String("artifacts", "", "")
	signaturePath := flags.String("signature", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || *archivePath == "" || *signaturePath == "" {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	policyBytes, err := readReleaseFile(*policyPath, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, key, err := readOperationReleasePolicy(policyBytes, base, args[0], args[1])
	if err != nil {
		return err
	}
	signature, err := readReleaseFile(*signaturePath, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	if input == nil {
		return errors.New("operation release evidence is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, maxReleaseEvidence+1))
	if err != nil || len(payload) == 0 || len(payload) > maxReleaseEvidence {
		return errors.New("cannot read bounded operation release evidence")
	}
	policyDigest := releaseSHA256(policyBytes)
	records, bundle, err := readSignedOperationEvidence(payload, signature, key, policyDigest, policy)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open operation release archive")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	report, err := evaluateOperationRelease(ctx, base, policy, bundle, records, archive, releaseSHA256(payload), token, transport)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("operation release evidence did not pass")
	}
	return nil
}

func evaluateOperationRelease(ctx context.Context, base *url.URL, policy operationReleasePolicy, bundle signedOperationEvidence,
	records map[string]operationEvidenceRecord, archive releaseArchive, evidenceDigest, token string, transport http.RoundTripper,
) (operationReleaseReport, error) {
	project := operationReleaseProject(base, policy)
	report := operationReleaseReport{Version: 1, From: policy.From, Until: policy.Until, Revision: policy.Revision,
		Environment: policy.Environment, Tenant: policy.Tenant, Project: policy.Project, PolicySHA256: bundle.PolicySHA256,
		EvidenceSHA256: evidenceDigest, Cases: make([]operationReleaseResult, 0, len(policy.Cases)),
		WorkerRevisionRequired: policy.RequireWorkerRevision, Passed: true}
	var revisionCheck *releaseRevisionTransport
	if policy.RequireAPIRevision {
		if transport == nil {
			transport = http.DefaultTransport
		}
		revisionCheck = &releaseRevisionTransport{next: transport, expected: policy.Revision}
		transport = revisionCheck
	}
	var rollout *operations.ProjectRolloutSnapshot
	var rolloutRead bool
	currentRollout := func() *operations.ProjectRolloutSnapshot {
		if !rolloutRead {
			rollout = readReleaseRollout(ctx, project, policy, token, transport)
			rolloutRead = true
		}
		return rollout
	}
	if policy.RequireExactRolloutCoverage {
		currentRollout()
	}
	workerLossRequested := bundle.Capacity != nil && bundle.Capacity.WorkerLoss != nil
	if bundle.ProjectIsolation != nil {
		result := verifyReleaseProjectIsolation(archive, base, policy, *bundle.ProjectIsolation)
		report.ProjectIsolation = &result
		report.Passed = report.Passed && result.Passed
	}
	if bundle.InventoryPreservation != nil {
		result := verifyReleaseInventoryPreservation(archive, policy, *bundle.InventoryPreservation)
		report.InventoryPreservation = &result
		report.Passed = report.Passed && result.Passed
	}
	if bundle.BillingClose != nil {
		result := verifyReleaseBillingClose(ctx, archive, project, policy, *bundle.BillingClose, token, transport)
		report.BillingClose = &result
		report.Passed = report.Passed && result.Passed
	}
	providerScopes := make(map[[4]string]bool)
	providerReceipts := releaseRecordedProviderReceipts(policy.Cases, records)
	verifiedOperations := make(map[string]releaseVerifiedOperation, len(policy.Cases))
	for _, c := range policy.Cases {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		entry := records[c.Name]
		issues := operationArtifactIssues(entry, archive)
		if c.ProviderAPIVersion != "" && entry.ProviderAPIVersion != c.ProviderAPIVersion {
			issues = append(issues, "provider_api_version_mismatch")
		}
		var verified releaseVerifiedOperation
		var isolation *releaseWorkloadIsolationResult
		var preflight *releaseWorkloadPreflightResult
		var convergence *releaseWorkloadConvergenceResult
		var restart *releaseWorkloadRestartResult
		var cronJob *releaseCronJobSuspensionResult
		var drain *releaseNodeDrainResult
		var scheduling *releaseNodeSchedulingResult
		var redfishPower *releaseRedfishChangeResult
		var redfishPXE *releaseRedfishChangeResult
		var redfishDeployment *releaseRedfishDeploymentResult
		var receiptLossWitness *releaseReceiptLossWitnessResult
		var recoveryTimings *releaseRecoveryTimings
		if len(issues) == 0 {
			ok, checked := providerScopes[c.scope()]
			if !checked {
				ok = releaseScopeObserved(ctx, project, policy, c, token, transport)
				providerScopes[c.scope()] = ok
			}
			if !ok {
				issues = append(issues, "provider_scope_unverified")
			} else {
				var issue string
				verified, issue = verifyReleaseOperation(ctx, project, policy, c, entry, token, transport)
				if issue != "" {
					issues = append(issues, issue)
				}
			}
		}
		if len(issues) == 0 && c.InstanceResize != nil {
			if issue := releaseInstanceResizeEvidenceIssue(archive, bundle.PolicySHA256, c, entry, verified); issue != "" {
				issues = append(issues, issue)
			}
		}
		if len(issues) == 0 && c.LoadBalancerTLS != nil {
			if issue := releaseLoadBalancerTLSEvidenceIssue(archive, policy, c, entry, verified); issue != "" {
				issues = append(issues, issue)
			}
		}
		if len(issues) == 0 && c.BucketSetting != nil {
			if issue := releaseBucketSettingEvidenceIssue(archive, policy, c, entry, verified); issue != "" {
				issues = append(issues, issue)
			}
		}
		if len(issues) == 0 && c.managedRenameCase() != nil {
			if issue := releaseManagedRenameEvidenceIssue(archive, policy, c, entry, verified); issue != "" {
				issues = append(issues, issue)
			}
		}
		if len(issues) == 0 && c.DatabaseBackup != nil {
			if issue := releaseDatabaseBackupEvidenceIssue(archive, policy, c, entry, verified); issue != "" {
				issues = append(issues, issue)
			}
		}
		if len(issues) == 0 && c.DatabaseRecovery != nil {
			var issue string
			recoveryTimings, issue = verifyReleaseDatabaseRecoveryEvidence(archive, policy, c, entry, verified)
			if issue != "" {
				issues = append(issues, issue)
			}
		}
		if len(issues) == 0 && c.CacheBackup != nil {
			if issue := releaseCacheBackupEvidenceIssue(archive, policy, c, entry, verified); issue != "" {
				issues = append(issues, issue)
			}
		}
		if len(issues) == 0 && c.CacheRecovery != nil {
			var issue string
			recoveryTimings, issue = verifyReleaseCacheRecoveryEvidence(archive, policy, c, entry, verified)
			if issue != "" {
				issues = append(issues, issue)
			}
		}
		if len(issues) == 0 && entry.WorkloadIsolation != nil {
			isolation = verifyReleaseWorkloadIsolation(ctx, archive, base, project, token, transport, policy, c, *entry.WorkloadIsolation)
			if !isolation.Passed {
				issues = append(issues, isolation.Issue)
			}
		}
		if len(issues) == 0 && entry.WorkloadAccessPreflight != nil {
			checked := verifyWorkloadAccessPreflight(archive, policy, c, *entry.WorkloadAccessPreflight, verified.operation)
			preflight = &checked
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && entry.WorkloadConvergence != nil {
			checked := verifyWorkloadConvergence(archive, policy, c, *entry.WorkloadConvergence, verified)
			convergence = &checked
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && entry.WorkloadRestart != nil {
			checked := verifyWorkloadRestartEvidence(archive, policy, c, *entry.WorkloadRestart, verified)
			restart = &checked
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && entry.CronJobSuspension != nil {
			checked := verifyReleaseCronJobSuspensionEvidence(archive, policy, c, *entry.CronJobSuspension, verified)
			cronJob = &checked
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && entry.NodeDrain != nil {
			checked := verifyReleaseNodeDrainEvidence(archive, policy, c, *entry.NodeDrain, verified)
			drain = &checked
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && entry.NodeScheduling != nil {
			checked := verifyReleaseNodeSchedulingEvidence(archive, policy, c, *entry.NodeScheduling, verified)
			scheduling = &checked
			if !checked.Passed {
				issues = append(issues, scheduling.Issue)
			}
		}
		if drain != nil && drain.Passed {
			verified.nodeEvidenceCheckedAt = *drain.CheckedAt
		}
		if scheduling != nil && scheduling.Passed {
			verified.nodeEvidenceCheckedAt = *scheduling.CheckedAt
		}
		if len(issues) == 0 && entry.RedfishPower != nil {
			checked := verifyReleaseRedfishChange(archive, policy, c, *entry.RedfishPower, verified)
			redfishPower = &checked
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && entry.RedfishPXE != nil {
			checked := verifyReleaseRedfishChange(archive, policy, c, *entry.RedfishPXE, verified)
			redfishPXE = &checked
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && entry.RedfishDeployment != nil {
			checked := verifyReleaseRedfishChange(archive, policy, c, entry.RedfishDeployment.releaseRedfishChangeArchive, verified)
			redfishDeployment = &releaseRedfishDeploymentResult{Boot: checked, Issue: checked.Issue,
				StageCase: c.RedfishDeployment.StageCase, DeploymentID: c.RedfishDeployment.DeploymentID,
				InstallationSHA256: entry.RedfishDeployment.Installation.SHA256}
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && entry.ReceiptLossWitnessSignature != nil {
			checked := verifyReleaseReceiptLossWitness(archive, bundle.PolicySHA256, policy, c, entry, verified, providerReceipts)
			receiptLossWitness = &checked
			verified.receiptLossWitnessVerified = checked.Passed
			if !checked.Passed {
				issues = append(issues, checked.Issue)
			}
		}
		if len(issues) == 0 && (policy.RequireRolloutCoverage || len(policy.Recovery) != 0 || policy.RequireWorkloadConvergence || workerLossRequested ||
			len(policy.InstanceLifecycles) != 0 || len(policy.NodeMaintenance) != 0 ||
			(len(policy.CronJobSuspensionPairs) != 0 && c.CronJobSuspension != nil) || c.RedfishPXE != nil || c.RedfishDeployment != nil ||
			approvedRedfishHandoffReclaim(policy, c.Name) != "") {
			verifiedOperations[c.Name] = verified
		}
		report.Cases = append(report.Cases, operationReleaseResult{Case: c, Operation: entry.Operation,
			ProviderAPIVersion: entry.ProviderAPIVersion, Issues: issues, Passed: len(issues) == 0, RolloutBinding: verified.binding,
			WorkloadIsolation: isolation, WorkloadAccessPreflight: preflight, WorkloadConvergence: convergence,
			WorkloadRestart: restart, CronJobSuspension: cronJob, NodeDrain: drain, NodeScheduling: scheduling, RedfishPower: redfishPower, RedfishPXE: redfishPXE,
			RedfishDeployment: redfishDeployment, ReceiptLossWitness: receiptLossWitness, RecoveryTimings: recoveryTimings})
		report.Passed = report.Passed && len(issues) == 0
	}
	if bundle.Capacity != nil {
		report.Capacity = verifyReleaseCapacity(ctx, archive, base, project, policy, *bundle.Capacity, records, verifiedOperations, token, transport)
		report.Passed = report.Passed && report.Capacity.Passed
	}
	releaseRedfishDeploymentCheck{project: project, token: token, transport: transport, policy: policy}.
		verify(ctx, archive, records, verifiedOperations, &report)
	redfishHandoffCheck{base: base, policy: policy, archive: archive, token: token, transport: transport}.
		verify(ctx, bundle.RedfishHandoffs, verifiedOperations, &report)
	if policy.RequireWorkloadConvergence && !verifyWorkloadRestorations(report.Cases, verifiedOperations) {
		report.Passed = false
	}
	for _, plan := range policy.InstanceLifecycles {
		result := verifyReleaseInstanceLifecycle(plan, verifiedOperations, policy.RequireInstanceLifecycleProviderWitness)
		report.InstanceLifecycles = append(report.InstanceLifecycles, result)
		report.Passed = report.Passed && result.Passed
	}
	if !verifyReleaseCronJobSuspensionPairs(policy.CronJobSuspensionPairs, report.Cases, verifiedOperations) {
		report.Passed = false
	}
	for _, plan := range policy.NodeMaintenance {
		result := verifyReleaseNodeMaintenance(plan, verifiedOperations)
		report.NodeMaintenance = append(report.NodeMaintenance, result)
		report.Passed = report.Passed && result.Passed
	}
	for _, recovery := range policy.Recovery {
		var snapshot *operations.ProjectRolloutSnapshot
		if recovery.RequireLiveThawProof {
			snapshot = currentRollout()
		}
		result := verifyReleaseRecovery(archive, policy, recovery, bundle.Recovery, records, verifiedOperations, snapshot)
		report.Recovery = append(report.Recovery, result)
		report.Passed = report.Passed && result.Passed
	}
	preflightArchives := make(map[string]releaseCloudPreflightArchive, len(bundle.CloudPreflight))
	for _, entry := range bundle.CloudPreflight {
		preflightArchives[entry.Name] = entry
	}
	var coveredPreflight map[releasePreflightScope]bool
	if policy.RequireRolloutPreflightCoverage {
		coveredPreflight = make(map[releasePreflightScope]bool)
	}
	inventoryReads := releasePreflightInventoryReads{
		read: func(accounts []string, minimum time.Time) *identity.ProjectAccountBindingEvidence {
			return readReleasePreflightBindings(ctx, project, policy, token, transport, accounts, minimum)
		}}
	bindings := releasePreflightBindingReaders{rollout: currentRollout, inventory: inventoryReads.observe}
	for _, approved := range policy.CloudPreflight {
		result := verifyReleaseCloudPreflight(archive, policy, approved, preflightArchives[approved.Name], bindings, coveredPreflight)
		report.CloudPreflight = append(report.CloudPreflight, result)
		report.Passed = report.Passed && result.Passed
	}
	recheckRollout := rolloutRead
	if policy.RequireRolloutCoverage {
		report.RolloutCoverage = verifyReleaseRollout(currentRollout(), policy.Cases, verifiedOperations, coveredPreflight, policy.RequireExactRolloutCoverage)
		report.Passed = report.Passed && report.RolloutCoverage.Passed
	}
	redfishDeliveryCheck{project: project, token: token, transport: transport}.
		verify(ctx, archive, policy, bundle.RedfishEventDeliveries, &report)
	recheckBindings := func() {
		if report.Passed {
			report.PreflightBindingSnapshotIssue = inventoryReads.recheck(rollout)
			report.Passed = report.PreflightBindingSnapshotIssue == ""
		}
	}
	if policy.RequireExactRolloutCoverage {
		recheckBindings()
	}
	if report.Passed && recheckRollout && rollout != nil {
		latest := readReleaseRollout(ctx, project, policy, token, transport)
		switch {
		case latest == nil:
			report.RolloutSnapshotIssue = "rollout_snapshot_unverified"
		case !sameReleaseRollout(rollout, latest):
			report.RolloutSnapshotIssue = "rollout_snapshot_changed"
		case policy.RequireExactRolloutCoverage && !latest.AsOf.After(rollout.AsOf):
			report.RolloutSnapshotIssue = "rollout_snapshot_not_advanced"
		}
		report.Passed = report.RolloutSnapshotIssue == ""
		if report.Passed {
			rollout = latest
		}
		if coverage := report.RolloutCoverage; coverage != nil {
			coverage.Passed = report.Passed
			if report.Passed {
				coverage.AsOf = &latest.AsOf
			} else {
				coverage.Issues = append(coverage.Issues, releaseRolloutIssue{Code: report.RolloutSnapshotIssue})
			}
		}
	}
	if !policy.RequireExactRolloutCoverage {
		recheckBindings()
	}
	if revisionCheck != nil {
		verified := revisionCheck.verified()
		report.APIRevisionVerified = &verified
		report.Passed = report.Passed && verified
	}
	return report, ctx.Err()
}

func operationReleaseProject(base *url.URL, policy operationReleasePolicy) *url.URL {
	return base.JoinPath("v1", "tenants", url.PathEscape(policy.Tenant), "projects", url.PathEscape(policy.Project))
}

func operationArtifactIssues(entry operationEvidenceRecord, archive releaseArchive) []string {
	issues := []string{}
	for _, file := range []struct {
		artifact releaseArtifact
		issue    string
	}{
		{entry.LoadProfile, "load_profile_unverified"},
		{entry.RawResult, "raw_result_unverified"},
		{entry.Rollback, "rollback_unverified"},
	} {
		if !archive.verify(file.artifact) {
			issues = append(issues, file.issue)
		}
	}
	for _, counter := range entry.Failures.counters() {
		if *counter.value != 0 {
			issues = append(issues, counter.name)
		}
	}
	return issues
}

func releaseScopeObserved(ctx context.Context, project *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	token string, transport http.RoundTripper) bool {
	cohort := OperationLatencyGateCase{Provider: c.Provider, Account: c.Account, Region: c.Region, Action: c.Action}
	target := cohort.Target(project.JoinPath("operation-latency"), policy.From, policy.Until)
	var snapshot operations.LatencyReport
	if !readReleaseAPI(ctx, target, token, transport, &snapshot) {
		return false
	}
	window := OperationLatencyGateManifest{Tenant: policy.Tenant, Project: policy.Project, From: policy.From, Until: policy.Until}
	return matchesOperationLatencyCase(snapshot, window, cohort) && !snapshot.AsOf.Before(policy.Until) && snapshot.Summary.Accepted > 0
}

type releaseVerifiedOperation struct {
	operation                  operations.Operation
	binding                    *operations.OperationRolloutBinding
	approvalEvent              operations.OperationEvent
	dispatchEvent              operations.OperationEvent
	terminalEvent              operations.OperationEvent
	receiptLossEvent           operations.OperationEvent
	resizeObservingEvent       operations.OperationEvent
	settingObservingEvent      operations.OperationEvent
	receiptLossWitnessVerified bool
	redfishChangeReadback      releaseReceiptLossReadback
	nodeEvidenceCheckedAt      time.Time
}

func verifyReleaseOperation(ctx context.Context, project *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	entry operationEvidenceRecord, token string, transport http.RoundTripper) (releaseVerifiedOperation, string) {
	var verified releaseVerifiedOperation
	target := project.JoinPath("operations", url.PathEscape(entry.Operation))
	var op operations.Operation
	if !readReleaseAPI(ctx, target, token, transport, &op) {
		return verified, "operation_unverified"
	}
	return verifyReadReleaseOperation(ctx, target, policy, c, entry, op, token, transport)
}

func verifyReadReleaseOperation(ctx context.Context, target *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	entry operationEvidenceRecord, op operations.Operation, token string, transport http.RoundTripper,
) (releaseVerifiedOperation, string) {
	var verified releaseVerifiedOperation
	if op.ID != entry.Operation || op.Account != c.Account || op.Region != c.Region || op.Action != c.Action ||
		op.Status != c.ExpectedStatus || op.AssetID != entry.AssetID || op.ProviderRequestID != entry.ProviderRequestID ||
		op.CreatedAt.Before(policy.From) || !op.CreatedAt.Before(policy.Until) || op.UpdatedAt == nil ||
		op.UpdatedAt.Before(op.CreatedAt) || op.UpdatedAt.After(policy.Until) {
		return verified, "operation_mismatch"
	}
	if target := c.Target; target != nil &&
		(op.ResourceKind != target.ResourceKind || op.AssetID != target.AssetID || op.VolumeID != target.VolumeID) {
		return verified, "operation_target_mismatch"
	}
	if c.ExpectedResourceKind != "" && op.ResourceKind != c.ExpectedResourceKind {
		return verified, "operation_resource_kind_mismatch"
	}
	if c.SourceAccount != "" && (op.ImageCopyIntent == nil || op.ImageCopyIntent.Account != c.SourceAccount ||
		op.ImageCopyIntent.Region != c.SourceRegion || op.ImageCopyIntent.DestinationAccount != c.Account ||
		op.ImageCopyIntent.DestinationRegion != c.Region) {
		return verified, "rollout_source_unverified"
	}
	if issue := releaseWorkloadIntentIssue(c, op); issue != "" {
		return verified, issue
	}
	if issue := releaseWorkloadRestartIntentIssue(policy, c, op); issue != "" {
		return verified, issue
	}
	if issue := releaseCronJobSuspensionIntentIssue(policy, c, op); issue != "" {
		return verified, issue
	}
	if issue := releaseNodeDrainIntentIssue(policy, c, op); issue != "" {
		return verified, issue
	}
	if issue := releaseNodeSchedulingIntentIssue(policy, c, op); issue != "" {
		return verified, issue
	}
	if issue := releaseRedfishChangeAdmissionIssue(policy, c, op); issue != "" {
		return verified, issue
	}
	verified, issue := verifyReleaseOperationEvents(ctx, target.JoinPath("events"), policy, c, op, token, transport)
	verified.operation = op
	if issue == "" && policy.RequireRolloutCoverage {
		verified.binding = op.RolloutBinding
	}
	return verified, issue
}

func verifyReleaseOperationEvents(ctx context.Context, target *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	op operations.Operation, token string, transport http.RoundTripper) (releaseVerifiedOperation, string) {
	const unverified = "terminal_event_unverified"
	var verified releaseVerifiedOperation
	var last operations.OperationEvent
	var workloadPendingApproval, workloadApproved operations.OperationEvent
	requireHPABlock := c.WorkloadScale != nil && c.WorkloadScale.RequireHPABlock
	settingObservation := c.LoadBalancerTLS != nil || c.BucketSetting != nil || c.managedRenameCase() != nil ||
		c.DatabaseBackup != nil || c.CacheBackup != nil || c.DatabaseRecovery != nil || c.CacheRecovery != nil
	var readback releaseReceiptLossReadback
	var dispatches int
	var dispatchRevision string
	for range 8 {
		query := url.Values{"after": {strconv.FormatInt(last.Sequence, 10)}, "limit": {"100"}}
		if last.CursorFingerprint != "" {
			query.Set("after_fingerprint", last.CursorFingerprint)
		}
		target.RawQuery = query.Encode()
		var page operations.EventPage
		if !readReleaseAPI(ctx, target, token, transport, &page) || len(page.Events) == 0 || len(page.Events) > 100 ||
			page.VerifiedAfterFingerprint != last.CursorFingerprint {
			return verified, unverified
		}
		for _, event := range page.Events {
			if event.Sequence <= last.Sequence || event.RecordedAt.Before(op.CreatedAt) || event.RecordedAt.After(policy.Until) {
				return verified, unverified
			}
			if event.Status == "applying" {
				dispatches++
				dispatchRevision = event.DispatchWorkerRevision
				verified.dispatchEvent = event
			}
			if (c.RequireReceiptLossReadback || requiresRedfishChangeEvidence(c)) && event.Status == "observing" {
				readback.observations++
				readback.observing = event
			}
			if c.InstanceResize != nil && event.Status == "observing" && verified.dispatchEvent.Sequence != 0 &&
				!event.RecordedAt.Before(verified.dispatchEvent.RecordedAt) {
				verified.resizeObservingEvent = event
			}
			if settingObservation && event.Status == "observing" && verified.settingObservingEvent.Sequence == 0 {
				verified.settingObservingEvent = event
			}
			if (c.WorkloadScale != nil || requiresWorkloadRestartEvidence(c)) &&
				event.Status == "queued" && last.Status == "awaiting_approval" && !event.RecordedAt.Before(last.RecordedAt) {
				workloadPendingApproval, workloadApproved = last, event
			}
			if (requiresCronJobSuspensionEvidence(c) || requiresNodeDrainEvidence(c) || requiresNodeSchedulingEvidence(c) || requiresRedfishChangeEvidence(c) || c.InstanceResize != nil || settingObservation) &&
				event.Status == "queued" && last.Status == "awaiting_approval" &&
				!event.RecordedAt.Before(last.RecordedAt) {
				verified.approvalEvent = event
			}
			last = event
		}
		if page.NextAfter != last.Sequence {
			return verified, unverified
		}
		if !page.HasMore {
			if last.Status != op.Status || last.RecordedAt.Before(*op.UpdatedAt) {
				return verified, unverified
			}
			scaleLifecycle := operations.OperationEvidenceLifecycle{Approval: workloadApproved, Dispatch: verified.dispatchEvent, Complete: last}
			if issue := releaseWorkloadScaleLifecycleIssue(c, op, workloadPendingApproval, scaleLifecycle, dispatches); issue != "" {
				return verified, issue
			}
			if issue := releaseWorkloadRestartLifecycleIssue(c, op, workloadApproved, verified.dispatchEvent, last, dispatches); issue != "" {
				return verified, issue
			}
			if issue := releaseOperationDispatchIssue(policy, c, op, dispatches, dispatchRevision); issue != "" {
				return verified, issue
			}
			if issue := releaseLoadBalancerTLSLifecycleIssue(c, op, verified, last); issue != "" {
				return verified, issue
			}
			if issue := releaseBucketSettingLifecycleIssue(policy, c, op, verified, last); issue != "" {
				return verified, issue
			}
			if c.InstanceResize != nil && (verified.resizeObservingEvent.Sequence == 0 || verified.approvalEvent.Sequence == 0 ||
				verified.approvalEvent.Sequence >= verified.dispatchEvent.Sequence ||
				verified.approvalEvent.RecordedAt.After(verified.dispatchEvent.RecordedAt)) {
				return verified, "instance_resize_lifecycle_unverified"
			}
			if requireHPABlock {
				if issue := releaseWorkloadHPABlockIssue(policy, op, workloadApproved, last); issue != "" {
					return verified, issue
				}
			}
			if c.RequireReceiptLossReadback {
				if !readback.verified(op, verified.dispatchEvent, last) {
					return verified, "receipt_loss_readback_unverified"
				}
				verified.receiptLossEvent = readback.observing
			}
			if requiresRedfishChangeEvidence(c) {
				verified.redfishChangeReadback = readback
			}
			verified.terminalEvent = last
			return verified, ""
		}
		if !operations.ValidEventCursorFingerprint(last.CursorFingerprint) {
			return verified, unverified
		}
	}
	return verified, unverified
}

func readReleaseAPI(ctx context.Context, target *url.URL, token string, transport http.RoundTripper, result any) bool {
	plan := projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}
	return readReleaseRequest(ctx, plan, token, transport, result)
}

func readReleaseRequest(ctx context.Context, plan projecthttp.Request, token string, transport http.RoundTripper, result any) bool {
	var output bytes.Buffer
	return projecthttp.Run(ctx, plan, token, nil, &output, transport) == nil && json.Unmarshal(output.Bytes(), result) == nil
}
