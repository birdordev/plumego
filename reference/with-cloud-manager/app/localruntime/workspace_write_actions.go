package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"with-cloud-manager/internal/identity"
)

const WorkspaceWriteActionsMigration = "0440_local_workspace_write_actions"

type workspaceWriteActions []string

func (actions *workspaceWriteActions) UnmarshalJSON(raw []byte) error {
	var decoded []string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	if decoded == nil || !workspaceWriteActions(decoded).valid() {
		return ErrInvalid
	}
	*actions = decoded
	return nil
}

func (actions workspaceWriteActions) valid() bool {
	var seen []string
	for _, action := range actions {
		if !validWorkspaceWriteAction(action) || slices.Contains(seen, action) {
			return false
		}
		seen = append(seen, action)
	}
	return true
}

func validWorkspaceWriteAction(action string) bool {
	switch action {
	case "edit", "copy", "move", "archive", "extract", "trash", "restore", "upload":
		return true
	default:
		return false
	}
}

func (actions workspaceWriteActions) needsKey() bool {
	return slices.Contains(actions, "edit") || slices.Contains(actions, "upload")
}

func (mount workspaceMount) allowsAction(action string) bool {
	if mount.WriteActions != nil {
		return slices.Contains(mount.WriteActions, action)
	}
	return legacyWorkspaceAction(action, mount.EditKeyFile != "", mount.AllowUpload, mount.AllowCopy, mount.AllowMove, mount.AllowRecycle, mount.AllowArchive)
}

func (source WorkspaceSource) allowsAction(action string) bool {
	if source.WriteActions != nil {
		return slices.Contains(*source.WriteActions, action)
	}
	return legacyWorkspaceAction(action, len(source.WritePublicKey) != 0, source.Upload, source.Copy, source.Move, source.Recycle, source.Archive)
}

func legacyWorkspaceAction(action string, edit, upload, copyFile, move, recycle, archive bool) bool {
	switch action {
	case "edit":
		return edit
	case "upload":
		return upload
	case "copy":
		return copyFile
	case "move":
		return move
	case "trash", "restore":
		return recycle
	case "archive", "extract":
		return archive
	default:
		return false
	}
}

const workspaceActionCondition = `CASE WHEN w.write_paths ? $4::text
	THEN COALESCE((w.write_paths->$4::text) ? $6::text, false)
	ELSE COALESCE((w.write_actions->$4::text) ? $6::text,
	CASE $6::text
		WHEN 'edit' THEN w.write_keys ? $4::text
		WHEN 'upload' THEN w.upload_sources->>$4::text='true'
		WHEN 'copy' THEN w.copy_sources->>$4::text='true'
		WHEN 'move' THEN w.move_sources->>$4::text='true'
		WHEN 'trash' THEN w.recycle_sources->>$4::text='true'
		WHEN 'restore' THEN w.recycle_sources->>$4::text='true'
		WHEN 'archive' THEN w.archive_sources->>$4::text='true'
		WHEN 'extract' THEN w.archive_sources->>$4::text='true'
		ELSE false
	END) END`

const workspaceCatalogWriteKey = `CASE WHEN w.write_actions ? $4::text THEN w.policy_write_keys->>$4::text ELSE w.write_keys->>$4::text END`

func checkWorkspaceActionReady(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan) error {
	paths, err := readWorkspaceOperationPaths(ctx, tx, scope, connector, p)
	if err != nil {
		return err
	}
	if !paths.allowsPlan(p) {
		return ErrConflict
	}
	return nil
}

func checkWorkspaceBatchReady(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, items []OperationInput) error {
	if len(items) == 0 {
		return ErrInvalid
	}
	first := items[0].Plan
	paths, err := readWorkspaceOperationPaths(ctx, tx, scope, connector, first)
	if err != nil {
		return err
	}
	for _, item := range items {
		p := item.Plan
		if p.Target != first.Target || p.Generation != first.Generation || p.Action != first.Action || !paths.allowsPlan(p) {
			return ErrConflict
		}
	}
	return nil
}

func readWorkspaceOperationPaths(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan) (workspaceOperationPaths, error) {
	var raw, rawRead []byte
	err := tx.QueryRowContext(ctx, `SELECT w.write_paths->$4::text,`+workspaceCatalogScopes+`->$4::text FROM cmp_local_workspace_catalogs w
		JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE (w.tenant_id,w.project_id,w.connector_id)=($1,$2,$3) AND `+workspaceSiteKeyCondition+`
		AND `+workspaceActionCondition+` AND (NOT $7 OR w.tar_gzip_sources->>$4::text='true') FOR SHARE OF w`,
		scope.Tenant, scope.Project, connector, p.Target, p.Generation, p.Action, p.requiresWorkspaceTarGzip()).Scan(&raw, &rawRead)
	if errors.Is(err, sql.ErrNoRows) {
		return workspaceOperationPaths{}, ErrConflict
	}
	if err != nil {
		return workspaceOperationPaths{}, err
	}
	return decodeWorkspaceOperationPaths(raw, rawRead)
}
