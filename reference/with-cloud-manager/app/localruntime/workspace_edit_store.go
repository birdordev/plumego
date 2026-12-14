package localruntime

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const workspaceSiteKeyCondition = `COALESCE((` + workspaceCatalogScopes + `->$4::text)->>'generation',w.sources->>$4::text)=$5
	AND w.observed_at>statement_timestamp()-interval '90 seconds'
	AND c.revoked_at IS NULL`

func (s Store) SubmitWorkspaceEdit(ctx context.Context, token string, scope identity.Scope, connector string, input WorkspaceEditInput) (Operation, error) {
	var result Operation
	if !input.valid() {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return result, err
	}
	operation := OperationInput{ID: input.ID, Plan: input.plan(digest(raw))}
	sealed, err := json.Marshal(workspaceEditPayload{Sealed: input.Sealed})
	if err != nil {
		return result, err
	}
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := lockWorkspaceWriter(ctx, tx, token, scope, connector, input.Workspace)
		if err != nil {
			return err
		}
		old, err := readOperation(ctx, tx, scope, connector, operation.ID)
		if err == nil {
			if old.Requester != actor.Principal || old.Plan != operation.Plan {
				return ErrConflict
			}
			result = old
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		siteKey, err := currentWorkspaceWriteKey(ctx, tx, scope, connector, operation.Plan)
		if err != nil {
			return err
		}
		public, err := base64.StdEncoding.DecodeString(siteKey)
		if err != nil || digest(public) != input.KeySHA256 {
			return ErrConflict
		}
		var live int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_local_workspace_edit_payloads p
			JOIN cmp_local_operations o USING (tenant_id,project_id,connector_id,operation_id)
			WHERE (p.tenant_id,p.project_id)=($1,$2) AND p.expires_at>statement_timestamp()
			AND o.status IN ('requested','approved','claimed')`, scope.Tenant, scope.Project).Scan(&live); err != nil {
			return err
		}
		if live >= 32 {
			return ErrConflict
		}
		var created bool
		result, created, err = insertLocalOperation(ctx, tx, actor, connector, operation)
		if err != nil || !created {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_local_workspace_edit_payloads
			(tenant_id,project_id,connector_id,operation_id,site_key,sealed,expires_at)
			VALUES ($1,$2,$3,$4,$5,$6::jsonb,statement_timestamp()+interval '1 hour')`,
			scope.Tenant, scope.Project, connector, operation.ID, siteKey, sealed)
		return err
	})
	return result, err
}

func currentWorkspaceWriteKey(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) (string, error) {
	var key string
	var raw, rawRead []byte
	err := tx.QueryRowContext(ctx, `SELECT `+workspaceCatalogWriteKey+`,w.write_paths->$4::text,(`+workspaceCatalogScopes+`->$4::text) FROM cmp_local_workspace_catalogs w
		JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE (w.tenant_id,w.project_id,w.connector_id)=($1,$2,$3) AND `+workspaceSiteKeyCondition+`
		AND (`+workspaceCatalogWriteKey+`) IS NOT NULL AND `+workspaceActionCondition+` FOR SHARE OF w`,
		scope.Tenant, scope.Project, connector, plan.Target, plan.Generation, plan.Action).Scan(&key, &raw, &rawRead)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrConflict
	}
	if err != nil {
		return "", err
	}
	if err := checkWorkspacePlanPaths(raw, rawRead, plan); err != nil {
		return "", err
	}
	return key, nil
}

func checkWorkspaceEditReady(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, op Operation) error {
	var raw, rawRead []byte
	err := tx.QueryRowContext(ctx, `SELECT w.write_paths->$4::text,(`+workspaceCatalogScopes+`->$4::text) FROM cmp_local_workspace_edit_payloads p
		JOIN cmp_local_workspace_catalogs w USING (tenant_id,project_id,connector_id)
		JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE (p.tenant_id,p.project_id,p.connector_id,p.operation_id)=($1,$2,$3,$7)
		AND p.expires_at>statement_timestamp() AND p.site_key=(`+workspaceCatalogWriteKey+`) AND `+workspaceSiteKeyCondition+`
		AND `+workspaceActionCondition+` FOR SHARE OF w`,
		scope.Tenant, scope.Project, connector, op.Plan.Target, op.Plan.Generation, op.Plan.Action, op.ID).Scan(&raw, &rawRead)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	return checkWorkspacePlanPaths(raw, rawRead, op.Plan)
}

func (s Store) workspaceEditArtifact(ctx context.Context, token string, scope identity.Scope, connector, id string, lease operationLeaseInput) (workspaceEditPayload, error) {
	var result workspaceEditPayload
	if len(lease.Lease) != 26 || !validSHA(lease.SHA256) {
		return result, ErrInvalid
	}
	err := s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		op, err := authorizeActiveOperation(ctx, tx, scope, connector, id, lease, false)
		if err != nil {
			return err
		}
		if op.Plan.Kind != workspaceEditKind {
			return ErrConflict
		}
		var body []byte
		err = tx.QueryRowContext(ctx, `SELECT sealed FROM cmp_local_workspace_edit_payloads`+operationKey,
			scope.Tenant, scope.Project, connector, id).Scan(&body)
		if err != nil {
			return err
		}
		return json.Unmarshal(body, &result)
	})
	return result, err
}

func PruneWorkspaceEdits(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_workspace_edit_payloads p USING cmp_local_operations o
		WHERE (p.tenant_id,p.project_id)=($1,$2) AND (p.tenant_id,p.project_id,p.connector_id,p.operation_id)=
			(o.tenant_id,o.project_id,o.connector_id,o.operation_id)
		AND (p.expires_at<=statement_timestamp() OR o.status IN ('succeeded','rejected','uncertain','cancelled'))`, tenant, project)
	return err
}
