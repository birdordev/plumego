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
	err := tx.QueryRowContext(ctx, `SELECT upload_id,next_offset,expires_at,submitted,manifest,requester,requester_revision,site_key,queued
		FROM cmp_local_workspace_uploads WHERE `+workspaceUploadKey+` AND expires_at>statement_timestamp()`,
		scope.Tenant, scope.Project, connector, id).Scan(&record.ID, &record.NextOffset, &record.ExpiresAt, &record.Submitted,
		&raw, &record.requester, &record.revision, &record.siteKey, &record.Queued)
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
	plan := OperationPlan{Target: m.Workspace, Generation: m.Generation, Action: "upload", Resource: m.Path}
	key, err := currentWorkspaceWriteKey(ctx, tx, scope, connector, plan)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || digest(raw) != m.KeySHA256 {
		return "", ErrConflict
	}
	return key, nil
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
	// 获取项目锁后读取配额和用量，须能看到前一事务已提交的预留。
	err = dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, revision, err := lockWorkspaceUploadActor(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		if _, err := checkWorkspaceWriter(ctx, tx, actor, connector, m.Workspace); err != nil {
			return err
		}
		old, err := readWorkspaceUpload(ctx, tx, scope, connector, m.ID)
		if err == nil {
			if !old.owned(actor, revision) || old.manifest != m {
				return ErrConflict
			}
			if !old.Queued {
				result = old.WorkspaceUploadState
				return nil
			}
		} else if !errors.Is(err, ErrMissing) {
			return err
		}
		key, err := currentWorkspaceUploadKey(ctx, tx, scope, connector, m)
		if err != nil {
			return err
		}
		quota, err := readWorkspaceUploadQuota(ctx, tx, scope, false)
		if err != nil {
			return err
		}
		if quota.Active >= quota.SessionLimit || quota.ByteLimit == 0 || m.Size > quota.ByteLimit-quota.ReservedBytes {
			return ErrConflict
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO cmp_local_workspace_uploads
			(tenant_id,project_id,connector_id,upload_id,requester,requester_revision,manifest,site_key,expires_at)
			SELECT $1,$2,$3,$4,$5,$6::bigint,$7::jsonb,$8,statement_timestamp()+interval '1 hour'
			WHERE NOT EXISTS (SELECT FROM cmp_local_operations`+operationKey+`)
			ON CONFLICT (tenant_id,project_id,connector_id,upload_id) DO UPDATE
 SET queued=false,expires_at=GREATEST(EXCLUDED.expires_at,cmp_local_workspace_uploads.expires_at+interval '1 microsecond')
 WHERE cmp_local_workspace_uploads.queued AND cmp_local_workspace_uploads.expires_at>statement_timestamp()
 AND cmp_local_workspace_uploads.requester=EXCLUDED.requester
 AND cmp_local_workspace_uploads.requester_revision=EXCLUDED.requester_revision
 AND cmp_local_workspace_uploads.manifest=EXCLUDED.manifest AND cmp_local_workspace_uploads.site_key=EXCLUDED.site_key
 RETURNING upload_id,next_offset,expires_at,submitted`,
			scope.Tenant, scope.Project, connector, m.ID, actor.Principal, revision, raw, key).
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
	actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.Execute)
	if err != nil {
		return actor, 0, err
	}
	member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Execute)
	return actor, member.Revision, err
}

func (s Store) GetWorkspaceUpload(ctx context.Context, token string, scope identity.Scope, connector, id string) (WorkspaceUploadState, error) {
	var result WorkspaceUploadState
	if !workspaceJobID.MatchString(id) {
		return result, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Execute)
		if err != nil {
			return err
		}
		record, err := readWorkspaceUpload(ctx, tx, scope, connector, id)
		if errors.Is(err, ErrMissing) {
			op, err := readSubmittedWorkspaceUpload(ctx, tx, actor, connector, id)
			if err != nil {
				return err
			}
			result = WorkspaceUploadState{ID: op.ID, NextOffset: op.Plan.Size, Submitted: true}
			return nil
		}
		if err != nil {
			return err
		}
		if !record.owned(actor, member.Revision) {
			return ErrMissing
		}
		if _, err := checkWorkspaceWriter(ctx, tx, actor, connector, record.manifest.Workspace); err != nil {
			return err
		}
		result = record.WorkspaceUploadState
		return nil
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
		if _, err := checkWorkspaceWriter(ctx, tx, actor, connector, record.manifest.Workspace); err != nil {
			return err
		}
		if record.Queued {
			return ErrConflict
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
