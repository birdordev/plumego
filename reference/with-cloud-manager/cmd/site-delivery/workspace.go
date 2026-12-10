package main

import (
	"context"
	"encoding/json"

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
