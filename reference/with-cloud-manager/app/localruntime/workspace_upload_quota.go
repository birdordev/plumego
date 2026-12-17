package localruntime

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const WorkspaceUploadQuotaMigration = "0428_local_workspace_upload_quota"

const maxWorkspaceUploadQuotaRevision = 1<<53 - 1

type workspaceUploadQuotaState struct {
	Revision      int64 `json:"revision"`
	SessionLimit  int64 `json:"session_limit"`
	ByteLimit     int64 `json:"byte_limit"`
	Active        int64 `json:"active"`
	ReservedBytes int64 `json:"reserved_bytes"`
	MaxSessions   int64 `json:"max_sessions"`
	MaxBytes      int64 `json:"max_bytes"`
}

type workspaceUploadQuotaChange struct {
	Revision     *int64 `json:"revision"`
	SessionLimit *int64 `json:"session_limit"`
	ByteLimit    *int64 `json:"byte_limit"`
}

func readWorkspaceUploadQuota(ctx context.Context, tx *sql.Tx, scope identity.Scope) (workspaceUploadQuotaState, error) {
	state := workspaceUploadQuotaState{
		SessionLimit: workspaceUploadQuota, ByteLimit: workspaceUploadByteQuota,
		MaxSessions: workspaceUploadQuota, MaxBytes: workspaceUploadByteQuota,
	}
	err := tx.QueryRowContext(ctx, `SELECT revision,session_limit,byte_limit FROM cmp_local_workspace_upload_quotas
		WHERE (tenant_id,project_id)=($1,$2)`, scope.Tenant, scope.Project).Scan(&state.Revision, &state.SessionLimit, &state.ByteLimit)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return state, err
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
		FROM cmp_local_workspace_uploads u WHERE (u.tenant_id,u.project_id)=($1,$2) AND NOT u.queued
	)
	SELECT count(*) FILTER (WHERE active), COALESCE(sum(size) FILTER (WHERE active OR has_parts),0) FROM existing`,
		scope.Tenant, scope.Project).Scan(&state.Active, &state.ReservedBytes)
	return state, err
}

func (s Store) workspaceUploadQuota(ctx context.Context, token string, scope identity.Scope) (workspaceUploadQuotaState, error) {
	var state workspaceUploadQuotaState
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		var err error
		state, err = readWorkspaceUploadQuota(ctx, tx, scope)
		return err
	})
	return state, err
}

func (s Store) changeWorkspaceUploadQuota(ctx context.Context, token string, scope identity.Scope,
	change workspaceUploadQuotaChange,
) (workspaceUploadQuotaState, error) {
	var state workspaceUploadQuotaState
	if change.Revision == nil || *change.Revision < 0 || *change.Revision > maxWorkspaceUploadQuotaRevision ||
		change.SessionLimit == nil || *change.SessionLimit < 0 || *change.SessionLimit > workspaceUploadQuota ||
		change.ByteLimit == nil || *change.ByteLimit < 0 || *change.ByteLimit > workspaceUploadByteQuota {
		return state, ErrInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		state, err = readWorkspaceUploadQuota(ctx, tx, scope)
		if err != nil {
			return err
		}
		if state.Revision != *change.Revision {
			return ErrConflict
		}
		if state.SessionLimit == *change.SessionLimit && state.ByteLimit == *change.ByteLimit {
			return nil
		}
		if state.Revision == maxWorkspaceUploadQuotaRevision {
			return ErrConflict
		}
		state.Revision++
		state.SessionLimit, state.ByteLimit = *change.SessionLimit, *change.ByteLimit
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_local_workspace_upload_quotas
			(tenant_id,project_id,revision,session_limit,byte_limit) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (tenant_id,project_id) DO UPDATE SET revision=excluded.revision,
				session_limit=excluded.session_limit,byte_limit=excluded.byte_limit`,
			scope.Tenant, scope.Project, state.Revision, state.SessionLimit, state.ByteLimit); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
			VALUES ($1,$2,'project_access','workspace_upload_quota_changed',$2,'file_workspace','',$3,'accepted',clock_timestamp())`,
			scope.Tenant, scope.Project, actor.Principal)
		return err
	})
	return state, err
}
