package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func nativeLNMPInstallCommand(ctx context.Context, action, packages, bootstrap, fingerprint string, out *json.Encoder) error {
	switch action {
	case "native-lnmp-db-init":
		result, err := delivery.InitializeNativeLNMPDatabase(ctx, bootstrap)
		if err != nil {
			return err
		}
		return out.Encode(result)
	case "native-lnmp-package-plan":
		result, err := delivery.PlanNativeLNMPPackages(ctx, packages)
		if err != nil {
			return err
		}
		return out.Encode(result)
	default:
		result, err := delivery.ApplyNativeLNMPPackages(ctx, packages, fingerprint)
		if err != nil {
			return err
		}
		return out.Encode(result)
	}
}

func nativeLNMPReleaseCommand(ctx context.Context, action, profile, fingerprint string, out *json.Encoder) error {
	var result delivery.NativeLNMPReleaseResult
	var err error
	if action == "native-lnmp-release-plan" {
		result, err = delivery.PlanNativeLNMPRelease(ctx, profile)
	} else {
		result, err = delivery.ApplyNativeLNMPRelease(ctx, profile, fingerprint)
	}
	if result.Site != "" {
		return errors.Join(err, out.Encode(result))
	}
	return err
}

func nativeLNMPDatabaseApprovalCommand(ctx context.Context, action, profile, id, fingerprint string, out *json.Encoder) error {
	if action == "native-lnmp-db-observe" {
		evidence, err := delivery.ObserveNativeLNMPDatabase(ctx, profile, id, fingerprint)
		if err != nil {
			return err
		}
		return out.Encode(evidence)
	}
	plan, err := delivery.PlanNativeLNMPDatabase(ctx, profile)
	if err != nil {
		return err
	}
	if action == "native-lnmp-db-plan" {
		return out.Encode(plan)
	}
	if id == "" || plan.SHA256 != fingerprint {
		return errors.New("native LNMP database initialization requires the approved plan digest and operation ID")
	}
	evidence, _, err := delivery.ExecuteNativeLNMPDatabase(ctx, profile, id, plan, func(ctx context.Context) error { return ctx.Err() })
	if err != nil {
		return err
	}
	return out.Encode(evidence)
}

func nativeLNMPOperationPlan(ctx context.Context, profile, action, id string, out *json.Encoder) error {
	if id == "" {
		return errors.New("native LNMP operation ID is required")
	}
	plan, err := localruntime.PlanNativeLNMPRelease(ctx, profile, action)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}
