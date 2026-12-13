package localruntime

import (
	"context"
	"errors"

	"with-cloud-manager/app/delivery"
)

const (
	firewallChangeKind    = "site-firewall"
	firewallGuarded       = "guarded"
	firewallConfirmed     = "firewall_confirmed"
	firewallNotDispatched = "firewall_not_dispatched"
)

func PlanManagedFirewall(ctx context.Context, profile string) (OperationPlan, error) {
	intent, err := delivery.PlanFirewallOperation(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: firewallChangeKind, Target: intent.Name, Version: intent.Version, Action: "apply",
		SHA256: intent.SHA256, ArtifactSHA256: intent.RulesSHA256, BaselineSHA256: intent.BaselineSHA256}, nil
}

func managedFirewallOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	plan := op.Plan
	manifest, browser := plan.firewallManifest()
	if plan.firewallBound() && !browser {
		return "", false, operationError("plan", ErrInvalid)
	}
	if browser && !execute && op.WriteAuthorizedAt == nil && op.Status == operationUncertain {
		return firewallNotDispatched, false, nil
	}
	path, err := firewallOperationProfile(cfg.FirewallChanges, plan)
	if err != nil {
		return "", false, operationError("profile", err)
	}
	intentSHA := plan.SHA256
	if browser {
		intentSHA = manifest.IntentSHA
		if execute {
			if !cfg.FirewallConsole {
				return "", false, operationError("authorization", ErrConflict)
			}
			fresh, err := prepareFirewallPreflight(ctx, path, manifest.Target)
			if err != nil || *fresh != plan {
				return "", false, operationError("plan", errors.Join(ErrConflict, err))
			}
		}
	}
	state, dispatched, err := delivery.ExecuteFirewallOperation(ctx, path, op.ID, delivery.FirewallOperationIntent{Name: plan.Target,
		Version: plan.Version, SHA256: intentSHA, RulesSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256}, execute, gate)
	if !browser && state == firewallConfirmed {
		state = firewallGuarded
	}
	return state, dispatched, operationError("firewall", err)
}

func firewallOperationProfile(paths []string, plan OperationPlan) (string, error) {
	var selected string
	for _, path := range paths {
		var profile delivery.FirewallApprovalProfile
		if err := delivery.DecodeFile(path, &profile); err != nil {
			return "", err
		}
		if profile.Name != plan.Target || profile.Version != plan.Version {
			continue
		}
		if selected != "" {
			return "", ErrConflict
		}
		selected = path
	}
	if selected == "" {
		return "", ErrMissing
	}
	return selected, nil
}
