package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
)

const TagAssignmentRuleSetMigration = "0308_asset_tag_rule_sets"
const RemoteProjectBindingsMigration = "0309_asset_remote_project_bindings"

func migrateTagAssignment(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, "0009_tag_assignment"); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, TagAssignmentRuleSetMigration)
}

const eligibleRuleProject = `rule.state='mapped' AND (rule.project_id=a.project_id OR EXISTS (
		SELECT 1 FROM cmp_cloud_account_grants AS permitted
		WHERE (permitted.tenant_id,permitted.account_id,permitted.project_id)=(s.tenant_id,s.account_id,rule.project_id)))`

const projectedOwner = `COALESCE(own.project_id,CASE WHEN ` + eligibleRuleProject + ` THEN rule.project_id END,a.project_id)`

const projectedRevision = `COALESCE(own.revision,COALESCE(rule.revision,0)+a.credential_revision)`

const ownershipSource = `CASE
	WHEN own.project_id IS NOT NULL THEN 'manual'
	WHEN ` + eligibleRuleProject + ` THEN rule.assignment_source
	WHEN rule.state IN ('mapped','conflict') THEN 'pending'
	ELSE 'account' END`

func assignProjects(ctx context.Context, tx *sql.Tx, id int64, data string) error {
	_, err := tx.ExecContext(ctx, `WITH incoming AS (
		SELECT DISTINCT ON ("ID") "ID",tags,NULLIF(remote_project,'') AS remote_project
		FROM ROWS FROM(jsonb_to_recordset($2::jsonb) AS ("ID" text,tags jsonb,remote_project text))
		WITH ORDINALITY AS records ORDER BY "ID",ordinality DESC
	), scope AS MATERIALIZED (
		SELECT s.tenant_id,s.account_id,s.scope_id,s.kind,a.credential_revision,
			s.kind='instance' AND EXISTS (SELECT 1 FROM cmp_asset_remote_project_bindings AS binding
				WHERE (binding.tenant_id,binding.account_id)=(s.tenant_id,s.account_id)) AS has_bindings,
			s.kind='instance' AND EXISTS (SELECT 1 FROM cmp_asset_tag_rules AS r
				WHERE (r.tenant_id,r.account_id)=(s.tenant_id,s.account_id)) AS has_tag_rules
		FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE s.scope_id=$1
	), resolved AS (
		SELECT s.tenant_id,s.scope_id,i."ID" AS external_id,s.credential_revision,prev.revision AS prior_revision,
			i.tags,jsonb_typeof(i.tags)='object' AS has_tags,prev.assignment_source AS prior_source,
			COALESCE(b.project_id, retained.project_id) AS remote_owner,
			COALESCE(i.remote_project, retained.remote_project) AS remote_project,
			(s.has_bindings AND i.remote_project IS NULL) OR
				(s.has_tag_rules AND prev.assignment_source='remote_project' AND jsonb_typeof(i.tags) IS DISTINCT FROM 'object') AS uncertain,
			s.account_id
		FROM scope AS s
		CROSS JOIN incoming AS i
		JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(s.scope_id,i."ID") AND o.deletion_confirmed_at IS NULL
		LEFT JOIN cmp_asset_tag_assignments AS prev ON (prev.scope_id,prev.external_id)=(s.scope_id,i."ID")
		LEFT JOIN cmp_asset_remote_project_bindings AS b ON s.has_bindings AND
			(b.tenant_id,b.account_id,b.remote_project)=(s.tenant_id,s.account_id,i.remote_project)
		LEFT JOIN cmp_asset_remote_project_bindings AS retained ON s.has_bindings AND i.remote_project IS NULL AND
			(retained.tenant_id,retained.account_id,retained.remote_project,retained.project_id)=(s.tenant_id,s.account_id,prev.remote_project,prev.project_id)
		LEFT JOIN cmp_asset_ownership AS own ON (own.scope_id,own.external_id)=(s.scope_id,i."ID")
		WHERE own.project_id IS NULL
	), candidates AS (
		SELECT s.*,tag.matches,tag.project_id AS tag_owner
		FROM resolved AS s LEFT JOIN LATERAL (
			SELECT count(DISTINCT r.project_id) AS matches,min(r.project_id) AS project_id
			FROM jsonb_each_text(CASE WHEN s.has_tags THEN s.tags ELSE '{}'::jsonb END) AS t
			JOIN cmp_asset_tag_rules AS r ON (r.tenant_id,r.account_id,r.tag_key,r.tag_value)=(s.tenant_id,s.account_id,t.key,t.value)
			WHERE s.remote_owner IS NULL AND s.uncertain IS NOT TRUE
		) AS tag ON true
		WHERE s.remote_owner IS NOT NULL OR s.uncertain OR s.has_tags OR s.prior_source='remote_project'
	)
	INSERT INTO cmp_asset_tag_assignments AS rule (tenant_id,scope_id,external_id,state,project_id,revision,assignment_source,remote_project)
	SELECT tenant_id,scope_id,external_id,
		CASE WHEN remote_owner IS NOT NULL THEN 'mapped' WHEN uncertain THEN 'conflict'
			ELSE CASE matches WHEN 0 THEN 'inherited' WHEN 1 THEN 'mapped' ELSE 'conflict' END END,
		COALESCE(remote_owner,CASE WHEN matches=1 THEN tag_owner END),
		GREATEST(credential_revision,COALESCE(prior_revision,1))+1,
		CASE WHEN remote_owner IS NOT NULL OR uncertain THEN 'remote_project' ELSE 'tag_rule' END,
		CASE WHEN remote_owner IS NOT NULL THEN remote_project END
	FROM candidates WHERE remote_owner IS NOT NULL OR uncertain OR matches<>0 OR prior_revision IS NOT NULL
	ON CONFLICT (scope_id,external_id) DO UPDATE
		SET state=EXCLUDED.state,project_id=EXCLUDED.project_id,revision=EXCLUDED.revision,
			assignment_source=EXCLUDED.assignment_source,remote_project=EXCLUDED.remote_project
		WHERE (rule.state,rule.project_id,rule.assignment_source,rule.remote_project)
			IS DISTINCT FROM (EXCLUDED.state,EXCLUDED.project_id,EXCLUDED.assignment_source,EXCLUDED.remote_project)`, id, data)
	return err
}
