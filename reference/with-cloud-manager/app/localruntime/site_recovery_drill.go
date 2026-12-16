package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

const SiteRecoveryDrillKind = "site-recovery-drill"
const recoveryObjectivesMissed = "recovery_objectives_missed"
const recoveryFilesPending = "recovery_files_pending"
const publishRecoveryFiles = "publish-recovery-files"

func (op Operation) recoveryFilesUnpublished() bool {
	return op.WriteAuthorizedAt != nil && op.Receipt != nil && op.Receipt.Status == operationUncertain &&
		op.Receipt.State == recoveryFilesPending && op.Receipt.SHA256 == op.Plan.SHA256 && op.Plan.acceptsRecoveryFilesPending()
}

func (p OperationPlan) acceptsRecoveryFilesPending() bool {
	if p.Kind != SiteRecoveryDrillKind {
		return false
	}
	summary, valid := p.recoveryDrillSummary()
	return valid && summary.Mode == ""
}

func (p OperationPlan) recoveryDrillSummary() (delivery.SiteRecoveryDrillSummary, bool) {
	var summary delivery.SiteRecoveryDrillSummary
	if len(p.Manifest) > 1024 || json.Unmarshal([]byte(p.Manifest), &summary) != nil ||
		!validLabel.MatchString(summary.PointID) || !validSHA(summary.PointSHA256) ||
		summary.FailureAt.IsZero() || summary.MaxRPOMS < 0 || summary.MaxRTOMS <= 0 ||
		!summary.ProtectionValid() ||
		(summary.Mode != "" && summary.Mode != delivery.NativeRecoveryDrillMode) ||
		summary.CatalogGeneration != "" && (!validSHA(summary.CatalogGeneration) ||
			p.SHA256 != delivery.SiteRecoveryConsoleFingerprint(p.ArtifactSHA256, p.BaselineSHA256, summary.CatalogGeneration)) {
		return summary, false
	}
	raw, err := json.Marshal(summary)
	return summary, err == nil && string(raw) == p.Manifest
}

func checkSiteRecoveryProtection(plan OperationPlan) error {
	if plan.Kind == SiteRecoveryDrillKind {
		summary, valid := plan.recoveryDrillSummary()
		if !valid || !summary.ProtectionCurrent(time.Now()) {
			return ErrConflict
		}
	}
	return nil
}

func SiteRecoveryDrillOperationPlan(plan delivery.SiteRecoveryDrillPlan) (OperationPlan, error) {
	raw, err := json.Marshal(plan.Summary)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: SiteRecoveryDrillKind, Target: plan.Name, Version: plan.Version, Action: "restore",
		ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256, SHA256: plan.SHA256, Manifest: string(raw)}, nil
}

func (op Operation) checkRecoveryEvidence(receipt OperationReceipt, now time.Time) (*delivery.SiteRecoveryDrillReport, bool) {
	if op.Plan.Kind != SiteRecoveryDrillKind || receipt.Recovery == nil || op.WriteAuthorizedAt == nil ||
		(receipt.State != "restored" && receipt.State != recoveryObjectivesMissed) {
		return nil, false
	}
	report := *receipt.Recovery
	summary, ok := op.Plan.recoveryDrillSummary()
	const skew = 30 * time.Second
	if !ok || summary.Mode == delivery.NativeRecoveryDrillMode && report.Format != 1 || report.OperationID != op.ID || report.PlanSHA256 != op.Plan.SHA256 ||
		report.Target != op.Plan.Target || report.TargetVersion != op.Plan.Version ||
		report.PointID != summary.PointID || report.PointSHA256 != summary.PointSHA256 ||
		!report.FailureAt.Equal(summary.FailureAt) || report.MaxRPOMS != summary.MaxRPOMS || report.MaxRTOMS != summary.MaxRTOMS ||
		report.ObjectivesMet != (receipt.State == "restored") ||
		!validSHA(report.DatabaseSHA256) || !validSHA(report.FileSampleSHA256) || !validSHA(report.RowSampleSHA256) ||
		report.ReadBackAt.Before(op.WriteAuthorizedAt.Add(-skew)) || report.ReadBackAt.After(now.Add(skew)) ||
		!report.ValidMeasurements() {
		return nil, false
	}
	report.RecoveryPointAt, report.FailureAt, report.ReadBackAt = report.RecoveryPointAt.UTC(), report.FailureAt.UTC(), report.ReadBackAt.UTC()
	return &report, true
}

func runSiteRecoveryDrillOperation(ctx context.Context, cfg collectorConfig, op Operation, execute, filesOnly bool, gate operationGate) (string, bool, *delivery.SiteRecoveryDrillReport, error) {
	p := op.Plan
	summary, ok := p.recoveryDrillSummary()
	if !ok {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	var profile string
	if target, bound := p.siteRecoveryCatalogTarget(); execute && bound {
		targets, paths, err := describeSiteRecoveryProfiles(ctx, cfg)
		key := target.ConsoleKey()
		if targets[key] != target {
			return "", false, nil, operationError("profile", errors.Join(ErrConflict, err))
		}
		profile = paths[key]
	} else {
		profile = siteProfile(cfg.SiteRecoveryDrills, p, func(p delivery.SiteRecoveryDrillProfile) (string, string) {
			return p.Name, p.Version
		})
	}
	if profile == "" {
		return "", false, nil, operationError("profile", ErrInvalid)
	}
	plan := delivery.SiteRecoveryDrillPlan{RestoreIntent: delivery.RestoreIntent{Name: p.Target, Version: p.Version,
		ArtifactSHA256: p.ArtifactSHA256, BaselineSHA256: p.BaselineSHA256, SHA256: p.SHA256}, Summary: summary}
	var report delivery.SiteRecoveryDrillReport
	var dispatched bool
	var err error
	if filesOnly {
		report, dispatched, err = delivery.PublishSiteRecoveryFiles(ctx, profile, op.ID, plan, gate)
	} else {
		report, dispatched, err = delivery.ExecuteSiteRecoveryDrill(ctx, profile, op.ID, plan, execute, gate)
	}
	if !execute && errors.Is(err, delivery.ErrSiteRecoveryFilesPending) {
		return recoveryFilesPending, false, nil, nil
	}
	if err != nil {
		return "", dispatched, nil, err
	}
	if !report.ObjectivesMet {
		return recoveryObjectivesMissed, dispatched, &report, nil
	}
	return "restored", dispatched, &report, nil
}
