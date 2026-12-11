package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const WorkspaceArchiveMigration = "0403_local_workspace_archive"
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
	return files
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
		Resource: input.Target, Manifest: string(files), ArtifactSHA256: digest(files)}
	p.SHA256 = p.archiveFingerprint()
	if !p.valid() {
		return Operation{}, ErrInvalid
	}
	var result Operation
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		if err := checkWorkspaceArchiveReady(ctx, tx, scope, connector, p); err != nil {
			return err
		}
		result, _, err = insertLocalOperation(ctx, tx, actor, connector, OperationInput{ID: input.ID, Plan: p})
		return err
	})
	return result, err
}

func checkWorkspaceArchiveReady(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan) error {
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_local_workspace_catalogs w
		JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE (w.tenant_id,w.project_id,w.connector_id)=($1,$2,$3) AND `+workspaceSiteKeyCondition+`
		AND w.archive_sources->>$4::text='true')`, scope.Tenant, scope.Project, connector, p.Target, p.Generation).Scan(&enabled)
	if err == nil && !enabled {
		return ErrConflict
	}
	return err
}

func workspaceArchiveOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool) {
	files := op.Plan.archiveFiles()
	if len(files) == 0 {
		return "", false
	}
	plan := delivery.WorkspaceArchive{ID: op.ID, Action: op.Plan.Action, Target: op.Plan.Resource, Files: files}
	for _, mount := range config.Workspaces {
		if mount.Name != op.Plan.Target || !mount.AllowArchive {
			continue
		}
		reader, err := delivery.OpenWorkspaceReader(mount.Profile)
		if err != nil {
			return "", false
		}
		defer func() { _ = reader.Close() }()
		if !isWorkspaceGeneration(reader, op.Plan.Generation) {
			return "", false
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
				return state, changed
			}
			return "", changed
		}
		if op.WriteAuthorizedAt != nil {
			if observed, err := reader.ObserveArchive(ctx, plan); err == nil && observed {
				return state, false
			}
		}
		return "", false
	}
	return "", false
}
