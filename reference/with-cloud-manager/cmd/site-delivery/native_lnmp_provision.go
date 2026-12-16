package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
)

func nativeLNMPProvisionCommand(ctx context.Context, action, profile, planPath, operation, fingerprint string, out *json.Encoder) error {
	if action == "native-lnmp-provision-plan" {
		plan, err := delivery.PlanNativeLNMPProvision(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(plan)
	}
	var plan delivery.NativeLNMPProvisionPlan
	if err := delivery.DecodeFile(planPath, &plan); err != nil {
		return err
	}
	if operation == "" || plan.SHA256 != fingerprint {
		return errors.New("native LNMP provisioning requires the saved plan digest and operation ID")
	}
	if action == "native-lnmp-provision-status" {
		result, err := delivery.ObserveNativeLNMPProvision(ctx, profile, operation, plan)
		return errors.Join(err, out.Encode(result))
	}
	result, err := delivery.ExecuteNativeLNMPProvision(ctx, profile, operation, plan, func(ctx context.Context) error { return ctx.Err() })
	return errors.Join(err, out.Encode(result))
}
