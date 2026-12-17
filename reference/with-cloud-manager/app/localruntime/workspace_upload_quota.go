package localruntime

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const WorkspaceUploadQuotaMigration = "0428_local_workspace_upload_quota"

const maxWorkspaceUploadQuotaRevision = 1<<53 - 1

type workspaceUploadUsage struct {
	Queued           int64 `json:"queued"`
	Transferring     int64 `json:"transferring"`
	Ready            int64 `json:"ready"`
	Submitted        int64 `json:"submitted"`
	Expired          int64 `json:"expired"`
	Reclaimable      int64 `json:"reclaimable"`
	ReclaimableBytes int64 `json:"reclaimable_bytes"`
	QueueLimit       int64 `json:"queue_limit"`
}

type workspaceUploadQuotaState struct {
	Usage         *workspaceUploadUsage `json:"usage,omitempty"`
	Revision      int64                 `json:"revision"`
	SessionLimit  int64                 `json:"session_limit"`
	ByteLimit     int64                 `json:"byte_limit"`
	Active        int64                 `json:"active"`
	ReservedBytes int64                 `json:"reserved_bytes"`
	MaxSessions   int64                 `json:"max_sessions"`
	MaxBytes      int64                 `json:"max_bytes"`
}

type workspaceUploadQuotaChange struct {
	Revision     *int64 `json:"revision"`
	SessionLimit *int64 `json:"session_limit"`
	ByteLimit    *int64 `json:"byte_limit"`
}

func readWorkspaceUploadQuota(ctx context.Context, tx *sql.Tx, scope identity.Scope, details bool) (workspaceUploadQuotaState, error) {
	state := workspaceUploadQuotaState{
		SessionLimit: workspaceUploadQuota, ByteLimit: workspaceUploadByteQuota,
		MaxSessions: workspaceUploadQuota, MaxBytes: workspaceUploadByteQuota,
	}
	err := tx.QueryRowContext(ctx, `SELECT revision,session_limit,byte_limit FROM cmp_local_workspace_upload_quotas
		WHERE (tenant_id,project_id)=($1,$2)`, scope.Tenant, scope.Project).Scan(&state.Revision, &state.SessionLimit, &state.ByteLimit)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return state, err
	}
	usage := workspaceUploadUsage{QueueLimit: maxQueuedPerProject}
	err = tx.QueryRowContext(ctx, migrations.LocalWorkspaceUploadUsage(), scope.Tenant, scope.Project, details).
		Scan(&state.Active, &state.ReservedBytes, &usage.Queued, &usage.Transferring, &usage.Ready, &usage.Submitted,
			&usage.Expired, &usage.Reclaimable, &usage.ReclaimableBytes)
	if details {
		state.Usage = &usage
	}
	return state, err
}

func (s Store) workspaceUploadQuota(ctx context.Context, token string, scope identity.Scope, details bool) (workspaceUploadQuotaState, error) {
	var state workspaceUploadQuotaState
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		var err error
		state, err = readWorkspaceUploadQuota(ctx, tx, scope, details)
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
		state, err = readWorkspaceUploadQuota(ctx, tx, scope, false)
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
