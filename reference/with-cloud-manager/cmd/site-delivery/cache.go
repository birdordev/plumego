package main

import (
	"context"
	"encoding/json"

	"with-cloud-manager/app/delivery"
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
