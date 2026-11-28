package identity

import (
	"context"
	"database/sql"
	"errors"
	"math"

	dbutil "github.com/birdordev/plumego/store/db"
)

type ProjectOrganization struct {
	ID           string `json:"id"`
	Organization string `json:"organization,omitempty"`
	Revision     int64  `json:"organization_revision,string"`
}

type ProjectOrganizationInput struct {
	Organization *string `json:"organization"`
}

const projectOrganizationColumns = `p.project_id,COALESCE(o.organization_id,''),COALESCE(o.revision,0)`
const projectOrganizationJoin = ` LEFT JOIN cmp_project_organizations AS o USING (tenant_id,project_id) `

func readProjectOrganization(ctx context.Context, tx *sql.Tx, tenant, project string) (ProjectOrganization, error) {
	var assignment ProjectOrganization
	err := tx.QueryRowContext(ctx, "SELECT "+projectOrganizationColumns+" FROM cmp_projects AS p "+projectOrganizationJoin+
		" WHERE (p.tenant_id,p.project_id)=($1,$2)", tenant, project).
		Scan(&assignment.ID, &assignment.Organization, &assignment.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrTenantOrganizationMissing
	}
	return assignment, err
}

func (s TenantProjects) ProjectOrganization(ctx context.Context, token, tenant, project string) (ProjectOrganization, error) {
	var assignment ProjectOrganization
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if _, err := tenantAdministrator(ctx, tx, token, tenant); err != nil {
			return err
		}
		var err error
		assignment, err = readProjectOrganization(ctx, tx, tenant, project)
		return err
	})
	return assignment, err
}

func (s TenantProjects) SetProjectOrganization(ctx context.Context, token, tenant, project string, expected int64, input ProjectOrganizationInput) (ProjectOrganization, error) {
	if !accountIdentifier.MatchString(project) || input.Organization == nil ||
		!validOptionalOrganizationID(*input.Organization) || expected < 0 {
		return ProjectOrganization{}, ErrTenantOrganizationInvalid
	}
	var assignment ProjectOrganization
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := lockTenantAdministration(ctx, tx, token, tenant)
		if err != nil {
			return err
		}
		assignment, err = readProjectOrganization(ctx, tx, tenant, project)
		if err != nil {
			return err
		}
		if assignment.Revision != expected {
			return ErrTenantOrganizationStale
		}
		organization := *input.Organization
		if assignment.Organization == organization {
			return nil
		}
		if expected == math.MaxInt64 {
			return ErrTenantOrganizationConflict
		}
		if err := requireActiveOrganization(ctx, tx, tenant, organization); err != nil {
			return err
		}
		assignment.Organization = organization
		actor.Project = project
		return writeProjectOrganization(ctx, tx, actor, &assignment)
	})
	if err != nil {
		return ProjectOrganization{}, err
	}
	return assignment, nil
}

func requireActiveOrganization(ctx context.Context, tx *sql.Tx, tenant, organization string) error {
	if organization == "" {
		return nil
	}
	unit, err := readTenantOrganization(ctx, tx, tenant, organization)
	if err == nil && !unit.Active {
		return ErrTenantOrganizationConflict
	}
	return err
}

func writeProjectOrganization(ctx context.Context, tx *sql.Tx, actor Scope, assignment *ProjectOrganization) error {
	if err := tx.QueryRowContext(ctx, `INSERT INTO cmp_project_organizations (tenant_id,project_id,organization_id)
		VALUES ($1,$2,NULLIF($3,'')) ON CONFLICT (tenant_id,project_id) DO UPDATE SET
		organization_id=EXCLUDED.organization_id,revision=cmp_project_organizations.revision+1 RETURNING revision`,
		actor.Tenant, actor.Project, assignment.Organization).Scan(&assignment.Revision); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_tenant_administration_events
		(tenant_id,action,subject_id,principal_id,actor_id,revision,organization_id)
		VALUES ($1,'assign-project-organization',$2,$3,$3,$4,NULLIF($5,''))`,
		actor.Tenant, actor.Project, actor.Principal, assignment.Revision, assignment.Organization); err != nil {
		return err
	}
	return recordProjectAccess(ctx, tx, actor, actor.Project, "assign-project-organization", "project", assignment.Organization, assignment.Revision)
}
