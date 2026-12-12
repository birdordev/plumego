package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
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

func clickHouseChainCommand(ctx context.Context, action, profile, destination, fingerprint string, out *json.Encoder) error {
	var result delivery.ClickHouseChainReceipt
	var err error
	if action == "clickhouse-chain-backup" {
		result, err = delivery.BackupClickHouseChain(ctx, profile)
	} else {
		result, err = delivery.StageClickHouseChainRestore(ctx, profile, destination, fingerprint)
	}
	if err != nil {
		return err
	}
	return out.Encode(result)
}

func clickHouseKeeperCommand(ctx context.Context, action, profile, fingerprint string, out *json.Encoder) error {
	var result delivery.ClickHouseKeeperReceipt
	var err error
	if action == "clickhouse-keeper-plan" {
		result, err = delivery.PlanClickHouseKeeperRecovery(ctx, profile)
	} else {
		result, err = delivery.ApplyClickHouseKeeperRecovery(ctx, profile, fingerprint)
	}
	if err != nil {
		return err
	}
	return out.Encode(result)
}

func clickHouseKeeperApprovalCommand(ctx context.Context, profile, id string, out *json.Encoder) error {
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanClickHouseKeeper(ctx, profile)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}

func clickHouseRestoreApprovalCommand(ctx context.Context, profile, id string, out *json.Encoder) error {
	if id == "" {
		return errors.New("operation ID required")
	}
	plan, err := localruntime.PlanClickHouseRestore(ctx, profile)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: plan})
}
