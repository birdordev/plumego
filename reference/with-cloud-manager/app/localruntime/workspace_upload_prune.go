package localruntime

import (
	"context"
	"database/sql"
	"net/http"

	dbutil "github.com/birdordev/plumego/store/db"
	"with-cloud-manager/internal/identity"
)

type uploadPruneResult struct {
	Expired       int64 `json:"expired"`
	TerminalParts int64 `json:"terminal_parts"`
}

func pruneProjectUploads(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.ContentLength != 0 || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var result uploadPruneResult
	err := dbutil.WithTransaction(ctx, store.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, req.token, req.scope)
		if err != nil {
			return err
		}
		result, err = pruneUploadRecords(ctx, tx, actor.Tenant, actor.Project)
		if err != nil {
			return err
		}
		if result.Expired == 0 && result.TerminalParts == 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
 (tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
 VALUES ($1,$2,'project_access','workspace_upload_pruned',$2,'file_workspace','',$3,'accepted',clock_timestamp())`,
			actor.Tenant, actor.Project, actor.Principal)
		return err
	})
	return result, err
}

func PruneWorkspaceUploads(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := pruneUploadRecords(ctx, tx, tenant, project)
	return err
}

func pruneUploadRecords(ctx context.Context, tx *sql.Tx, tenant, project string) (uploadPruneResult, error) {
	var result uploadPruneResult
	parts, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_workspace_upload_parts p USING cmp_local_operations o
 WHERE (p.tenant_id,p.project_id)=($1,$2) AND
 (o.tenant_id,o.project_id,o.connector_id,o.operation_id)=(p.tenant_id,p.project_id,p.connector_id,p.upload_id)
 AND o.status IN ('succeeded','rejected','uncertain','cancelled')`, tenant, project)
	if err != nil {
		return result, err
	}
	result.TerminalParts, err = parts.RowsAffected()
	if err != nil {
		return result, err
	}
	records, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_workspace_uploads
 WHERE (tenant_id,project_id)=($1,$2) AND expires_at<=statement_timestamp()`, tenant, project)
	if err != nil {
		return result, err
	}
	result.Expired, err = records.RowsAffected()
	return result, err
}
