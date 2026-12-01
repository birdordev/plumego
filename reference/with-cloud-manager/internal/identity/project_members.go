package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
)

const ProjectMemberAdminMigration = "0184_project_member_admin"

var (
	ErrProjectMemberMissing = errors.New("project member does not exist")
	ErrProjectMemberInvalid = errors.New("invalid project member configuration")
	ErrProjectMemberStale   = errors.New("project member revision changed")
	ErrPrincipalInactive    = errors.New("principal is inactive")
	ErrLastProjectAdmin     = errors.New("project must retain an active administrator")
)

type ProjectMember struct {
	Principal       string `json:"principal"`
	Kind            string `json:"kind"`
	PrincipalActive bool   `json:"principal_active"`
	Role            Role   `json:"role"`
	Active          bool   `json:"active"`
	Revision        int64  `json:"revision,string"`
}

type ProjectMemberPage struct {
	Items []ProjectMember `json:"items"`
	Next  string          `json:"next,omitempty"`
}

type ProjectMemberInput struct {
	Role   Role  `json:"role"`
	Active *bool `json:"active"`
}

type ProjectMembers struct{ db *sql.DB }

func NewProjectMembers(db *sql.DB) ProjectMembers { return ProjectMembers{db: db} }

func MigrateProjectMemberAdmin(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, ProjectMemberAdminMigration)
}

func projectMemberAdmin(ctx context.Context, tx *sql.Tx, token string, scope Scope) (Scope, error) {
	return projectActor(ctx, tx, token, scope, Manage)
}

func projectActor(ctx context.Context, tx *sql.Tx, token string, scope Scope, permission Permission) (Scope, error) {
	store := NewStore(tx)
	actor, err := store.AuthenticateRequest(ctx, token)
	if err != nil {
		return Scope{}, err
	}
	if actor.Tenant != scope.Tenant {
		return Scope{}, ErrForbidden
	}
	actor.Project = scope.Project
	_, err = store.AuthorizeProject(ctx, actor, permission)
	return actor, err
}

// LockProjectAdmin pins the tenant and project authorization inside the project-management transaction.
func LockProjectAdmin(ctx context.Context, tx *sql.Tx, token string, scope Scope) (Scope, error) {
	return LockProjectPermission(ctx, tx, token, scope, Manage)
}

func LockProjectPermission(ctx context.Context, tx *sql.Tx, token string, scope Scope, permission Permission) (Scope, error) {
	if _, err := projectActor(ctx, tx, token, scope, permission); err != nil {
		return Scope{}, err
	}
	// Tenant-level identity operations and project authorization are mutually exclusive; authorizations for distinct projects may run in parallel.
	var locked int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM cmp_tenants WHERE tenant_id=$1 FOR SHARE`, scope.Tenant).Scan(&locked); err != nil {
		return Scope{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM cmp_projects
		WHERE (tenant_id,project_id)=($1,$2) FOR NO KEY UPDATE`, scope.Tenant, scope.Project).Scan(&locked); err != nil {
		return Scope{}, err
	}
	return projectActor(ctx, tx, token, scope, permission)
}

const projectMemberFields = "m.principal_id,p.kind,p.active,m.role,m.active,m.revision"

func scanProjectMember(row interface{ Scan(...any) error }) (ProjectMember, error) {
	var member ProjectMember
	err := row.Scan(&member.Principal, &member.Kind, &member.PrincipalActive, &member.Role, &member.Active, &member.Revision)
	return member, err
}

func (s ProjectMembers) List(ctx context.Context, token string, scope Scope, after string, limit int) (ProjectMemberPage, error) {
	return s.list(ctx, token, scope, after, limit, "")
}

func (s ProjectMembers) list(ctx context.Context, token string, scope Scope, after string, limit int, selection string) (ProjectMemberPage, error) {
	if limit < 1 || limit > 100 {
		return ProjectMemberPage{}, ErrProjectMemberInvalid
	}
	page := ProjectMemberPage{Items: make([]ProjectMember, 0, limit)}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if _, err := projectMemberAdmin(ctx, tx, token, scope); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+projectMemberFields+activeMembership+`
			WHERE (m.tenant_id,m.project_id)=($1,$2) AND m.principal_id>$3`+selection+
			" ORDER BY m.principal_id LIMIT $4", scope.Tenant, scope.Project, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			if len(page.Items) == limit {
				page.Next = page.Items[limit-1].Principal
				break
			}
			member, err := scanProjectMember(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, member)
		}
		return rows.Err()
	})
	return page, err
}

func (s ProjectMembers) Get(ctx context.Context, token string, scope Scope, principal string) (ProjectMember, error) {
	var member ProjectMember
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if _, err := projectMemberAdmin(ctx, tx, token, scope); err != nil {
			return err
		}
		var err error
		member, err = scanProjectMember(tx.QueryRowContext(ctx, "SELECT "+projectMemberFields+activeMembership+
			" WHERE (m.tenant_id,m.project_id,m.principal_id)=($1,$2,$3)", scope.Tenant, scope.Project, principal))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrProjectMemberMissing
		}
		return err
	})
	return member, err
}

func (s ProjectMembers) Set(ctx context.Context, token string, scope Scope, principal string, expected int64, input ProjectMemberInput) (ProjectMember, error) {
	if input.Active == nil || !input.Role.allows(View) {
		return ProjectMember{}, ErrProjectMemberInvalid
	}
	var member ProjectMember
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		actor, err := LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		member, err = replaceProjectMember(ctx, tx, actor, principal, expected, input)
		return err
	})
	if err != nil {
		return ProjectMember{}, err
	}
	return member, nil
}

func replaceProjectMember(ctx context.Context, tx *sql.Tx, actor Scope, principal string, expected int64, input ProjectMemberInput) (ProjectMember, error) {
	member := ProjectMember{Principal: principal}
	err := tx.QueryRowContext(ctx, `SELECT kind,active FROM cmp_principals
		WHERE (tenant_id,principal_id)=($1,$2) FOR SHARE`, actor.Tenant, principal).Scan(&member.Kind, &member.PrincipalActive)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectMember{}, ErrProjectMemberMissing
	}
	if err != nil {
		return ProjectMember{}, err
	}
	var boundProject sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT project_id FROM cmp_project_service_accounts
		WHERE (tenant_id,principal_id)=($1,$2))`, actor.Tenant, principal).Scan(&boundProject); err != nil {
		return ProjectMember{}, err
	}
	if boundProject.Valid && boundProject.String != actor.Project {
		return ProjectMember{}, ErrProjectMemberMissing
	}
	err = tx.QueryRowContext(ctx, `SELECT role,active,revision FROM cmp_memberships
		WHERE (tenant_id,project_id,principal_id)=($1,$2,$3) FOR UPDATE`, actor.Tenant, actor.Project, principal).
		Scan(&member.Role, &member.Active, &member.Revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ProjectMember{}, err
	}
	if member.Revision != expected {
		return ProjectMember{}, ErrProjectMemberStale
	}
	if *input.Active && !member.PrincipalActive {
		return ProjectMember{}, ErrPrincipalInactive
	}
	if member.Revision == 0 && !*input.Active {
		return ProjectMember{}, ErrProjectMemberMissing
	}
	if member.Role == input.Role && member.Active == *input.Active {
		return member, nil
	}
	if member.Revision == math.MaxInt64 {
		return ProjectMember{}, ErrProjectMemberStale
	}
	if member.Role == "admin" && member.Active && member.PrincipalActive && (input.Role != "admin" || !*input.Active) {
		if err := requireProjectAdmin(ctx, tx, actor, principal); err != nil {
			return ProjectMember{}, err
		}
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role,active)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT (tenant_id,project_id,principal_id) DO UPDATE
		SET role=EXCLUDED.role,active=EXCLUDED.active WHERE cmp_memberships.revision=$6
		RETURNING role,active,revision`, actor.Tenant, actor.Project, principal, input.Role, *input.Active, expected).
		Scan(&member.Role, &member.Active, &member.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectMember{}, ErrProjectMemberStale
	}
	if err != nil {
		return ProjectMember{}, err
	}
	outcome := fmt.Sprintf("role=%s active=%t", member.Role, member.Active)
	return member, recordProjectAccess(ctx, tx, actor, principal, "set-project-member", "project-member", outcome, member.Revision)
}
