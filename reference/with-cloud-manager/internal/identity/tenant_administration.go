package identity

import (
	"context"
	"database/sql"
	"errors"
	"math"

	dbutil "github.com/birdordev/plumego/store/db"
)

const TenantProjectAdministrationMigration = "0189_tenant_project_administration"

var ErrTenantAdminMissing = errors.New("tenant administrator does not exist or is ineligible")
var ErrTenantAdminStale = errors.New("tenant administrator revision changed")
var ErrTenantProjectConflict = errors.New("project ID already belongs to a different creation request")

type TenantAdminGrant struct {
	Tenant    string `json:"tenant"`
	Principal string `json:"principal"`
	Active    bool   `json:"active"`
	Revision  int64  `json:"revision,string"`
}

const tenantAdminGrantQuery = `SELECT active,revision FROM cmp_tenant_administrators
	WHERE (tenant_id,principal_id)=($1,$2)`

func scanTenantAdminGrant(row *sql.Row, tenant, principal string) (TenantAdminGrant, error) {
	grant := TenantAdminGrant{Tenant: tenant, Principal: principal}
	err := row.Scan(&grant.Active, &grant.Revision)
	return grant, err
}

func (s IdentityInstaller) TenantAdmin(ctx context.Context, tenant, principal string) (TenantAdminGrant, error) {
	if !accountIdentifier.MatchString(tenant) || !accountIdentifier.MatchString(principal) {
		return TenantAdminGrant{}, ErrIdentityInstallInvalid
	}
	grant, err := scanTenantAdminGrant(s.db.QueryRowContext(ctx, tenantAdminGrantQuery, tenant, principal), tenant, principal)
	if errors.Is(err, sql.ErrNoRows) {
		return TenantAdminGrant{}, ErrTenantAdminMissing
	}
	return grant, err
}

func (s IdentityInstaller) SetTenantAdmin(ctx context.Context, tenant, principal string, expected int64, active bool) (TenantAdminGrant, error) {
	if !accountIdentifier.MatchString(tenant) || !accountIdentifier.MatchString(principal) || expected < 0 {
		return TenantAdminGrant{}, ErrIdentityInstallInvalid
	}
	var grant TenantAdminGrant
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		if err := lockInstallTenant(ctx, tx, tenant); err != nil {
			return err
		}
		var eligible bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_principals AS p
			WHERE (p.tenant_id,p.principal_id)=($1,$2) AND ($3=false OR p.active)
			AND NOT EXISTS (SELECT 1 FROM cmp_project_service_accounts AS a
				WHERE (a.tenant_id,a.principal_id)=(p.tenant_id,p.principal_id)))`, tenant, principal, active).Scan(&eligible); err != nil {
			return err
		}
		if !eligible {
			return ErrTenantAdminMissing
		}
		var err error
		grant, err = scanTenantAdminGrant(tx.QueryRowContext(ctx, tenantAdminGrantQuery, tenant, principal), tenant, principal)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if grant.Revision != expected {
			return ErrTenantAdminStale
		}
		if !active && grant.Revision == 0 {
			return ErrTenantAdminMissing
		}
		if grant.Active == active {
			return nil
		}
		if grant.Revision == math.MaxInt64 {
			return ErrIdentityInstallConflict
		}
		grant, err = scanTenantAdminGrant(tx.QueryRowContext(ctx, `INSERT INTO cmp_tenant_administrators(tenant_id,principal_id,active)
			VALUES ($1,$2,$3) ON CONFLICT (tenant_id,principal_id) DO UPDATE
			SET active=EXCLUDED.active,revision=cmp_tenant_administrators.revision+1
			RETURNING active,revision`, tenant, principal, active), tenant, principal)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_tenant_administration_events
			(tenant_id,action,subject_id,principal_id,revision,active) VALUES ($1,'set-tenant-administrator',$2,$2,$3,$4)`,
			tenant, principal, grant.Revision, grant.Active)
		return err
	})
	if err != nil {
		return TenantAdminGrant{}, err
	}
	return grant, nil
}

func tenantAdministrator(ctx context.Context, tx *sql.Tx, token, tenant string) (Scope, error) {
	actor, err := NewStore(tx).AuthenticateRequest(ctx, token)
	if err != nil {
		return Scope{}, err
	}
	if actor.Tenant != tenant {
		return Scope{}, ErrForbidden
	}
	var allowed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM cmp_tenant_administrators AS d WHERE (d.tenant_id,d.principal_id)=($1,$2) AND d.active
			AND NOT EXISTS (SELECT 1 FROM cmp_project_service_accounts AS a
				WHERE (a.tenant_id,a.principal_id)=(d.tenant_id,d.principal_id)))`, actor.Tenant, actor.Principal).Scan(&allowed)
	if err == nil && !allowed {
		return Scope{}, ErrForbidden
	}
	return actor, err
}

func lockTenantAdministration(ctx context.Context, tx *sql.Tx, token, tenant string) (Scope, error) {
	if _, err := tenantAdministrator(ctx, tx, token, tenant); err != nil {
		return Scope{}, err
	}
	if err := lockInstallTenant(ctx, tx, tenant); err != nil {
		return Scope{}, err
	}
	return tenantAdministrator(ctx, tx, token, tenant)
}
