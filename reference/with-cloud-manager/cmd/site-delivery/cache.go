package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func cacheBackupCommand(ctx context.Context, action, profile, destination string, out *json.Encoder) error {
	var result delivery.SnapshotManifest
	var err error
	if action == "cache-backup" {
		result, err = delivery.BackupSiteCache(ctx, profile)
	} else {
		result, err = delivery.StageCacheRestore(ctx, profile, destination)
	}
	if err != nil {
		return err
	}
	return out.Encode(result)
}

func cacheAOFApprovalCommand(ctx context.Context, profile, id string, out *json.Encoder) error {
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanCacheAOFRestore(ctx, profile)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}
