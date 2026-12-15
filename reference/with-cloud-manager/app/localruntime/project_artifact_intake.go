package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

func (cfg collectorConfig) projectArtifactReader(upload delivery.ProjectArtifactUpload) (*delivery.WorkspaceReader, error) {
	if upload == (delivery.ProjectArtifactUpload{}) {
		return nil, nil
	}
	for _, mount := range cfg.Workspaces {
		if mount.Name != upload.Workspace {
			continue
		}
		subject := OperationPlan{Kind: workspaceUploadKind, Action: "upload", Target: upload.Workspace, Resource: upload.Path}
		if !mount.allowsPlan(subject) {
			return nil, ErrConflict
		}
		reader, err := delivery.OpenWorkspaceReader(mount.Profile)
		if err != nil {
			return nil, err
		}
		if !isWorkspaceGeneration(reader, upload.Generation) {
			return nil, errors.Join(ErrConflict, reader.Close())
		}
		return reader, nil
	}
	return nil, ErrMissing
}

func checkProjectArtifactUpload(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, manifest projectReleaseManifest) error {
	if manifest.Registration == nil || manifest.Registration.Draft.Upload == (delivery.ProjectArtifactUpload{}) {
		return nil
	}
	upload := manifest.Registration.Draft.Upload
	op, err := readOperation(ctx, tx, scope, connector, upload.ID)
	if errors.Is(err, ErrMissing) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if op.Status != operationSucceeded || op.WriteAuthorizedAt == nil || op.Receipt == nil ||
		op.Receipt.State != "uploaded" || op.Receipt.Status != operationSucceeded || op.Receipt.SHA256 != op.Plan.SHA256 ||
		op.Plan.Kind != workspaceUploadKind || op.Plan.Action != "upload" || op.Plan.Target != upload.Workspace ||
		op.Plan.Resource != upload.Path || op.Plan.ArtifactSHA256 != upload.SHA256 ||
		op.Plan.Generation != upload.Generation || op.Plan.Size != upload.Size {
		return ErrConflict
	}
	return nil
}
