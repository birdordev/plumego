package identity

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
)

type TenantProjects struct{ db *sql.DB }

func NewTenantProjects(db *sql.DB) TenantProjects { return TenantProjects{db: db} }

type TenantProject struct {
	ProjectOrganization
	Role Role `json:"role,omitempty"`
}

type TenantProjectPage struct {
	Items []TenantProject `json:"items"`
	Next  string          `json:"next,omitempty"`
}

type TenantProjectInput struct {
	ID           string `json:"id"`
	InitialAdmin string `json:"initial_admin"`
	Organization string `json:"organization,omitempty"`
}

type TenantProjectReceipt struct {
	TenantProjectInput
	Created bool `json:"created"`
}

func (s TenantProjects) List(ctx context.Context, token, tenant, after string, limit int) (TenantProjectPage, error) {
	if limit < 1 || limit > 100 {
		return TenantProjectPage{}, ErrProjectMemberInvalid
	}
	page := TenantProjectPage{Items: make([]TenantProject, 0, limit)}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) (retErr error) {
		actor, err := tenantAdministrator(ctx, tx, token, tenant)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+projectOrganizationColumns+`,COALESCE(m.role,'') FROM cmp_projects AS p`+projectOrganizationJoin+`
			LEFT JOIN cmp_memberships AS m ON (m.tenant_id,m.project_id,m.principal_id)=(p.tenant_id,p.project_id,$2) AND m.active
			WHERE p.tenant_id=$1 AND p.project_id>$3 ORDER BY p.project_id LIMIT $4`,
			tenant, actor.Principal, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == limit {
				page.Next = page.Items[limit-1].ID
				break
			}
			var project TenantProject
			if err := rows.Scan(&project.ID, &project.Organization, &project.Revision, &project.Role); err != nil {
				return err
			}
			page.Items = append(page.Items, project)
		}
		return rows.Err()
	})
	return page, err
}

func (s TenantProjects) Create(ctx context.Context, token, tenant string, input TenantProjectInput) (TenantProjectReceipt, error) {
	if !accountIdentifier.MatchString(input.ID) || !accountIdentifier.MatchString(input.InitialAdmin) || !validOptionalOrganizationID(input.Organization) {
		return TenantProjectReceipt{}, ErrProjectMemberInvalid
	}
	receipt := TenantProjectReceipt{TenantProjectInput: input}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := lockTenantAdministration(ctx, tx, token, tenant)
		if err != nil {
			return err
		}
		var project string
		err = tx.QueryRowContext(ctx, `INSERT INTO cmp_projects (tenant_id,project_id) VALUES ($1,$2)
			ON CONFLICT DO NOTHING RETURNING project_id`, tenant, input.ID).Scan(&project)
		if errors.Is(err, sql.ErrNoRows) {
			return matchTenantProjectReceipt(ctx, tx, tenant, input)
		}
		if err != nil {
			return err
		}
		var admin string
		err = tx.QueryRowContext(ctx, `SELECT principal_id FROM cmp_principals
			WHERE (tenant_id,principal_id)=($1,$2) AND kind='human' AND active FOR SHARE`, tenant, input.InitialAdmin).Scan(&admin)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrProjectMemberMissing
		}
		if err != nil {
			return err
		}
		if err := requireActiveOrganization(ctx, tx, tenant, input.Organization); err != nil {
			return err
		}
		actor.Project = project
		receipt.Created = true
		return recordTenantProject(ctx, tx, actor, admin, input.Organization)
	})
	if err != nil {
		return TenantProjectReceipt{}, err
	}
	return receipt, nil
}

func matchTenantProjectReceipt(ctx context.Context, tx *sql.Tx, tenant string, input TenantProjectInput) error {
	var matches bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_tenant_administration_events
		WHERE (tenant_id,action,subject_id,principal_id,revision)=($1,'create-project',$2,$3,1)
		AND COALESCE(organization_id,'')=$4)`, tenant, input.ID, input.InitialAdmin, input.Organization).Scan(&matches)
	if err == nil && !matches {
		return ErrTenantProjectConflict
	}
	return err
}

func recordTenantProject(ctx context.Context, tx *sql.Tx, actor Scope, admin, organization string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ($1,$2,$3,'admin')`, actor.Tenant, actor.Project, admin); err != nil {
		return err
	}
	if organization != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_organizations (tenant_id,project_id,organization_id) VALUES ($1,$2,$3)`,
			actor.Tenant, actor.Project, organization); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_tenant_administration_events
		(tenant_id,action,subject_id,principal_id,actor_id,revision,organization_id)
		VALUES ($1,'create-project',$2,$3,$4,1,NULLIF($5,''))`,
		actor.Tenant, actor.Project, admin, actor.Principal, organization); err != nil {
		return err
	}
	return recordProjectAccess(ctx, tx, actor, actor.Project, "create-tenant-project", "project", admin, 1)
}

type TenantAdministrationEvent struct {
	ID                 int64     `json:"id,string"`
	Action             string    `json:"action"`
	SubjectID          string    `json:"subject_id"`
	Principal          string    `json:"principal"`
	Actor              string    `json:"actor,omitempty"`
	Revision           int64     `json:"revision,string"`
	Active             *bool     `json:"active,omitempty"`
	Organization       string    `json:"organization,omitempty"`
	OrganizationParent string    `json:"organization_parent,omitempty"`
	OrganizationName   string    `json:"organization_name,omitempty"`
	OccurredAt         time.Time `json:"occurred_at"`
}

type TenantAdministrationPage struct {
	Items     []TenantAdministrationEvent `json:"items"`
	NextAfter int64                       `json:"next_after,string,omitempty"`
}

func (s TenantProjects) Audit(ctx context.Context, token, tenant string, after int64, limit int) (TenantAdministrationPage, error) {
	if after < 0 || limit < 1 || limit > 100 {
		return TenantAdministrationPage{}, ErrProjectMemberInvalid
	}
	page := TenantAdministrationPage{Items: make([]TenantAdministrationEvent, 0, limit)}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) (retErr error) {
		if _, err := tenantAdministrator(ctx, tx, token, tenant); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT event_id,action,subject_id,principal_id,COALESCE(actor_id,''),revision,active,occurred_at,
			COALESCE(organization_id,''),COALESCE(organization_parent,''),COALESCE(organization_name,'')
			FROM cmp_tenant_administration_events WHERE tenant_id=$1 AND event_id>$2 ORDER BY event_id LIMIT $3`, tenant, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Items) == limit {
				page.NextAfter = page.Items[limit-1].ID
				break
			}
			var event TenantAdministrationEvent
			if err := rows.Scan(&event.ID, &event.Action, &event.SubjectID, &event.Principal, &event.Actor,
				&event.Revision, &event.Active, &event.OccurredAt, &event.Organization, &event.OrganizationParent, &event.OrganizationName); err != nil {
				return err
			}
			page.Items = append(page.Items, event)
		}
		return rows.Err()
	})
	return page, err
}
