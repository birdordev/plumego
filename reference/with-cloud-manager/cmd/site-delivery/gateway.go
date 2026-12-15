package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func gatewayCommand(ctx context.Context, command, profile, id string, out *json.Encoder) error {
	if command == "gateway-bootstrap" {
		data, err := delivery.GatewayBootstrap(profile)
		if err != nil {
			return err
		}
		return out.Encode(json.RawMessage(data))
	}
	if id == "" {
		return errors.New("operation ID required")
	}
	gateway, err := delivery.LoadGateway(profile)
	if err != nil {
		return err
	}
	plan, err := gateway.Plan(ctx)
	if err != nil {
		return err
	}
	if plan.ProjectOriginsSHA256 != "" {
		return errors.New("native project origins require the managed gateway release preflight")
	}
	action := plan.Lifecycle
	if action == "" {
		action = "apply"
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: localruntime.OperationPlan{
		Kind: "site-gateway", Target: plan.Name, Action: action, Version: plan.Version, SHA256: plan.SHA256,
		ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256, Manifest: plan.Manifest,
	}})
}
