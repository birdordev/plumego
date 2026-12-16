package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const WorkspaceArchiveMigration = "0403_local_workspace_archive"
const WorkspaceTarGzipMigration = "0457_local_workspace_tar_gzip"
const workspaceArchiveKind = "workspace-archive"

type workspaceArchiveInput struct {
	ID         string                          `json:"id"`
	Workspace  string                          `json:"workspace"`
	Generation string                          `json:"generation"`
	Action     string                          `json:"action"`
	Target     string                          `json:"target"`
	Files      []delivery.WorkspaceArchiveFile `json:"files"`
}

func (p OperationPlan) archiveFingerprint() string {
	return digest([]byte(strings.Join([]string{"plumego.workspace.archive.v1", p.Target, p.Generation,
		p.Action, p.Resource, p.ArtifactSHA256}, "\x00")))
}

func (p OperationPlan) archiveFiles() []delivery.WorkspaceArchiveFile {
	var files []delivery.WorkspaceArchiveFile
	if len(p.Manifest) > 64<<10 || digest([]byte(p.Manifest)) != p.ArtifactSHA256 ||
		json.Unmarshal([]byte(p.Manifest), &files) != nil ||
		!delivery.ValidWorkspaceArchive(p.Action, p.Resource, files) {
		return nil
	}
	if p.Size != workspaceArchiveSize(files) {
		return nil
	}
	return files
}

func workspaceArchiveSize(files []delivery.WorkspaceArchiveFile) int64 {
	var size int64
	for _, file := range files {
		if file.Size != nil {
			size += *file.Size
		}
	}
	return size
}

func (p OperationPlan) requiresWorkspaceTarGzip() bool {
	if p.Kind != workspaceArchiveKind {
		return false
	}
	if p.Action == "archive" {
		return delivery.WorkspaceArchiveFormat(p.Resource) == "tar.gz"
	}
	files := p.archiveFiles()
	return len(files) == 1 && delivery.WorkspaceArchiveFormat(files[0].Path) == "tar.gz"
}

func (s Store) submitWorkspaceArchive(ctx context.Context, token string, scope identity.Scope, connector string,
	input workspaceArchiveInput,
) (Operation, error) {
	if !workspaceJobID.MatchString(input.ID) || !delivery.ValidWorkspaceArchive(input.Action, input.Target, input.Files) {
		return Operation{}, ErrInvalid
	}
	files, err := json.Marshal(input.Files)
	if err != nil {
		return Operation{}, err
	}
	p := OperationPlan{Kind: workspaceArchiveKind, Action: input.Action, Target: input.Workspace, Generation: input.Generation,
		Resource: input.Target, Manifest: string(files), ArtifactSHA256: digest(files), Size: workspaceArchiveSize(input.Files)}
	p.SHA256 = p.archiveFingerprint()
	if !p.valid() {
		return Operation{}, ErrInvalid
	}
	operation := OperationInput{ID: input.ID, Plan: p}
	var result Operation
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := lockWorkspaceWriter(ctx, tx, token, scope, connector, p.Target)
		if err != nil {
			return err
		}
		result, err = readMatchingLocalOperation(ctx, tx, actor, connector, operation)
		if !errors.Is(err, ErrMissing) {
			return err
		}
		if err := checkWorkspaceActionReady(ctx, tx, scope, connector, p); err != nil {
			return err
		}
		result, _, err = insertLocalOperation(ctx, tx, actor, connector, operation)
		return err
	})
	return result, err
}

func workspaceArchiveOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, authorize operationGate) (_ string, _ bool, retErr error) {
	files := op.Plan.archiveFiles()
	if len(files) == 0 {
		return "", false, operationError("workspace_archive_plan", ErrInvalid)
	}
	plan := delivery.WorkspaceArchive{ID: op.ID, Action: op.Plan.Action, Target: op.Plan.Resource, Files: files}
	for _, mount := range config.Workspaces {
		if mount.Name != op.Plan.Target || execute && !mount.allowsPlan(op.Plan) {
			continue
		}
		reader, err := delivery.OpenWorkspaceReader(mount.Profile)
		if err != nil {
			return "", false, operationError("workspace_archive_open", err)
		}
		defer func() { retErr = errors.Join(retErr, operationError("workspace_archive_close", reader.Close())) }()
		if !isWorkspaceGeneration(reader, op.Plan.Generation) {
			return "", false, operationError("workspace_archive_generation", ErrConflict)
		}
		state := "archived"
		if plan.Action == "extract" {
			state = "extracted"
		}
		if execute && authorize != nil {
			changed, err := reader.PublishArchive(ctx, plan, func(call context.Context) error {
				if !isWorkspaceGeneration(reader, op.Plan.Generation) {
					return errObservation
				}
				return authorize(call)
			})
			if err == nil {
				return state, changed, nil
			}
			return "", changed, operationError("workspace_archive_publish", err)
		}
		if op.WriteAuthorizedAt != nil {
			observed, err := reader.ObserveArchive(ctx, plan)
			if err != nil {
				return "", false, operationError("workspace_archive_observe", err)
			}
			if observed {
				return state, false, nil
			}
		}
		return "", false, nil
	}
	return "", false, operationError("workspace_archive_scope", ErrConflict)
}
