package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	dbutil "github.com/birdordev/plumego/store/db"
	"with-cloud-manager/internal/identity"
)

const WorkspaceUploadQueueMigration = "0485_local_workspace_upload_queue"
const workspaceQueueRoute = workspaceRoot + "/upload-queue"
const maxQueuedPerWriter = 32
const maxQueuedPerProject = 256

func queueWorkspaceUploads(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input struct {
		Items []WorkspaceUploadManifest `json:"items"`
	}
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 20 * 4096}); err != nil {
		return nil, err
	}
	items := input.Items
	if len(items) == 0 || len(items) > 20 {
		return nil, ErrInvalid
	}
	ids, paths := map[string]bool{}, map[string]bool{}
	for _, m := range items {
		if !m.valid() || m.Workspace != items[0].Workspace || m.Generation != items[0].Generation || ids[m.ID] || paths[m.Path] {
			return nil, ErrInvalid
		}
		ids[m.ID], paths[m.Path] = true, true
	}
	err := dbutil.WithTransaction(ctx, store.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, revision, err := lockWorkspaceUploadActor(ctx, tx, req.token, req.scope)
		if err != nil {
			return err
		}
		if _, err := checkWorkspaceWriter(ctx, tx, actor, req.id, items[0].Workspace); err != nil {
			return err
		}
		for _, m := range items {
			if err := enqueueWorkspaceManifest(ctx, tx, actor, revision, req.id, m); err != nil {
				return err
			}
		}
		// 整批在项目锁内登记，容量不足时连同本批审计一起回滚。
		var total, owned int
		if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE requester=$3)
 FROM cmp_local_workspace_uploads WHERE (tenant_id,project_id)=($1,$2)
 AND queued AND expires_at>statement_timestamp()`, actor.Tenant, actor.Project, actor.Principal).Scan(&total, &owned); err != nil {
			return err
		}
		if total > maxQueuedPerProject || owned > maxQueuedPerWriter {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]int{"count": len(items)}, nil
}

func enqueueWorkspaceManifest(ctx context.Context, tx *sql.Tx, actor identity.Scope, revision int64, connector string, m WorkspaceUploadManifest) error {
	key, err := currentWorkspaceUploadKey(ctx, tx, actor, connector, m)
	if err != nil {
		return err
	}
	old, err := readWorkspaceUpload(ctx, tx, actor, connector, m.ID)
	if err == nil {
		if !old.owned(actor, revision) || old.manifest != m || old.siteKey != key || old.Submitted {
			return ErrConflict
		}
		return nil
	}
	if !errors.Is(err, ErrMissing) {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO cmp_local_workspace_uploads
 (tenant_id,project_id,connector_id,upload_id,requester,requester_revision,manifest,site_key,queued,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,$7::jsonb,$8,true,statement_timestamp()+interval '1 hour'
 WHERE NOT EXISTS (SELECT FROM cmp_local_operations`+operationKey+`) ON CONFLICT DO NOTHING`,
		actor.Tenant, actor.Project, connector, m.ID, actor.Principal, revision, raw, key)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrConflict
	}
	return recordChange(ctx, tx, actor, m.ID, "workspace_upload_queued")
}
