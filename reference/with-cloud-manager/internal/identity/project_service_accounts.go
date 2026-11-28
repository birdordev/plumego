package identity

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
)

const ProjectServiceAccountsMigration = "0185_project_service_accounts"

var ErrProjectServiceConflict = errors.New("service account or credential conflicts with current state")
var ErrProjectCredentialMissing = errors.New("project service credential not found")

type ProjectServiceAccountInput struct {
	Principal string `json:"principal"`
	Role      Role   `json:"role"`
}

func MigrateProjectServiceAccounts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, ProjectServiceAccountsMigration)
}

func (s ProjectMembers) ListServiceAccounts(ctx context.Context, token string, scope Scope, after string, limit int) (ProjectMemberPage, error) {
	return s.list(ctx, token, scope, after, limit, ` AND EXISTS (
		SELECT 1 FROM cmp_project_service_accounts AS a WHERE
		(a.tenant_id,a.project_id,a.principal_id)=(m.tenant_id,m.project_id,m.principal_id))`)
}

func (s ProjectMembers) CreateServiceAccount(ctx context.Context, token string, scope Scope, input ProjectServiceAccountInput) (ProjectMember, error) {
	if !accountIdentifier.MatchString(input.Principal) || !input.Role.allows(View) {
		return ProjectMember{}, ErrProjectMemberInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := lockProjectMemberAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		var principal string
		err = tx.QueryRowContext(ctx, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
			VALUES ($1,$2,'service','cloud-manager/project-service-account',$2)
			ON CONFLICT DO NOTHING RETURNING principal_id`, actor.Tenant, input.Principal).Scan(&principal)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrProjectServiceConflict
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
			VALUES ($1,$2,$3,$4)`, actor.Tenant, actor.Project, principal, input.Role); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_service_accounts(tenant_id,project_id,principal_id)
			VALUES ($1,$2,$3)`, actor.Tenant, actor.Project, principal); err != nil {
			return err
		}
		return recordProjectAccess(ctx, tx, actor, principal, "create-project-service-account", "project-member", string(input.Role), 1)
	})
	if err != nil {
		return ProjectMember{}, err
	}
	return ProjectMember{Principal: input.Principal, Kind: "service", PrincipalActive: true, Role: input.Role, Active: true, Revision: 1}, nil
}

func serviceAccountActive(ctx context.Context, tx *sql.Tx, scope Scope, principal string) (bool, error) {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT m.active AND p.active AND p.kind='service'
		FROM cmp_project_service_accounts AS a
		JOIN cmp_memberships AS m USING (tenant_id,project_id,principal_id)
		JOIN cmp_principals AS p USING (tenant_id,principal_id)
		WHERE (a.tenant_id,a.project_id,a.principal_id)=($1,$2,$3)`,
		scope.Tenant, scope.Project, principal).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrProjectMemberMissing
	}
	return active, err
}

const projectAdminUsable = `m.role='admin' AND m.active AND p.active
	AND (p.kind='human' OR EXISTS (
		SELECT 1 FROM cmp_service_tokens AS t
		WHERE (t.tenant_id,t.principal_id)=(m.tenant_id,m.principal_id)
			AND t.revoked_at IS NULL AND t.expires_at>statement_timestamp()
			AND (NOT EXISTS (
				SELECT 1 FROM cmp_project_service_accounts AS a
				WHERE (a.tenant_id,a.project_id,a.principal_id)=(m.tenant_id,m.project_id,m.principal_id)
			) OR EXISTS (
				SELECT 1 FROM cmp_project_service_credentials AS c
				WHERE (c.tenant_id,c.project_id,c.principal_id,c.token_hash)=(m.tenant_id,m.project_id,m.principal_id,t.token_hash)
			))
	))`

func requireProjectAdmin(ctx context.Context, tx *sql.Tx, scope Scope, excluding string) error {
	var retained bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1"+activeMembership+`
		WHERE (m.tenant_id,m.project_id)=($1,$2) AND ($3='' OR m.principal_id<>$3) AND `+
		projectAdminUsable+")", scope.Tenant, scope.Project, excluding).Scan(&retained)
	if err == nil && !retained {
		return ErrLastProjectAdmin
	}
	return err
}

func recordProjectAccess(ctx context.Context, tx *sql.Tx, actor Scope, subject, action, kind, outcome string, revision int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'project_access',$3,$4,$5,'',$6,$7,$8,clock_timestamp())`,
		actor.Tenant, actor.Project, action, subject, kind, actor.Principal, outcome, revision)
	return err
}
