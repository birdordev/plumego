package commands

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type releaseWorkloadIsolationArchive struct {
	Manifest    releaseArtifact `json:"manifest"`
	DispatchLog releaseArtifact `json:"dispatch_log"`
	FaultResult releaseArtifact `json:"fault_result"`
}

func (a releaseWorkloadIsolationArchive) valid() bool {
	return a.Manifest.valid() && a.DispatchLog.valid() && a.FaultResult.valid()
}

func releaseWorkloadIsolationArchiveMatches(c operationReleaseCase, archive *releaseWorkloadIsolationArchive) bool {
	if c.WorkloadScale == nil || c.WorkloadScale.IsolationManifestSHA256 == "" {
		return archive == nil
	}
	return archive != nil && archive.Manifest.SHA256 == c.WorkloadScale.IsolationManifestSHA256
}

type releaseWorkloadIsolationResult struct {
	Proof  *watchIsolationReport `json:"proof,omitempty"`
	Issue  string                `json:"issue,omitempty"`
	Passed bool                  `json:"passed"`
}

func verifyReleaseWorkloadIsolation(ctx context.Context, archive releaseArchive, base, project *url.URL, token string,
	transport http.RoundTripper, policy operationReleasePolicy, c operationReleaseCase, files releaseWorkloadIsolationArchive,
) *releaseWorkloadIsolationResult {
	result := &releaseWorkloadIsolationResult{}
	raw, ok := archive.readVerified(files.Manifest)
	if !ok {
		result.Issue = "workload_isolation_manifest_unverified"
		return result
	}
	watch, expected, err := readWatchIsolationPolicy(raw, policy.Tenant, policy.Project)
	if err != nil || !workloadIsolationMatchesReleaseScope(watch, policy, c, expected) {
		result.Issue = "workload_isolation_scope_mismatch"
		return result
	}
	capture, ok := archive.readVerified(files.DispatchLog)
	if !ok {
		result.Issue = "workload_isolation_dispatch_unverified"
		return result
	}
	if !archive.verify(files.FaultResult) {
		result.Issue = "workload_isolation_fault_unverified"
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	proof := newWatchIsolationReport(base, raw, watch)
	if err := proof.readDispatch(ctx, bytes.NewReader(capture), inventory.WorkloadIdentitiesDigest(expected)); err != nil {
		result.Issue = "workload_isolation_dispatch_invalid"
		switch {
		case errors.Is(err, errWatchControllerRevision):
			result.Issue = "workload_isolation_controller_revision_unverified"
		case errors.Is(err, errWatchClusterVersion):
			result.Issue = "workload_isolation_cluster_version_unverified"
		}
		return result
	}
	result.Proof = &proof
	if err := proof.readLive(ctx, project, token, transport, expected); err != nil {
		result.Issue = "workload_isolation_live_unverified"
		return result
	}
	proof.ThresholdMet = len(proof.Issues) == 0
	result.Passed = proof.ThresholdMet
	if !result.Passed {
		result.Issue = "workload_isolation_threshold_not_met"
	}
	return result
}

func workloadIsolationMatchesReleaseScope(watch watchIsolationPolicy, policy operationReleasePolicy, c operationReleaseCase,
	expected []provider.ClusterWorkload,
) bool {
	if watch.APIRevision != policy.Revision || watch.ControllerRevision != policy.Revision ||
		watch.KubernetesVersion != c.ProviderAPIVersion || watch.ClusterVersionObservedSince == nil || watch.Provider != c.Provider ||
		watch.Account != c.Account || watch.Affected.Region != c.Region || watch.Affected.Cluster != c.WorkloadScale.ClusterID ||
		watch.ClusterVersionObservedSince.Before(policy.From) || watch.FaultStartedAt.Before(policy.From) || watch.RecoveryDeadline.After(policy.Until) {
		return false
	}
	scale := c.WorkloadScale.WorkloadScaleTarget
	return slices.ContainsFunc(expected, func(item provider.ClusterWorkload) bool {
		return item.Namespace == scale.Namespace && item.Kind == scale.Kind && item.Name == scale.Name && item.UID == scale.UID
	})
}
