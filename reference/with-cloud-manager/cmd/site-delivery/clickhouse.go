package main

import (
	"context"
	"encoding/json"

	"with-cloud-manager/app/delivery"
)

func clickHouseBackupCommand(ctx context.Context, action, profile, destination string, out *json.Encoder) error {
	var result delivery.SnapshotManifest
	var err error
	if action == "clickhouse-backup" {
		result, err = delivery.BackupSiteClickHouse(ctx, profile)
	} else {
		result, err = delivery.StageClickHouseRestore(ctx, profile, destination)
	}
	if err != nil {
		return err
	}
	return out.Encode(result)
}
