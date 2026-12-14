package main

import (
	"context"
	"encoding/json"

	"with-cloud-manager/app/delivery"
)

func websiteBackupCommand(ctx context.Context, command, profile, destination string, output *json.Encoder) error {
	if command == "website-backup" {
		snapshot, err := delivery.BackupWebsiteFiles(ctx, profile)
		if err != nil {
			return err
		}
		return output.Encode(snapshot)
	}
	if err := delivery.RestoreWebsiteFiles(ctx, profile, destination); err != nil {
		return err
	}
	return output.Encode(map[string]string{"state": "restored"})
}

func snapshotTransferCommand(ctx context.Context, command, profile, manifestSHA string, output *json.Encoder) error {
	if command == "snapshot-remote-list" {
		catalog, err := delivery.ListRemoteSnapshots(ctx, profile)
		if err != nil {
			return err
		}
		return output.Encode(catalog)
	}
	if command == "snapshot-discard-fetch" {
		if err := delivery.DiscardSnapshotFetch(ctx, profile, manifestSHA); err != nil {
			return err
		}
		return output.Encode(map[string]string{"state": "discarded"})
	}
	var receipt delivery.SnapshotTransferReceipt
	var err error
	switch command {
	case "snapshot-upload":
		receipt, err = delivery.TransferSnapshot(ctx, profile)
	case "snapshot-remote-verify":
		receipt, err = delivery.VerifyRemoteSnapshot(ctx, profile, manifestSHA)
	default:
		receipt, err = delivery.FetchSnapshot(ctx, profile, manifestSHA)
	}
	if err != nil {
		return err
	}
	return output.Encode(receipt)
}
