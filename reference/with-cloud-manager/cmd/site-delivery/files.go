package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func fileCommand(ctx context.Context, command, profile, id string, out *json.Encoder) error {
	if command == "files-list" {
		files, err := delivery.ListSiteFiles(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(files)
	}
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := delivery.PlanFilePublish(profile)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: localruntime.OperationPlan{
		Kind: "site-content", Target: plan.Name, Action: "publish", Version: plan.Version, SHA256: plan.SHA256,
		ArtifactSHA256: plan.ArtifactSHA256,
	}})
}
