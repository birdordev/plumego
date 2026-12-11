package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/localruntime"
)

func podmanResourceCommand(ctx context.Context, command, profile, action, resource, id string, out *json.Encoder) error {
	if command == "podman-resources" {
		items, err := localruntime.InspectPodmanResources(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(items)
	}
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanPodmanResource(ctx, profile, action, resource)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}
