package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func databaseCommand(ctx context.Context, command, profile, id string, out *json.Encoder) error {
	if command == "database-backup" {
		snapshot, err := delivery.BackupDatabase(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(snapshot)
	}
	if command == "mysql-backup" {
		snapshot, err := delivery.BackupMySQL(ctx, profile)
		if err != nil {
			return err
		}
		return out.Encode(snapshot)
	}
	if id == "" {
		return errors.New("operation ID required")
	}
	prepare, kind := delivery.PlanDatabaseRestore, "site-postgres-restore"
	if command == "mysql-restore-plan" {
		prepare, kind = delivery.PlanMySQLRestore, "site-mysql-restore"
	}
	plan, err := prepare(ctx, profile)
	if err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: localruntime.OperationPlan{
		Kind: kind, Target: plan.Name, Action: "restore", Version: plan.Version, SHA256: plan.SHA256,
		ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256,
	}})
}
