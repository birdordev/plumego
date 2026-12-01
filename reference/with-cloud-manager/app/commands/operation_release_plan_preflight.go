package commands

import (
	"errors"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releasePlanPreflightIndex struct {
	PolicySHA256   string                         `json:"policy_sha256"`
	CloudPreflight []releaseCloudPreflightArchive `json:"cloud_preflight"`
	Version        int                            `json:"version"`
}

type releasePlanPreflight struct {
	archive releaseArchive
	batches map[string]releaseCloudPreflightArchive
}

func readReleasePlanPreflightIndex(path, digest string, policy operationReleasePolicy) (map[string]releaseCloudPreflightArchive, error) {
	if !policy.RequireRolloutPreflightCoverage {
		return nil, errors.New("release plan preflight check requires strict rollout preflight coverage")
	}
	raw, err := readReleaseFile(path, maxReleaseEvidence)
	if err != nil {
		return nil, err
	}
	var index releasePlanPreflightIndex
	if !models.DecodeUniqueJSONObject(raw, &index, true) || index.Version != 1 || index.PolicySHA256 != digest ||
		!validReleaseCloudPreflightArchive(policy.CloudPreflight, index.CloudPreflight) {
		return nil, errors.New("release plan preflight index does not match the approved policy")
	}
	batches := make(map[string]releaseCloudPreflightArchive, len(index.CloudPreflight))
	for _, batch := range index.CloudPreflight {
		batches[batch.Name] = batch
	}
	return batches, nil
}

func (p releasePlanPreflight) verify(policy operationReleasePolicy, snapshot *operations.ProjectRolloutSnapshot,
	plan releaseRolloutPlan, report *operationReleasePlanReport) {
	// 只接受在本次主库快照之前已完成的预检。
	policy.Until = snapshot.AsOf
	currentRollout := func() *operations.ProjectRolloutSnapshot { return snapshot }
	covered := make(map[releasePreflightScope]bool)
	passed := true
	for _, approved := range policy.CloudPreflight {
		result := verifyReleaseCloudPreflight(p.archive, policy, approved, p.batches[approved.Name], currentRollout, covered)
		report.CloudPreflight = append(report.CloudPreflight, result)
		passed = passed && result.Passed
	}
	before := len(report.Issues)
	for _, c := range plan.cases {
		report.Issues = appendReleaseRolloutPreflightIssues(report.Issues, c.rule.issue("", c.caseName), []provider.Kind{c.kind}, covered)
	}
	*report.RolloutPreflightVerified = passed && len(report.Issues) == before
}
