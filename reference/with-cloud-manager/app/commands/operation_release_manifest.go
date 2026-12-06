package commands

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const maximumReleaseCases = 64

type operationReleasePolicy struct {
	From                            time.Time                      `json:"from"`
	Until                           time.Time                      `json:"until"`
	Revision                        string                         `json:"revision"`
	Environment                     string                         `json:"environment"`
	APIBase                         string                         `json:"api_base"`
	Tenant                          string                         `json:"tenant"`
	Project                         string                         `json:"project"`
	ReviewerPublicKey               string                         `json:"reviewer_public_key"`
	Cases                           []operationReleaseCase         `json:"cases"`
	Capacity                        *releaseCapacityPolicy         `json:"capacity,omitempty"`
	ProjectIsolation                *releaseProjectIsolationPolicy `json:"project_isolation,omitempty"`
	CloudPreflight                  []releaseCloudPreflightPolicy  `json:"cloud_preflight,omitempty"`
	Recovery                        []releaseRecoveryCase          `json:"recovery,omitempty"`
	Version                         int                            `json:"version"`
	RequireAPIRevision              bool                           `json:"require_api_revision,omitempty"`
	RequireWorkerRevision           bool                           `json:"require_worker_revision,omitempty"`
	RequireRolloutCoverage          bool                           `json:"require_rollout_coverage,omitempty"`
	RequireExactRolloutCoverage     bool                           `json:"require_exact_rollout_coverage,omitempty"`
	RequireRolloutPreflightCoverage bool                           `json:"require_rollout_preflight_coverage,omitempty"`
	RequireWorkloadIsolation        bool                           `json:"require_workload_isolation,omitempty"`
	RequireWorkloadAccessPreflight  bool                           `json:"require_workload_access_preflight,omitempty"`
	RequireWorkloadConvergence      bool                           `json:"require_workload_convergence,omitempty"`
	RequireWorkloadZeroRestore      bool                           `json:"require_workload_zero_restore,omitempty"`

	InstanceLifecycles                      []releaseInstanceLifecyclePolicy `json:"instance_lifecycles,omitempty"`
	RequireInstanceLifecycleProviderWitness bool                             `json:"require_instance_lifecycle_provider_witness,omitempty"`
	CronJobSuspensionPairs                  []releaseCronJobSuspensionPair   `json:"cronjob_suspension_pairs,omitempty"`
	NodeMaintenance                         []releaseNodeMaintenancePolicy   `json:"node_maintenance,omitempty"`
	RedfishHandoffs                         []releaseRedfishHandoffPolicy    `json:"redfish_handoffs,omitempty"`
	RedfishEventDeliveries                  []releaseRedfishDeliveryPolicy   `json:"redfish_event_deliveries,omitempty"`

	InventoryPreservation *releaseInventoryPreservationPolicy `json:"inventory_preservation,omitempty"`
	BillingClose          *releaseBillingClosePolicy          `json:"billing_close,omitempty"`
}

type operationReleaseCase struct {
	BucketSetting              *releaseBucketSettingCase     `json:"bucket_setting,omitempty"`
	DatabaseRename             *releaseManagedRenameCase     `json:"database_rename,omitempty"`
	DatabaseBackup             *releaseDatabaseBackupCase    `json:"database_backup,omitempty"`
	DatabaseRecovery           *releaseDatabaseRecoveryCase  `json:"database_recovery,omitempty"`
	CacheBackup                *releaseCacheBackupCase       `json:"cache_backup,omitempty"`
	CacheRecovery              *releaseCacheRecoveryCase     `json:"cache_recovery,omitempty"`
	CacheRename                *releaseManagedRenameCase     `json:"cache_rename,omitempty"`
	LoadBalancerTLS            *releaseLoadBalancerTLSCase   `json:"load_balancer_tls_policy,omitempty"`
	InstanceResize             *releaseInstanceResizeCase    `json:"instance_resize,omitempty"`
	WorkloadScale              *releaseWorkloadScaleCase     `json:"workload_scale,omitempty"`
	WorkloadRestart            *releaseWorkloadRestartCase   `json:"workload_restart,omitempty"`
	CronJobSuspension          *releaseCronJobSuspensionCase `json:"cronjob_suspension,omitempty"`
	NodeDrain                  *releaseNodeDrainCase         `json:"node_drain,omitempty"`
	NodeScheduling             *releaseNodeSchedulingCase    `json:"node_scheduling,omitempty"`
	RedfishPower               *releaseRedfishChangeCase     `json:"redfish_power,omitempty"`
	RedfishPXE                 *releaseRedfishChangeCase     `json:"redfish_pxe,omitempty"`
	RedfishDeployment          *releaseRedfishDeploymentCase `json:"redfish_deployment,omitempty"`
	Target                     *releaseOperationTarget       `json:"target,omitempty"`
	Name                       string                        `json:"name"`
	Provider                   string                        `json:"provider"`
	Account                    string                        `json:"account"`
	Region                     string                        `json:"region"`
	Action                     string                        `json:"action"`
	ExpectedStatus             string                        `json:"expected_status"`
	ExpectedResourceKind       provider.Kind                 `json:"resource_kind,omitempty"`
	ProviderAPIVersion         string                        `json:"provider_api_version,omitempty"`
	ExpectNoDispatch           bool                          `json:"expect_no_dispatch,omitempty"`
	RequireReceiptLossReadback bool                          `json:"require_receipt_loss_readback,omitempty"`
	ReceiptLossWitnessKey      string                        `json:"receipt_loss_witness_public_key,omitempty"`
	SourceAccount              string                        `json:"source_account,omitempty"`
	SourceRegion               string                        `json:"source_region,omitempty"`
}

type releaseOperationTarget struct {
	AssetID      string        `json:"asset_id"`
	ResourceKind provider.Kind `json:"resource_kind"`
	VolumeID     string        `json:"volume_id,omitempty"`
}

func (t releaseOperationTarget) valid(action string) bool {
	return t.ResourceKind.Valid() && t.AssetID != "" && strings.TrimSpace(t.AssetID) == t.AssetID &&
		validReleaseReceipt(t.AssetID) && strings.TrimSpace(t.VolumeID) == t.VolumeID &&
		validCapacityText(t.VolumeID, provider.MaxObjectIDSize) &&
		(t.VolumeID != "" || (action != "attach-volume" && action != "detach-volume"))
}

func (c operationReleaseCase) scope() [4]string {
	return [4]string{c.Provider, c.Account, c.Region, c.Action}
}

type signedOperationEvidence struct {
	PolicySHA256           string                          `json:"policy_sha256"`
	Cases                  []operationEvidenceRecord       `json:"cases"`
	Capacity               *releaseCapacityArchive         `json:"capacity,omitempty"`
	ProjectIsolation       *releaseProjectIsolationArchive `json:"project_isolation,omitempty"`
	CloudPreflight         []releaseCloudPreflightArchive  `json:"cloud_preflight,omitempty"`
	Recovery               []releaseRecoveryArchive        `json:"recovery,omitempty"`
	RedfishHandoffs        []releaseRedfishHandoffArchive  `json:"redfish_handoffs,omitempty"`
	RedfishEventDeliveries []releaseRedfishDeliveryArchive `json:"redfish_event_deliveries,omitempty"`
	Version                int                             `json:"version"`

	InventoryPreservation *releaseInventoryPreservationArchive `json:"inventory_preservation,omitempty"`
	BillingClose          *releaseBillingCloseArchive          `json:"billing_close,omitempty"`
}

type operationEvidenceRecord struct {
	Name                        string                           `json:"name"`
	Operation                   string                           `json:"operation_id"`
	AssetID                     string                           `json:"asset_id,omitempty"`
	ProviderRequestID           string                           `json:"provider_request_id,omitempty"`
	ProviderAPIVersion          string                           `json:"provider_api_version"`
	LoadProfile                 releaseArtifact                  `json:"load_profile"`
	RawResult                   releaseArtifact                  `json:"raw_result"`
	DatabaseRecoveryData        *releaseRecoveryDataArchive      `json:"database_recovery_data,omitempty"`
	CacheRecoveryData           *releaseRecoveryDataArchive      `json:"cache_recovery_data,omitempty"`
	Rollback                    releaseArtifact                  `json:"rollback"`
	WorkloadIsolation           *releaseWorkloadIsolationArchive `json:"workload_isolation,omitempty"`
	WorkloadAccessPreflight     *releaseArtifact                 `json:"workload_access_preflight,omitempty"`
	WorkloadConvergence         *releaseArtifact                 `json:"workload_convergence,omitempty"`
	WorkloadRestart             *releaseArtifact                 `json:"workload_restart,omitempty"`
	CronJobSuspension           *releaseArtifact                 `json:"cronjob_suspension,omitempty"`
	NodeDrain                   *releaseArtifact                 `json:"node_drain,omitempty"`
	NodeScheduling              *releaseArtifact                 `json:"node_scheduling,omitempty"`
	RedfishPower                *releaseRedfishChangeArchive     `json:"redfish_power,omitempty"`
	RedfishPXE                  *releaseRedfishChangeArchive     `json:"redfish_pxe,omitempty"`
	RedfishDeployment           *releaseRedfishDeploymentArchive `json:"redfish_deployment,omitempty"`
	ReceiptLossWitnessSignature *releaseArtifact                 `json:"receipt_loss_witness_signature,omitempty"`
	Failures                    releaseFailureCounters           `json:"failures"`
}

type releaseFailureCounters struct {
	CrossTenantLeaks    *uint64 `json:"cross_tenant_leaks"`
	UnintendedDeletions *uint64 `json:"unintended_deletions"`
	AcceptedLost        *uint64 `json:"accepted_lost"`
	DuplicateEffects    *uint64 `json:"duplicate_effects"`
	StaleWriterSuccess  *uint64 `json:"stale_writer_success"`
}

type releaseCounter struct {
	name  string
	value *uint64
}

func (f releaseFailureCounters) counters() [5]releaseCounter {
	return [5]releaseCounter{
		{"cross_tenant_leaks", f.CrossTenantLeaks},
		{"unintended_deletions", f.UnintendedDeletions},
		{"accepted_lost", f.AcceptedLost},
		{"duplicate_effects", f.DuplicateEffects},
		{"stale_writer_success", f.StaleWriterSuccess},
	}
}

func readOperationReleasePolicy(data []byte, base *url.URL, tenant, project string) (operationReleasePolicy, ed25519.PublicKey, error) {
	var policy operationReleasePolicy
	invalid := errors.New("invalid operation release policy or scope")
	if !models.DecodeUniqueJSONObject(data, &policy, true) || policy.Version != 1 || policy.Tenant != tenant || policy.Project != project ||
		!releaseIdentifier(policy.Environment) || !models.ValidBuildRevision(policy.Revision) ||
		len(policy.Cases) > maximumReleaseCases || !(operations.LatencyFilter{From: policy.From, Until: policy.Until}).Valid() ||
		(len(policy.Cases) == 0 && (len(policy.RedfishEventDeliveries) == 0 || policy.RequireRolloutCoverage || policy.RequireWorkerRevision)) ||
		((policy.RequireWorkerRevision || policy.RequireRolloutCoverage || policy.RequireWorkloadIsolation) && !policy.RequireAPIRevision) ||
		(policy.RequireExactRolloutCoverage && (!policy.RequireRolloutCoverage || !policy.RequireWorkerRevision)) ||
		((policy.RequireWorkloadAccessPreflight || policy.RequireWorkloadConvergence) && !policy.RequireWorkerRevision) {
		return policy, nil, invalid
	}
	origin, err := projecthttp.BaseURL(policy.APIBase)
	key, keyErr := hex.DecodeString(policy.ReviewerPublicKey)
	if err != nil || strings.TrimSuffix(origin.String(), "/") != strings.TrimSuffix(base.String(), "/") ||
		keyErr != nil || len(key) != ed25519.PublicKeySize {
		return policy, nil, invalid
	}
	names := make(map[string]bool, len(policy.Cases))
	type versionedScope struct {
		scope                                               [4]string
		version, cluster, workloadKind, gitVersion, nodeUID string
		redfishBinding                                      string
		nodeUnschedulable                                   bool
		cronJobUID, cronJobNamespace, cronJobName           string
		cronJobSuspended                                    bool
	}
	scopes := make(map[versionedScope]bool)
	var isolatedWorkload, preflightWorkload, convergedWorkload bool
	for _, c := range policy.Cases {
		filter := operations.LatencyFilter{From: policy.From, Until: policy.Until,
			BacklogFilter: operations.BacklogFilter{Account: c.Account, Region: c.Region}, Action: c.Action}
		if names[c.Name] || !releaseIdentifier(c.Name) || !releaseIdentifier(c.Provider) || !filter.Valid() ||
			c.Account == "" || c.Region == "" || c.Action == "" ||
			(c.ProviderAPIVersion != "" && !releaseIdentifier(c.ProviderAPIVersion)) ||
			(c.ExpectedStatus != "succeeded" && c.ExpectedStatus != "failed" && c.ExpectedStatus != "needs_review") ||
			(c.ExpectNoDispatch && c.ExpectedStatus != "failed") ||
			(c.Target != nil && !c.Target.valid(c.Action)) ||
			!c.validExpectedResourceKind() ||
			!validReleaseRolloutSource(policy, c) || !validReleaseWorkloadCase(policy, c) ||
			!validReleaseWorkloadRestartCase(policy, c) || !validReleaseNodeDrainCase(policy, c) ||
			!validReleaseCronJobSuspensionCase(policy, c) ||
			!validReleaseNodeSchedulingCase(policy, c) || !validReleaseRedfishChangeCase(policy, c) ||
			!validReleaseReceiptLossCase(policy, c) || !validReleaseReceiptLossWitnessPolicy(policy, c) ||
			!validReleaseInstanceResizeCase(policy, c) || !validReleaseLoadBalancerTLSCase(policy, c) || !validReleaseBucketSettingCase(policy, c) ||
			!validReleaseManagedRenameCase(policy, c) || !validReleaseDatabaseBackupCase(policy, c) || !validReleaseCacheBackupCase(policy, c) ||
			!validReleaseDatabaseRecoveryCase(policy, c) || !validReleaseCacheRecoveryCase(policy, c) {
			return policy, nil, invalid
		}
		names[c.Name] = true
		scope := versionedScope{scope: c.scope(), version: c.ProviderAPIVersion}
		if c.WorkloadScale != nil {
			scope.cluster, scope.workloadKind = c.WorkloadScale.ClusterID, c.WorkloadScale.Kind
			isolatedWorkload = isolatedWorkload || c.WorkloadScale.IsolationManifestSHA256 != ""
			preflightWorkload = preflightWorkload || requiresWorkloadAccessPreflight(policy, c)
			convergedWorkload = convergedWorkload || requiresWorkloadConvergence(policy, c)
		}
		if c.WorkloadRestart != nil {
			scope.cluster, scope.workloadKind, scope.gitVersion = c.WorkloadRestart.ClusterID, c.WorkloadRestart.Kind, c.WorkloadRestart.KubernetesGitVersion
		}
		if cronJob := c.CronJobSuspension; cronJob != nil {
			scope.cluster, scope.cronJobUID = cronJob.ClusterID, cronJob.UID
			scope.cronJobNamespace, scope.cronJobName = cronJob.Namespace, cronJob.Name
			scope.cronJobSuspended = *cronJob.Suspended
		}
		if c.NodeDrain != nil {
			scope.cluster, scope.nodeUID = c.NodeDrain.ClusterID, c.NodeDrain.UID
		}
		if c.NodeScheduling != nil {
			scope.cluster, scope.nodeUID = c.NodeScheduling.ClusterID, c.NodeScheduling.UID
			scope.nodeUnschedulable = *c.NodeScheduling.Unschedulable
		}
		if change := c.redfishChange(); change != nil {
			scope.redfishBinding = strings.Join([]string{change.ServiceUUID, c.Target.AssetID, change.BIOSVersion, strings.Join(change.BMCFirmware, "\x00")}, "\x00")
		}
		scopes[scope] = scopes[scope] || c.ExpectedStatus == "succeeded"
	}
	if (policy.RequireWorkloadIsolation && !isolatedWorkload) || (policy.RequireWorkloadAccessPreflight && !preflightWorkload) ||
		(policy.RequireWorkloadConvergence && !convergedWorkload) {
		return policy, nil, invalid
	}
	for _, positiveCase := range scopes {
		if !positiveCase {
			return policy, nil, errors.New("each approved scope and provider API version requires a successful case, including each workload cluster and kind")
		}
	}
	if policy.RequireRolloutCoverage && !completeReleaseResizePairs(policy.Cases) {
		return policy, nil, errors.New("each instance resize rollout requires native and audit cases for the same scope, API version and size transition")
	}
	if policy.RequireExactRolloutCoverage && len(buildReleaseRolloutPlan(policy.Cases).approved) == 0 {
		return policy, nil, errors.New("exact rollout coverage requires an approved writable scope")
	}
	if !validReleaseRedfishDeploymentPairs(policy.Cases) {
		return policy, nil, errors.New("invalid redfish deployment stage pairing")
	}
	if !validReleaseRedfishHandoffs(policy) {
		return policy, nil, errors.New("invalid redfish handoff policy")
	}
	if !validRedfishDeliveryPolicy(policy) {
		return policy, nil, errors.New("invalid redfish event delivery policy")
	}
	policy.From, policy.Until = policy.From.UTC(), policy.Until.UTC()
	if policy.Capacity != nil && (!policy.Capacity.valid(policy.From, policy.Until) ||
		((policy.Capacity.RequireInventoryContinuity || policy.Capacity.RequireWorkloadAPIRevision ||
			policy.Capacity.RequireOperationTargetBinding || policy.Capacity.RequireOperationResourceBinding) && !policy.RequireAPIRevision)) {
		return policy, nil, invalid
	}
	if !validReleaseWorkloadRestorePolicy(policy) {
		return policy, nil, errors.New("invalid workload zero restore policy")
	}
	if !validReleaseInstanceLifecycles(policy) {
		return policy, nil, errors.New("invalid priority-cloud instance lifecycle policy")
	}
	if !validReleaseCronJobSuspensionPairs(policy) {
		return policy, nil, errors.New("invalid Kubernetes CronJob suspension pairs")
	}
	if !validReleaseNodeMaintenance(policy) {
		return policy, nil, errors.New("invalid Kubernetes node maintenance policy")
	}
	if !validReleaseRecoveryPolicy(policy) || !validReleaseCloudPreflightPolicy(policy) || !policy.InventoryPreservation.valid(policy.RequireAPIRevision) ||
		!policy.BillingClose.valid(policy.RequireAPIRevision) ||
		(policy.ProjectIsolation != nil && !policy.ProjectIsolation.valid(policy)) {
		return policy, nil, invalid
	}
	return policy, ed25519.PublicKey(key), nil
}

func (c operationReleaseCase) validExpectedResourceKind() bool {
	kind := c.ExpectedResourceKind
	return kind == "" || (kind.Valid() && (c.Target == nil || c.Target.ResourceKind == kind) &&
		(c.Action != "copy-image" || kind == provider.Image))
}

func readSignedOperationEvidence(data, signature []byte, key ed25519.PublicKey, digest string,
	policy operationReleasePolicy) (map[string]operationEvidenceRecord, signedOperationEvidence, error) {
	var bundle signedOperationEvidence
	if !ed25519.Verify(key, data, signature) {
		return nil, bundle, errors.New("operation release evidence signature is invalid")
	}
	if !models.DecodeUniqueJSONObject(data, &bundle, true) || bundle.PolicySHA256 != digest {
		return nil, bundle, errors.New("operation release evidence does not match the approved policy")
	}
	records, err := validateOperationEvidence(bundle, policy)
	return records, bundle, err
}

func operationEvidenceMatchesPolicy(bundle signedOperationEvidence, policy operationReleasePolicy, allowMissingCapacityDigest bool) bool {
	return bundle.Version == 1 && len(bundle.Cases) == len(policy.Cases) &&
		bundle.Capacity.matches(policy.Capacity, allowMissingCapacityDigest) &&
		bundle.ProjectIsolation.matches(policy.ProjectIsolation) && bundle.InventoryPreservation.matches(policy.InventoryPreservation) &&
		bundle.BillingClose.matches(policy.BillingClose) &&
		redfishHandoffArchiveNamesMatch(policy.RedfishHandoffs, bundle.RedfishHandoffs) &&
		redfishDeliveryArchiveNamesMatch(policy.RedfishEventDeliveries, bundle.RedfishEventDeliveries) &&
		validReleaseCloudPreflightArchive(policy.CloudPreflight, bundle.CloudPreflight) && validReleaseRecoveryArchive(policy.Recovery, bundle.Recovery)
}

func validateOperationEvidence(bundle signedOperationEvidence, policy operationReleasePolicy) (map[string]operationEvidenceRecord, error) {
	if !operationEvidenceMatchesPolicy(bundle, policy, false) {
		return nil, errors.New("operation release evidence does not match the approved policy")
	}
	result := make(map[string]operationEvidenceRecord, len(bundle.Cases))
	seenOperations := make(map[string]bool, len(bundle.Cases))
	for _, entry := range bundle.Cases {
		if _, exists := result[entry.Name]; exists || seenOperations[entry.Operation] || !entry.valid() {
			return nil, errors.New("invalid or duplicate operation release evidence record")
		}
		result[entry.Name], seenOperations[entry.Operation] = entry, true
	}
	seenReceipts := make(map[[4]string]bool, len(bundle.Cases))
	for _, c := range policy.Cases {
		entry, found := result[c.Name]
		if !found {
			return nil, errors.New("operation release evidence does not cover every approved case")
		}
		if c.WorkloadScale != nil && entry.AssetID != c.WorkloadScale.ClusterID {
			return nil, errors.New("operation release evidence does not match the approved workload cluster")
		}
		if (entry.DatabaseRecoveryData != nil) != (c.DatabaseRecovery != nil) {
			return nil, errors.New("database recovery data evidence does not match the approved case")
		}
		if (entry.CacheRecoveryData != nil) != (c.CacheRecovery != nil) {
			return nil, errors.New("cache recovery data evidence does not match the approved case")
		}
		if (entry.WorkloadRestart != nil) != requiresWorkloadRestartEvidence(c) ||
			(c.WorkloadRestart != nil && (entry.AssetID != c.WorkloadRestart.ClusterID || entry.ProviderRequestID != "")) {
			return nil, errors.New("workload restart evidence does not match the approved case")
		}
		if (entry.CronJobSuspension != nil) != requiresCronJobSuspensionEvidence(c) ||
			(c.CronJobSuspension != nil && (entry.AssetID != c.CronJobSuspension.ClusterID || entry.ProviderRequestID != "")) {
			return nil, errors.New("cronjob suspension evidence does not match the approved case")
		}
		if (entry.NodeDrain != nil) != requiresNodeDrainEvidence(c) ||
			(c.NodeDrain != nil && (entry.AssetID != c.NodeDrain.ClusterID || entry.ProviderRequestID != "")) {
			return nil, errors.New("node drain evidence does not match the approved case")
		}
		if (entry.NodeScheduling != nil) != requiresNodeSchedulingEvidence(c) ||
			(c.NodeScheduling != nil && (entry.AssetID != c.NodeScheduling.ClusterID || entry.ProviderRequestID != "")) {
			return nil, errors.New("node scheduling evidence does not match the approved case")
		}
		if (entry.RedfishPower != nil) != (c.RedfishPower != nil && c.ExpectedStatus == "succeeded") ||
			(entry.RedfishPXE != nil) != (c.RedfishPXE != nil && c.ExpectedStatus == "succeeded") ||
			(entry.RedfishDeployment != nil) != (c.RedfishDeployment != nil) ||
			(c.redfishChange() != nil && (entry.AssetID != c.Target.AssetID || entry.ProviderRequestID != "")) {
			return nil, errors.New("redfish evidence does not match the approved case")
		}
		if !releaseWorkloadIsolationArchiveMatches(c, entry.WorkloadIsolation) {
			return nil, errors.New("operation release evidence does not match the approved workload watch isolation manifest")
		}
		if (entry.WorkloadAccessPreflight != nil) != requiresWorkloadAccessPreflight(policy, c) {
			return nil, errors.New("workload access preflight evidence does not match the approved case")
		}
		if (entry.WorkloadConvergence != nil) != requiresWorkloadConvergence(policy, c) {
			return nil, errors.New("workload convergence evidence does not match the approved case")
		}
		if c.RequireReceiptLossReadback && entry.ProviderRequestID != "" {
			return nil, errors.New("receipt loss readback evidence cannot contain a provider receipt")
		}
		if (c.ReceiptLossWitnessKey == "") != (entry.ReceiptLossWitnessSignature == nil) {
			return nil, errors.New("receipt loss witness signature does not match the approved policy")
		}
		if entry.ProviderRequestID != "" {
			receipt := [4]string{c.Provider, c.Account, c.Region, entry.ProviderRequestID}
			if seenReceipts[receipt] {
				return nil, errors.New("operation release evidence reuses a scoped provider receipt")
			}
			seenReceipts[receipt] = true
		}
	}
	if !distinctReleaseCaseArtifacts(bundle.Cases) {
		return nil, errors.New("operation release evidence reuses an artifact across incompatible cases or roles")
	}
	if !validRedfishHandoffArchives(policy, bundle) {
		return nil, errors.New("invalid redfish handoff archive or approved policy digest")
	}
	if !validRedfishDeliveryArchives(bundle) {
		return nil, errors.New("invalid or duplicated redfish event delivery artifacts")
	}
	return result, nil
}

func (r operationEvidenceRecord) valid() bool {
	if !releaseIdentifier(r.Name) || !releaseIdentifier(r.Operation) || !releaseIdentifier(r.ProviderAPIVersion) ||
		!validReleaseReceipt(r.AssetID) || !validReleaseReceipt(r.ProviderRequestID) ||
		!r.LoadProfile.valid() || !r.RawResult.valid() || !r.Rollback.valid() || r.LoadProfile.Path == r.RawResult.Path ||
		r.LoadProfile.Path == r.Rollback.Path || r.RawResult.Path == r.Rollback.Path ||
		(r.WorkloadIsolation != nil && !r.WorkloadIsolation.valid()) ||
		(r.DatabaseRecoveryData != nil && !r.DatabaseRecoveryData.valid()) ||
		(r.CacheRecoveryData != nil && !r.CacheRecoveryData.valid()) ||
		(r.WorkloadAccessPreflight != nil && !r.WorkloadAccessPreflight.valid()) ||
		(r.WorkloadConvergence != nil && !r.WorkloadConvergence.valid()) ||
		(r.WorkloadRestart != nil && !r.WorkloadRestart.valid()) ||
		(r.CronJobSuspension != nil && !r.CronJobSuspension.valid()) ||
		(r.NodeDrain != nil && !r.NodeDrain.valid()) ||
		(r.NodeScheduling != nil && !r.NodeScheduling.valid()) ||
		(r.RedfishPower != nil && !r.RedfishPower.valid()) ||
		(r.RedfishPXE != nil && !r.RedfishPXE.valid()) ||
		(r.RedfishDeployment != nil && !r.RedfishDeployment.valid()) ||
		(r.ReceiptLossWitnessSignature != nil && !r.ReceiptLossWitnessSignature.valid()) {
		return false
	}
	for _, counter := range r.Failures.counters() {
		if counter.value == nil {
			return false
		}
	}
	return true
}

func releaseIdentifier(value string) bool {
	return len(value) <= 128 && models.ValidRequestSegment(value) && strings.IndexFunc(value, unicode.IsSpace) < 0
}

func validReleaseReceipt(value string) bool {
	return len(value) <= 256 && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validVerificationUUID(value string) bool {
	return len(value) == 36 && value[8] == '-' && value[13] == '-' && value[18] == '-' && value[23] == '-' &&
		validReleaseHex(strings.ReplaceAll(value, "-", ""), 16)
}

func validReleaseHex(value string, size int) bool {
	if len(value) != size*2 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && hex.EncodeToString(decoded) == value
}

func releaseSHA256(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
