package commands

import (
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseRequiresApprovedInstanceResizeEvidence(t *testing.T) {
	policy := operationReleasePolicy{RequireRolloutCoverage: true, RequireAPIRevision: true, RequireWorkerRevision: true}
	approved := operationReleaseCase{Action: "resize-instance", ExpectedStatus: "succeeded", Provider: provider.HuaweiECS,
		ProviderAPIVersion: "v1", Target: &releaseOperationTarget{ResourceKind: provider.Instance, AssetID: "instance-fixture"},
		InstanceResize: &releaseInstanceResizeCase{CurrentType: "c6.large.2", TargetType: "c6.xlarge.2", ReceiptSource: "audit"}}
	for _, tc := range []struct {
		name string
		edit func(*operationReleasePolicy, *operationReleaseCase)
	}{
		{"missing evidence", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.InstanceResize = nil }},
		{"missing target", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.Target = nil }},
		{"missing API version", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.ProviderAPIVersion = "" }},
		{"missing build", func(p *operationReleasePolicy, _ *operationReleaseCase) { p.RequireWorkerRevision = false }},
		{"wrong provider", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.Provider = "aws-ec2" }},
		{"same flavor", func(_ *operationReleasePolicy, c *operationReleaseCase) {
			c.InstanceResize.TargetType = c.InstanceResize.CurrentType
		}},
		{"unknown source", func(_ *operationReleasePolicy, c *operationReleaseCase) { c.InstanceResize.ReceiptSource = "guessed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate, configured := approved, policy
			candidate.InstanceResize = new(*approved.InstanceResize)
			tc.edit(&configured, &candidate)
			if validReleaseInstanceResizeCase(configured, candidate) {
				t.Fatal("unbound instance resize policy was accepted")
			}
		})
	}
	if !validReleaseInstanceResizeCase(policy, approved) {
		t.Fatal("approved instance resize policy was rejected")
	}
	policy.RequireRolloutCoverage = false
	approved.InstanceResize = nil
	if !validReleaseInstanceResizeCase(policy, approved) {
		t.Fatal("legacy verification policy was rejected")
	}
}
