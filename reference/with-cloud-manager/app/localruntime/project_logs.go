package localruntime

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const ProjectDiagnosticsMigration = "0458_local_project_diagnostics"

const (
	projectLogLimit           = 100
	projectLogKey             = ` (l.tenant_id,l.project_id,l.connector_id)=($1,$2,$3)`
	projectLogColumns         = `l.id,l.name,l.version,l.revision,l.status,l.expires_at,l.result`
	projectLogRequesterActive = `EXISTS (SELECT FROM cmp_memberships m JOIN cmp_principals p USING (tenant_id,principal_id)
		WHERE (m.tenant_id,m.project_id,m.principal_id,m.revision)=(l.tenant_id,l.project_id,l.requester,l.membership_revision)
		AND m.active AND p.active AND m.role='admin')`
)

type ProjectLog struct {
	ID        string                    `json:"id"`
	Name      string                    `json:"name"`
	Version   string                    `json:"version"`
	Revision  string                    `json:"revision"`
	Status    string                    `json:"status"`
	ExpiresAt time.Time                 `json:"expires_at"`
	Result    []provider.DiagnosticLine `json:"result,omitempty"`
}

type projectLogClaim struct {
	Work  *ProjectLog `json:"work,omitempty"`
	Lease string      `json:"lease,omitempty"`
}

type projectLogReceipt struct {
	Lease  string                    `json:"lease"`
	Status string                    `json:"status"`
	Lines  []provider.DiagnosticLine `json:"lines,omitempty"`
}

func (r projectLogReceipt) valid(now time.Time) bool {
	if !validLabel.MatchString(r.Lease) || len(r.Lines) > projectLogLimit ||
		r.Status != "ready" && (r.Status != "unavailable" || len(r.Lines) != 0) {
		return false
	}
	for _, line := range r.Lines {
		if !line.Valid() || line.Time.Before(now.Add(-16*time.Minute)) || line.Time.After(now.Add(30*time.Second)) {
			return false
		}
	}
	return true
}

func scanProjectLog(row *sql.Row) (ProjectLog, error) {
	var record ProjectLog
	var raw []byte
	err := row.Scan(&record.ID, &record.Name, &record.Version, &record.Revision, &record.Status, &record.ExpiresAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return record, ErrMissing
	}
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &record.Result)
	}
	return record, err
}

func currentProjectLog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, name string) (ProjectLog, error) {
	var raw []byte
	var fresh bool
	err := tx.QueryRowContext(ctx, `SELECT resources,COALESCE(observed_at>statement_timestamp()-interval '90 seconds',false)
		FROM cmp_local_connectors`+scopeCondition+` AND connector_id=$3 AND revoked_at IS NULL FOR SHARE`,
		scope.Tenant, scope.Project, connector).Scan(&raw, &fresh)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectLog{}, ErrMissing
	}
	if err != nil {
		return ProjectLog{}, err
	}
	if !fresh {
		return ProjectLog{}, ErrConflict
	}
	var resources []Resource
	if err := json.Unmarshal(raw, &resources); err != nil {
		return ProjectLog{}, err
	}
	for _, resource := range resources {
		if resource.Kind != nativeProjectKind || resource.Name != name {
			continue
		}
		if resource.Project == nil || resource.Project.LogRevision == "" || resource.Project.CurrentVersion == "" {
			return ProjectLog{}, ErrConflict
		}
		return ProjectLog{Name: name, Version: resource.Project.CurrentVersion, Revision: resource.Project.LogRevision}, nil
	}
	return ProjectLog{}, ErrMissing
}

func (s Store) requestProjectLog(ctx context.Context, token string, scope identity.Scope, connector, name string) (ProjectLog, error) {
	var result ProjectLog
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage)
		if err != nil {
			return err
		}
		var id string
		err = tx.QueryRowContext(ctx, `SELECT connector_id FROM cmp_local_connectors`+scopeCondition+
			` AND connector_id=$3 AND revoked_at IS NULL FOR UPDATE`, scope.Tenant, scope.Project, connector).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		current, err := currentProjectLog(ctx, tx, scope, connector, name)
		if err != nil {
			return err
		}
		var count int
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_local_project_logs l WHERE`+projectLogKey+
			` AND expires_at>statement_timestamp()`, scope.Tenant, scope.Project, connector).Scan(&count)
		if err != nil {
			return err
		}
		if count >= 16 {
			return ErrConflict
		}
		result, err = scanProjectLog(tx.QueryRowContext(ctx, `INSERT INTO cmp_local_project_logs AS l
			(tenant_id,project_id,connector_id,id,name,version,revision,requester,membership_revision,status,expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'pending',statement_timestamp()+interval '5 minutes') RETURNING `+projectLogColumns,
			scope.Tenant, scope.Project, connector, rand.Text(), current.Name, current.Version, current.Revision, actor.Principal, member.Revision))
		if err != nil {
			return err
		}
		return auditProjectLog(ctx, tx, actor, connector, result, "project_log_requested")
	})
	return result, err
}

func (s Store) getProjectLog(ctx context.Context, token string, scope identity.Scope, connector, name, id string) (ProjectLog, error) {
	var result ProjectLog
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		var err error
		result, err = scanProjectLog(tx.QueryRowContext(ctx, `SELECT `+projectLogColumns+` FROM cmp_local_project_logs l WHERE`+projectLogKey+
			` AND id=$4 AND name=$5 AND requester=$6 AND expires_at>statement_timestamp() AND `+projectLogRequesterActive+
			` AND EXISTS (SELECT FROM cmp_local_connectors c WHERE (c.tenant_id,c.project_id,c.connector_id)=(l.tenant_id,l.project_id,l.connector_id) AND c.revoked_at IS NULL)`,
			scope.Tenant, scope.Project, connector, id, name, actor.Principal))
		return err
	})
	return result, err
}

func auditProjectLog(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector string, record ProjectLog, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at,local_connector_id)
		VALUES ($1,$2,'project_access',$3,$4,'native_project_log','',$5,'accepted',clock_timestamp(),$6)`,
		actor.Tenant, actor.Project, action, record.Name+"/"+record.ID, actor.Principal, connector)
	return err
}

func PruneProjectLogs(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_project_logs`+scopeCondition+
		` AND expires_at<=statement_timestamp()`, tenant, project)
	return err
}
