package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"

	"with-cloud-manager/internal/identity"
)

func authorizeTagAssignmentTargets(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string,
	current, replacement []TagAssignmentRule,
) error {
	desired := make(map[string]struct{}, len(replacement))
	for _, rule := range replacement {
		desired[rule.TargetProject] = struct{}{}
	}
	affected := maps.Clone(desired)
	for _, rule := range current {
		affected[rule.TargetProject] = struct{}{}
	}
	affected[actor.Project] = struct{}{}
	var allowed bool
	err := tx.QueryRowContext(ctx, `WITH affected AS MATERIALIZED (
		SELECT unnest($5::text[]) AS project_id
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
		)`, actor.Tenant, account, actor.Project, actor.Principal, slices.Sorted(maps.Keys(affected)), slices.Sorted(maps.Keys(desired))).Scan(&allowed)
	if err == nil && !allowed {
		return identity.ErrForbidden
	}
	return err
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
