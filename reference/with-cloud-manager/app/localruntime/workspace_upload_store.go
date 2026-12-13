package localruntime

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const workspaceUploadKey = `(tenant_id,project_id,connector_id,upload_id)=($1,$2,$3,$4)`

type workspaceUploadRecord struct {
	WorkspaceUploadState
	manifest  WorkspaceUploadManifest
	requester string
	siteKey   string
	revision  int64
}

func readWorkspaceUpload(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, id string) (workspaceUploadRecord, error) {
	var record workspaceUploadRecord
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT upload_id,next_offset,expires_at,submitted,manifest,requester,requester_revision,site_key
		FROM cmp_local_workspace_uploads WHERE `+workspaceUploadKey+` AND expires_at>statement_timestamp()`,
		scope.Tenant, scope.Project, connector, id).Scan(&record.ID, &record.NextOffset, &record.ExpiresAt, &record.Submitted,
		&raw, &record.requester, &record.revision, &record.siteKey)
	if errors.Is(err, sql.ErrNoRows) {
		return record, ErrMissing
	}
	if err != nil {
		return record, err
	}
	return record, json.Unmarshal(raw, &record.manifest)
}

func (record workspaceUploadRecord) owned(actor identity.Scope, revision int64) bool {
	return record.requester == actor.Principal && record.revision == revision
}

func currentWorkspaceUploadKey(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, m WorkspaceUploadManifest) (string, error) {
	plan := OperationInput{ID: m.ID, Plan: OperationPlan{Target: m.Workspace, Generation: m.Generation}}
	key, err := currentWorkspaceEditKey(ctx, tx, scope, connector, plan)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || digest(raw) != m.KeySHA256 {
		return "", ErrConflict
	}
	var enabled bool
	err = tx.QueryRowContext(ctx, `SELECT upload_sources->>$4::text='true' FROM cmp_local_workspace_catalogs
		WHERE (tenant_id,project_id,connector_id)=($1,$2,$3) AND upload_sources ? $4::text`,
		scope.Tenant, scope.Project, connector, m.Workspace).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !enabled {
		return "", ErrConflict
	}
	return key, err
}

func (s Store) StartWorkspaceUpload(ctx context.Context, token string, scope identity.Scope, connector string, m WorkspaceUploadManifest) (WorkspaceUploadState, error) {
	var result WorkspaceUploadState
	if !m.valid() {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return result, err
	}
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, revision, err := lockWorkspaceUploadActor(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		old, err := readWorkspaceUpload(ctx, tx, scope, connector, m.ID)
		if err == nil {
			if !old.owned(actor, revision) || old.manifest != m {
				return ErrConflict
			}
			result = old.WorkspaceUploadState
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		key, err := currentWorkspaceUploadKey(ctx, tx, scope, connector, m)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `WITH existing AS (
			SELECT (u.manifest->>'size')::bigint AS size,
				u.expires_at>statement_timestamp() AND NOT EXISTS (
					SELECT FROM cmp_local_operations o
					WHERE (o.tenant_id,o.project_id,o.connector_id,o.operation_id)=(u.tenant_id,u.project_id,u.connector_id,u.upload_id)
					AND o.status IN ('succeeded','rejected','uncertain','cancelled')
				) AS active,
				EXISTS (
					SELECT FROM cmp_local_workspace_upload_parts p
					WHERE (p.tenant_id,p.project_id,p.connector_id,p.upload_id)=(u.tenant_id,u.project_id,u.connector_id,u.upload_id)
				) AS has_parts
			FROM cmp_local_workspace_uploads u WHERE (u.tenant_id,u.project_id)=($1,$2)
		)
		INSERT INTO cmp_local_workspace_uploads
			(tenant_id,project_id,connector_id,upload_id,requester,requester_revision,manifest,site_key,expires_at)
			SELECT $1,$2,$3,$4,$5,$6,$7::jsonb,$8,statement_timestamp()+interval '1 hour'
			WHERE (SELECT count(*) FILTER (WHERE active) < $9 AND
				COALESCE(sum(size) FILTER (WHERE active OR has_parts),0) + $10::bigint <= $11::bigint FROM existing)
			ON CONFLICT DO NOTHING RETURNING upload_id,next_offset,expires_at,submitted`,
			scope.Tenant, scope.Project, connector, m.ID, actor.Principal, revision, raw, key,
			workspaceUploadQuota, m.Size, workspaceUploadByteQuota).
			Scan(&result.ID, &result.NextOffset, &result.ExpiresAt, &result.Submitted)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return recordChange(ctx, tx, actor, m.ID, "workspace_upload_started")
	})
	return result, err
}

func lockWorkspaceUploadActor(ctx context.Context, tx *sql.Tx, token string, scope identity.Scope) (identity.Scope, int64, error) {
	actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
	if err != nil {
		return actor, 0, err
	}
	member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage)
	return actor, member.Revision, err
}

func (s Store) GetWorkspaceUpload(ctx context.Context, token string, scope identity.Scope, connector, id string) (WorkspaceUploadState, error) {
	var result WorkspaceUploadState
	if !workspaceJobID.MatchString(id) {
		return result, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage)
		if err != nil {
			return err
		}
		record, err := readWorkspaceUpload(ctx, tx, scope, connector, id)
		if err == nil && !record.owned(actor, member.Revision) {
			return ErrMissing
		}
		result = record.WorkspaceUploadState
		return err
	})
	return result, err
}

func (s Store) PutWorkspaceUpload(ctx context.Context, token string, scope identity.Scope, connector, id string,
	part WorkspaceUploadPart,
) (WorkspaceUploadState, error) {
	var result WorkspaceUploadState
	if !workspaceJobID.MatchString(id) || !part.Sealed.valid(workspaceReceiptLimit) {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(part.Sealed)
	if err != nil {
		return result, err
	}
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, revision, err := lockWorkspaceUploadActor(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		record, err := readWorkspaceUpload(ctx, tx, scope, connector, id)
		if err != nil {
			return err
		}
		if !record.owned(actor, revision) {
			return ErrMissing
		}
		size := record.manifest.partSize(part.Offset)
		if size <= 0 || int64(len(part.Sealed.Data)) != size+16 {
			return ErrInvalid
		}
		args := []any{scope.Tenant, scope.Project, connector, id, part.Offset, raw}
		result = record.WorkspaceUploadState
		if part.Offset < record.NextOffset {
			var identical bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM cmp_local_workspace_upload_parts
				WHERE `+workspaceUploadKey+` AND byte_offset=$5 AND sealed=$6::jsonb)`, args...).Scan(&identical); err != nil {
				return err
			}
			if !identical {
				return ErrConflict
			}
			return nil
		}
		if record.Submitted || part.Offset != record.NextOffset {
			return ErrConflict
		}
		if _, err := currentWorkspaceUploadKey(ctx, tx, scope, connector, record.manifest); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_local_workspace_upload_parts
			(tenant_id,project_id,connector_id,upload_id,byte_offset,sealed) VALUES ($1,$2,$3,$4,$5,$6::jsonb)`, args...); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `UPDATE cmp_local_workspace_uploads SET next_offset=$5 WHERE `+workspaceUploadKey+
			` RETURNING next_offset`, scope.Tenant, scope.Project, connector, id, part.Offset+size).Scan(&result.NextOffset)
	})
	return result, err
}
