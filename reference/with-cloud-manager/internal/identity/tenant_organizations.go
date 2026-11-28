package identity

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
)

const TenantOrganizationsMigration = "0190_tenant_organizations"

var (
	ErrTenantOrganizationInvalid  = errors.New("invalid organization parameters")
	ErrTenantOrganizationMissing  = errors.New("organization or project not found")
	ErrTenantOrganizationStale    = errors.New("organization revision changed")
	ErrTenantOrganizationConflict = errors.New("organization hierarchy or assignment conflicts with current state")
)

func MigrateTenantOrganizations(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TenantOrganizationsMigration)
}

type TenantOrganization struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Parent   string `json:"parent,omitempty"`
	Active   bool   `json:"active"`
	Revision int64  `json:"revision,string"`
}

type TenantOrganizationInput struct {
	Name   string `json:"name"`
	Parent string `json:"parent"`
	Active *bool  `json:"active"`
}

type TenantOrganizationPage struct {
	Items []TenantOrganization `json:"items"`
	Next  string               `json:"next,omitempty"`
}

const tenantOrganizationColumns = `organization_id,name,COALESCE(parent_id,''),active,revision`

func scanTenantOrganization(row interface{ Scan(...any) error }, unit *TenantOrganization) error {
	return row.Scan(&unit.ID, &unit.Name, &unit.Parent, &unit.Active, &unit.Revision)
}

func (s TenantProjects) Organizations(ctx context.Context, token, tenant, after string, limit int) (TenantOrganizationPage, error) {
	if limit < 1 || limit > 100 {
		return TenantOrganizationPage{}, ErrTenantOrganizationInvalid
	}
	result := TenantOrganizationPage{Items: make([]TenantOrganization, 0, limit)}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) (retErr error) {
		if _, err := tenantAdministrator(ctx, tx, token, tenant); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+tenantOrganizationColumns+` FROM cmp_tenant_organizations
			WHERE tenant_id=$1 AND organization_id>$2 ORDER BY organization_id LIMIT $3`, tenant, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(result.Items) == limit {
				result.Next = result.Items[limit-1].ID
				break
			}
			var unit TenantOrganization
			if err := scanTenantOrganization(rows, &unit); err != nil {
				return err
			}
			result.Items = append(result.Items, unit)
		}
		return rows.Err()
	})
	return result, err
}

func readTenantOrganization(ctx context.Context, tx *sql.Tx, tenant, id string) (TenantOrganization, error) {
	var unit TenantOrganization
	err := scanTenantOrganization(tx.QueryRowContext(ctx, "SELECT "+tenantOrganizationColumns+` FROM cmp_tenant_organizations
		WHERE (tenant_id,organization_id)=($1,$2)`, tenant, id), &unit)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrTenantOrganizationMissing
	}
	return unit, err
}

func (s TenantProjects) Organization(ctx context.Context, token, tenant, id string) (TenantOrganization, error) {
	var unit TenantOrganization
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if _, err := tenantAdministrator(ctx, tx, token, tenant); err != nil {
			return err
		}
		var err error
		unit, err = readTenantOrganization(ctx, tx, tenant, id)
		return err
	})
	return unit, err
}

func (s TenantProjects) SetOrganization(ctx context.Context, token, tenant, id string, expected int64, input TenantOrganizationInput) (TenantOrganization, error) {
	name := strings.TrimSpace(input.Name)
	if !accountIdentifier.MatchString(id) || !validOptionalOrganizationID(input.Parent) || expected < 0 ||
		input.Active == nil || name == "" || utf8.RuneCountInString(name) > 128 || strings.ContainsFunc(name, unicode.IsControl) {
		return TenantOrganization{}, ErrTenantOrganizationInvalid
	}
	if id == input.Parent {
		return TenantOrganization{}, ErrTenantOrganizationConflict
	}
	unit := TenantOrganization{ID: id, Name: name, Parent: input.Parent, Active: *input.Active, Revision: expected}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := lockTenantAdministration(ctx, tx, token, tenant)
		if err != nil {
			return err
		}
		current, err := readTenantOrganization(ctx, tx, tenant, id)
		if err != nil && !errors.Is(err, ErrTenantOrganizationMissing) {
			return err
		}
		if current.Revision != expected {
			return ErrTenantOrganizationStale
		}
		if current == unit {
			return nil
		}
		if expected == math.MaxInt64 {
			return ErrTenantOrganizationConflict
		}
		if err := validateOrganizationRelation(ctx, tx, tenant, unit); err != nil {
			return err
		}
		return writeTenantOrganization(ctx, tx, actor, &unit)
	})
	if err != nil {
		return TenantOrganization{}, err
	}
	return unit, nil
}

func validOptionalOrganizationID(id string) bool {
	return id == "" || accountIdentifier.MatchString(id)
}

func validateOrganizationRelation(ctx context.Context, tx *sql.Tx, tenant string, unit TenantOrganization) error {
	if unit.Parent != "" {
		var active, cycle bool
		err := tx.QueryRowContext(ctx, `WITH RECURSIVE ancestors AS (
			SELECT organization_id,parent_id FROM cmp_tenant_organizations WHERE (tenant_id,organization_id)=($1,$2)
			UNION
			SELECT p.organization_id,p.parent_id FROM cmp_tenant_organizations p
			JOIN ancestors a ON (p.tenant_id,p.organization_id)=($1,a.parent_id)
		)
		SELECT p.active,EXISTS (SELECT 1 FROM ancestors WHERE organization_id=$3)
		FROM cmp_tenant_organizations p WHERE (p.tenant_id,p.organization_id)=($1,$2)`,
			tenant, unit.Parent, unit.ID).Scan(&active, &cycle)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTenantOrganizationMissing
		}
		if err != nil {
			return err
		}
		if cycle || (unit.Active && !active) {
			return ErrTenantOrganizationConflict
		}
	}
	if !unit.Active && unit.Revision > 0 {
		var inUse bool
		err := tx.QueryRowContext(ctx, `SELECT
			EXISTS (SELECT 1 FROM cmp_tenant_organizations WHERE (tenant_id,parent_id)=($1,$2) AND active)
			OR EXISTS (SELECT 1 FROM cmp_project_organizations WHERE (tenant_id,organization_id)=($1,$2))`,
			tenant, unit.ID).Scan(&inUse)
		if err != nil {
			return err
		}
		if inUse {
			return ErrTenantOrganizationConflict
		}
	}
	return nil
}

func writeTenantOrganization(ctx context.Context, tx *sql.Tx, actor Scope, unit *TenantOrganization) error {
	if err := tx.QueryRowContext(ctx, `INSERT INTO cmp_tenant_organizations (tenant_id,organization_id,name,parent_id,active)
		VALUES ($1,$2,$3,NULLIF($4,''),$5) ON CONFLICT (tenant_id,organization_id) DO UPDATE SET
		name=EXCLUDED.name,parent_id=EXCLUDED.parent_id,active=EXCLUDED.active,revision=cmp_tenant_organizations.revision+1
		RETURNING revision`, actor.Tenant, unit.ID, unit.Name, unit.Parent, unit.Active).Scan(&unit.Revision); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_tenant_administration_events
		(tenant_id,action,subject_id,principal_id,actor_id,revision,active,organization_id,organization_parent,organization_name)
		VALUES ($1,'set-organization',$2,$3,$3,$4,$5,$2,NULLIF($6,''),$7)`,
		actor.Tenant, unit.ID, actor.Principal, unit.Revision, unit.Active, unit.Parent, unit.Name)
	return err
}
