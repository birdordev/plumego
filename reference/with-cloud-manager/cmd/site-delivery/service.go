package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func serviceCommand(ctx context.Context, command, profile, action, id string, out *json.Encoder) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	switch command {
	case "service-host-id":
		binding, err := delivery.ServiceHostIdentity()
		if err != nil {
			return err
		}
		return out.Encode(map[string]string{"host_sha256": binding})
	case "service-status":
		status, err := delivery.InspectService(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(status)
	}
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := delivery.PlanService(ctx, profile, action)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: localruntime.OperationPlan{
		Kind: "site-systemd", Target: plan.Name, Action: plan.Action, Version: plan.Version, SHA256: plan.SHA256,
		ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256,
	}})
}
