package main

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
)

func workspaceCommand(ctx context.Context, command, profile, relative, after, revision, source string, out *json.Encoder) error {
	switch command {
	case "workspace-list":
		page, err := delivery.ListWorkspace(ctx, profile, relative, after)
		if err != nil {
			return err
		}
		return out.Encode(page)
	case "workspace-read":
		value, err := delivery.ReadWorkspaceText(profile, relative)
		if err != nil {
			return err
		}
		return out.Encode(value)
	case "workspace-trash":
		receipt, err := delivery.TrashWorkspaceFile(profile, relative)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "workspace-restore":
		receipt, err := delivery.RestoreWorkspaceTrash(profile, relative)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "workspace-mkdir":
		if err := delivery.WorkspaceMkdir(profile, relative); err != nil {
			return err
		}
		return out.Encode(map[string]string{"state": "created"})
	default:
		value, err := delivery.EditWorkspaceText(profile, relative, revision, source)
		if err != nil {
			return err
		}
		return out.Encode(value)
	}
}

func workspaceBatchCommand(ctx context.Context, profile, plan string, out *json.Encoder) error {
	report, err := delivery.RunWorkspaceBatch(ctx, profile, plan)
	if err != nil {
		return err
	}
	if err := out.Encode(report); err != nil {
		return err
	}
	if !report.Complete {
		return errors.New("workspace batch has incomplete items")
	}
	return nil
}
