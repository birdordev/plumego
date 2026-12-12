package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/localruntime"
)

func nativeContainerCommand(ctx context.Context, command, profile, action, id string, out *json.Encoder) error {
	if command == "container-status" {
		state, err := localruntime.InspectNativeContainer(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(state)
	}
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanNativeContainer(ctx, profile, action)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}

func containerLifecycleCommand(ctx context.Context, command, profile, action, id string, out *json.Encoder) error {
	if command == "container-lifecycle-status" {
		state, err := localruntime.InspectContainerLifecycle(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(state)
	}
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanContainerLifecycle(ctx, profile, action)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}
