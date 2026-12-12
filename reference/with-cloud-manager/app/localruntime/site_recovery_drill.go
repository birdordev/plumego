package localruntime

import (
	"context"
	"encoding/json"

	"with-cloud-manager/app/delivery"
)

const SiteRecoveryDrillKind = "site-recovery-drill"
const recoveryObjectivesMissed = "recovery_objectives_missed"

func (p OperationPlan) recoveryDrillSummary() (delivery.SiteRecoveryDrillSummary, bool) {
	var summary delivery.SiteRecoveryDrillSummary
	if len(p.Manifest) > 1024 || json.Unmarshal([]byte(p.Manifest), &summary) != nil ||
		!validLabel.MatchString(summary.PointID) || !validSHA(summary.PointSHA256) ||
		summary.FailureAt.IsZero() || summary.MaxRPOMS < 0 || summary.MaxRTOMS <= 0 {
		return summary, false
	}
	raw, err := json.Marshal(summary)
	return summary, err == nil && string(raw) == p.Manifest
}

func siteRecoveryDrillOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool) {
	p := op.Plan
	summary, ok := p.recoveryDrillSummary()
	if !ok {
		return "", false
	}
	profile := siteProfile(cfg.SiteRecoveryDrills, p, func(p delivery.SiteRecoveryDrillProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false
	}
	report, dispatched, err := delivery.ExecuteSiteRecoveryDrill(ctx, profile, op.ID,
		delivery.SiteRecoveryDrillPlan{RestoreIntent: delivery.RestoreIntent{Name: p.Target, Version: p.Version,
			ArtifactSHA256: p.ArtifactSHA256, BaselineSHA256: p.BaselineSHA256, SHA256: p.SHA256}, Summary: summary},
		execute, gate)
	if err != nil {
		return "", dispatched
	}
	if !report.ObjectivesMet {
		return recoveryObjectivesMissed, dispatched
	}
	return "restored", dispatched
}
