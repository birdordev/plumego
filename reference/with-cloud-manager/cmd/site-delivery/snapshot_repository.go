package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

func snapshotRepositoryCommand(ctx context.Context, command, root, fingerprint string, output *json.Encoder) error {
	switch command {
	case "snapshot-repository-status":
		result, err := delivery.InspectSnapshotRepository(ctx, root)
		if err != nil {
			return err
		}
		return output.Encode(result)
	case "snapshot-retention-plan":
		plan, err := delivery.PlanSnapshotRetention(ctx, root, time.Now())
		if err != nil {
			return err
		}
		return output.Encode(plan)
	case "snapshot-retention-apply":
		result, err := delivery.ApplySnapshotRetention(ctx, root, fingerprint, time.Now())
		if result.PlanSHA256 == "" {
			return err
		}
		return errors.Join(err, output.Encode(result))
	default:
		return errors.New("unknown snapshot repository command")
	}
}

func remoteSnapshotRetentionCommand(ctx context.Context, command, profile, policy, fingerprint string, output *json.Encoder) error {
	if command == "snapshot-remote-retention-plan" {
		plan, err := delivery.PlanRemoteSnapshotRetention(ctx, profile, policy, time.Now())
		if err != nil {
			return err
		}
		return output.Encode(plan)
	}
	result, err := delivery.ApplyRemoteSnapshotRetention(ctx, profile, policy, fingerprint, time.Now())
	if result.PlanSHA256 == "" {
		return err
	}
	return errors.Join(err, output.Encode(result))
}
