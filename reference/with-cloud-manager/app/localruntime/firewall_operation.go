package localruntime

import (
	"context"

	"with-cloud-manager/app/delivery"
)

const firewallChangeKind = "site-firewall"

func PlanManagedFirewall(ctx context.Context, profile string) (OperationPlan, error) {
	intent, err := delivery.PlanFirewallOperation(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: firewallChangeKind, Target: intent.Name, Version: intent.Version, Action: "apply",
		SHA256: intent.SHA256, ArtifactSHA256: intent.RulesSHA256, BaselineSHA256: intent.BaselineSHA256}, nil
}

func managedFirewallOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool) {
	path := siteProfile(cfg.FirewallChanges, op.Plan, func(p delivery.FirewallApprovalProfile) (string, string) {
		return p.Name, p.Version
	})
	if path == "" {
		return "", false
	}
	return delivery.ExecuteFirewallOperation(ctx, path, op.ID, delivery.FirewallOperationIntent{Name: op.Plan.Target,
		Version: op.Plan.Version, SHA256: op.Plan.SHA256, RulesSHA256: op.Plan.ArtifactSHA256, BaselineSHA256: op.Plan.BaselineSHA256}, execute, gate)
}
