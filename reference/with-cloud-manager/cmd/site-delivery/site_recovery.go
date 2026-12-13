package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func mysqlPITRPlanCommand(ctx context.Context, profile, id string, out *json.Encoder) error {
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanMySQLPITR(ctx, profile)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}

func postgresPITRPlanCommand(ctx context.Context, profile, id string, out *json.Encoder) error {
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanPostgresPITR(ctx, profile)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}

func pvcRecoveryCommand(ctx context.Context, profile, id string, out *json.Encoder) error {
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanPVCRecovery(ctx, profile)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}

func siteRecoveryPointCommand(ctx context.Context, command, profile, repository, id, fingerprint string, out *json.Encoder) error {
	var receipt delivery.SiteRecoveryReceipt
	var err error
	switch command {
	case "site-recovery-point-record":
		receipt, err = delivery.RecordSiteRecoveryPoint(ctx, profile)
	case "site-recovery-point-verify":
		receipt, err = delivery.VerifySiteRecoveryPoint(ctx, repository, id, fingerprint)
	case "site-recovery-point-retire":
		receipt, err = delivery.RetireSiteRecoveryPoint(ctx, repository, id, fingerprint)
	default:
		return errors.New("unknown site recovery point command")
	}
	if err != nil {
		return err
	}
	return out.Encode(receipt)
}

func siteRecoveryDrillCommand(ctx context.Context, command, profile, id, fingerprint string, out *json.Encoder) error {
	if id == "" {
		return errors.New("operation ID required")
	}
	if command == "site-recovery-drill-report" {
		report, err := delivery.VerifySiteRecoveryDrill(ctx, profile, id, fingerprint)
		if err != nil {
			return err
		}
		return out.Encode(report)
	}
	plan, err := delivery.PlanSiteRecoveryDrill(ctx, profile)
	if err != nil {
		return err
	}
	summary, err := json.Marshal(plan.Summary)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: localruntime.OperationPlan{
		Kind: localruntime.SiteRecoveryDrillKind, Target: plan.Name, Action: "restore", Version: plan.Version, SHA256: plan.SHA256,
		ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256, Manifest: string(summary),
	}})
}

func nativeLNMPRecoveryCommand(ctx context.Context, command, profile, repository, id, fingerprint, destination string, out *json.Encoder) error {
	var receipt delivery.SiteRecoveryReceipt
	var err error
	switch command {
	case "native-lnmp-recovery-record":
		receipt, err = delivery.RecordNativeLNMPRecoveryPoint(ctx, profile)
	case "native-lnmp-recovery-stage":
		receipt, err = delivery.StageNativeLNMPRecoveryPoint(ctx, repository, id, fingerprint, destination)
	default:
		return errors.New("unknown native LNMP recovery command")
	}
	if err != nil {
		return err
	}
	return out.Encode(receipt)
}
