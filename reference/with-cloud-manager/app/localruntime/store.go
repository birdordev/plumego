package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const Migration = "0376_local_connectors"

func Migrate(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, Migration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, OperationsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, OperationLeasesMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ContainerMonitorMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ContainerDiagnosticsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ProjectDiagnosticsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PostgresCatalogMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PostgresAccessCatalogMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PostgresAccessDetailsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, MySQLCatalogMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, MySQLGrantCatalogMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, MySQLRoleCatalogMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, MySQLObjectGrantCatalogMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ContainerRuntimeMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, HostHistoryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, HostDetailHistoryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WebsiteTrafficMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspacesMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceEditsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceRecycleMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceUploadsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceCopyMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceMoveMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceArchiveMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceTarGzipMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceOperationHistoryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceWriteActionsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceWritePathsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceReadPathsMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceReadMembersMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceWriteMembersMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceTransferLimitMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceStreamUploadMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NativeProjectHistoryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PodmanPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DockerResourcePreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RetirementPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NativeLNMPPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, CertificatePreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, CertificateSelfSignedPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, CertificateACMEPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PVCRecoveryPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, PITRPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ClickHousePreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, CacheAOFPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, SiteRecoveryPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ComposeCatalogMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, FirewallPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ProjectReleasePreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NativeLNMPReclaimStatusMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NativeLNMPProvisionPreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NativeLNMPDatabasePreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, NativeLNMPPackagePreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ProjectRuntimePreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DiagnosticTimelineMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ContainerLifecyclePreflightMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RegistryPolicyMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, RecoveryLedgerMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ProjectDataRestoreLedgerMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, WorkspaceUploadQuotaMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, WorkspaceUploadQueueMigration)
}

func MigrateContainerAlerts(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, ContainerAlertsMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, ContainerdAlertsMigration)
}

type Store struct{ db *sql.DB }

func NewStore(db *sql.DB) Store { return Store{db: db} }

const fields = `connector_id,agent_id,sequence,last_seen_at,observed_at,
	CASE WHEN revoked_at IS NOT NULL THEN 'revoked'
	     WHEN last_seen_at IS NULL THEN 'pending'
	     WHEN last_seen_at < statement_timestamp() - interval '90 seconds' THEN 'offline'
	     ELSE 'online' END`

const scopeCondition = ` WHERE (tenant_id,project_id)=($1,$2)`

func scanConnector(row interface{ Scan(...any) error }, extra ...any) (Connector, error) {
	var value Connector
	fields := []any{&value.ID, &value.Agent, &value.Sequence, &value.LastSeenAt, &value.ObservedAt, &value.Status}
	if err := row.Scan(append(fields, extra...)...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Connector{}, ErrMissing
		}
		return Connector{}, err
	}
	return value, nil
}

func (s Store) Register(ctx context.Context, token string, scope identity.Scope, input Registration) (Connector, error) {
	if !validLabel.MatchString(input.ID) || !validLabel.MatchString(input.Agent) {
		return Connector{}, ErrInvalid
	}
	var result Connector
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		agent := scope
		agent.Principal = input.Agent
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, agent, identity.View)
		if err != nil {
			return err
		}
		if member.Role != "viewer" {
			return identity.ErrForbidden
		}
		result, err = scanConnector(tx.QueryRowContext(ctx, `INSERT INTO cmp_local_connectors
			(tenant_id,project_id,connector_id,agent_id)
			SELECT tenant_id,project_id,$3,principal_id FROM cmp_project_service_accounts
			WHERE (tenant_id,project_id,principal_id)=($1,$2,$4)
			ON CONFLICT DO NOTHING RETURNING `+fields, scope.Tenant, scope.Project, input.ID, input.Agent))
		if errors.Is(err, ErrMissing) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return recordChange(ctx, tx, actor, input.ID, "local_connector_registered")
	})
	return result, err
}

func (s Store) Revoke(ctx context.Context, token string, scope identity.Scope, id string) (Connector, error) {
	var result Connector
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		var revokedAt time.Time
		result, err = scanConnector(tx.QueryRowContext(ctx, `UPDATE cmp_local_connectors SET revoked_at=clock_timestamp()`+
			scopeCondition+` AND connector_id=$3 AND revoked_at IS NULL RETURNING `+fields+`,revoked_at`, scope.Tenant, scope.Project, id), &revokedAt)
		if errors.Is(err, ErrMissing) {
			result, err = readConnector(ctx, tx, scope, id)
			return err
		}
		if err != nil {
			return err
		}
		if offline, ok := connectorOfflineDiagnostic(id, result.LastSeenAt, revokedAt); ok {
			if err := appendDiagnosticObservations(ctx, tx, scope, id, []observedDiagnostic{offline}); err != nil {
				return err
			}
		}
		return recordChange(ctx, tx, actor, id, "local_connector_revoked")
	})
	return result, err
}

func recordChange(ctx context.Context, tx *sql.Tx, actor identity.Scope, id, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
		VALUES ($1,$2,'project_access',$3,$4,'local_connector','',$5,'accepted',clock_timestamp())`,
		actor.Tenant, actor.Project, action, id, actor.Principal)
	return err
}

func readConnector(ctx context.Context, tx *sql.Tx, scope identity.Scope, id string) (Connector, error) {
	return scanConnector(tx.QueryRowContext(ctx, `SELECT `+fields+` FROM cmp_local_connectors`+scopeCondition+
		` AND connector_id=$3`, scope.Tenant, scope.Project, id))
}

func (s Store) read(ctx context.Context, token string, scope identity.Scope, run func(*sql.Tx, identity.Scope) error) error {
	return dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		auth := identity.NewStore(tx)
		actor, err := auth.AuthenticateRequest(ctx, token)
		if err != nil {
			return err
		}
		if actor.Tenant != scope.Tenant {
			return identity.ErrForbidden
		}
		actor.Project = scope.Project
		if _, err := auth.AuthorizeProject(ctx, actor, identity.View); err != nil {
			return err
		}
		return run(tx, actor)
	})
}
