package podmonitor

import (
	"context"
	"database/sql"
)

const AlertsMigration = "0382_pod_alerts"

func EvaluateAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `
		WITH sources AS MATERIALIZED (
			SELECT s.cluster_id,s.namespace,s.site,s.published,c.revoked_at,
				COALESCE(s.observed_at>=statement_timestamp()-interval '3 minutes',false) AS fresh
			`+scopeJoin+` WHERE (s.tenant_id,s.project_id)=($1,$2)
		), opened AS (
			INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
			SELECT $1,$2,'kubernetes_pod_unhealthy',src.cluster_id||'/'||src.namespace||'/'||p.uid,
				'kubernetes-pod','',src.site,'unhealthy'
			FROM sources src JOIN cmp_pod_monitor_pods p ON
				(p.tenant_id,p.project_id,p.cluster_id,p.namespace,p.generation)=($1,$2,src.cluster_id,src.namespace,src.published)
			WHERE src.revoked_at IS NULL AND src.fresh AND p.state='unhealthy'
				AND p.state_since<=statement_timestamp()-interval '2 minutes'
			ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
		), closing AS (
			SELECT a.alert_id,CASE WHEN src.cluster_id IS NULL OR src.revoked_at IS NOT NULL
				THEN 'monitoring_ended' ELSE 'aligned' END AS reason
			FROM cmp_project_alerts a LEFT JOIN sources src ON
				(src.cluster_id,src.namespace)=(split_part(a.subject_id,'/',1),split_part(a.subject_id,'/',2))
			LEFT JOIN cmp_pod_monitor_pods p ON
				(p.tenant_id,p.project_id,p.cluster_id,p.namespace,p.generation,p.uid)
				=($1,$2,src.cluster_id,src.namespace,src.published,split_part(a.subject_id,'/',3))
			WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'kubernetes_pod_unhealthy') AND a.resolved_at IS NULL
				AND (src.cluster_id IS NULL OR src.revoked_at IS NOT NULL OR (src.fresh AND p.state IS DISTINCT FROM 'unhealthy'))
		)
		UPDATE cmp_project_alerts a SET resolved_at=statement_timestamp(),resolution_reason=closing.reason,revision=a.revision+1
		FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL`, tenant, project)
	return err
}
