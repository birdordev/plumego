package inventory

import (
	"context"
	"database/sql"
	"encoding/json"

	"with-cloud-manager/internal/identity"
)

func authorizeAssignmentTargets(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string,
	current, replacement []string,
) error {
	var allowed bool
	err := tx.QueryRowContext(ctx, `WITH affected AS MATERIALIZED (
		SELECT unnest($5::text[]) AS project_id
		UNION
		SELECT unnest($6::text[])
		UNION
		SELECT $3::text
		UNION
		SELECT r.project_id FROM cmp_inventory_scopes AS s
		JOIN cmp_asset_tag_assignments AS r ON (r.tenant_id,r.scope_id)=(s.tenant_id,s.scope_id)
		JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(r.scope_id,r.external_id)
		WHERE (s.tenant_id,s.account_id)=($1,$2) AND r.state='mapped' AND o.deletion_confirmed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM cmp_asset_ownership AS own WHERE (own.scope_id,own.external_id)=(r.scope_id,r.external_id))
	), authorized AS MATERIALIZED (
		SELECT m.project_id FROM cmp_memberships AS m JOIN cmp_principals AS p USING (tenant_id,principal_id)
		JOIN affected AS a USING (project_id)
		WHERE (m.tenant_id,m.principal_id)=($1,$4) AND m.role='admin' AND m.active AND p.active
		ORDER BY m.project_id FOR SHARE OF m,p
	)
	SELECT (SELECT count(*) FROM affected)=(SELECT count(*) FROM authorized)
		AND NOT EXISTS (
			SELECT 1 FROM unnest($6::text[]) AS target(project_id)
			WHERE target.project_id<>$3 AND NOT EXISTS (SELECT 1 FROM cmp_cloud_account_grants AS g
				WHERE (g.tenant_id,g.account_id,g.project_id)=($1,$2,target.project_id))
		)`, actor.Tenant, account, actor.Project, actor.Principal, current, replacement).Scan(&allowed)
	if err == nil && !allowed {
		return identity.ErrForbidden
	}
	return err
}

func assignmentProjects(rules []TagAssignmentRule, bindings []RemoteProjectBinding) []string {
	projects := make([]string, 0, len(rules)+len(bindings))
	for _, rule := range rules {
		projects = append(projects, rule.TargetProject)
	}
	for _, binding := range bindings {
		projects = append(projects, binding.TargetProject)
	}
	return projects
}

const tagAssignmentWantedRules = `jsonb_to_recordset($3::jsonb) AS w(key text,value text,target_project text)`

func writeTagAssignmentRules(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, rules []TagAssignmentRule) error {
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	args := []any{actor.Tenant, account, string(raw)}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cmp_asset_tag_rules AS r
		WHERE (r.tenant_id,r.account_id)=($1,$2)
		  AND NOT EXISTS (SELECT 1 FROM `+tagAssignmentWantedRules+` WHERE (w.key,w.value)=(r.tag_key,r.tag_value))`, args...); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_asset_tag_rules AS r (tenant_id,account_id,tag_key,tag_value,project_id)
		SELECT $1,$2,w.key,w.value,w.target_project FROM `+tagAssignmentWantedRules+`
		ON CONFLICT (tenant_id,account_id,tag_key,tag_value) DO UPDATE SET project_id=EXCLUDED.project_id
		WHERE r.project_id IS DISTINCT FROM EXCLUDED.project_id`, args...)
	return err
}
