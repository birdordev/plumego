package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

const ContainerAlertsMigration = "0386_container_alerts"
const ContainerdAlertsMigration = "0388_containerd_alerts"

func containerUnhealthySince(previous []byte, items []MonitoredContainer, at time.Time) (string, error) {
	known := map[string]time.Time{}
	if len(previous) > 0 {
		if err := json.Unmarshal(previous, &known); err != nil {
			return "", err
		}
	}
	current := map[string]time.Time{}
	for _, item := range items {
		if item.Unhealthy() {
			since := known[item.ID]
			if since.IsZero() {
				since = at
			}
			current[item.ID] = since
		}
	}
	raw, err := json.Marshal(current)
	return string(raw), err
}

func EvaluateContainerAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `
		WITH sources AS MATERIALIZED (
			SELECT s.connector_id,s.engine,s.unhealthy_since,c.revoked_at,
				s.runtime||'_container_unhealthy' AS rule, s.runtime||'-container' AS resource_kind,
				(NOT s.unavailable AND s.last_attempt>=statement_timestamp()-interval '90 seconds') AS fresh
			`+containerSourceJoin+` WHERE (s.tenant_id,s.project_id)=($1,$2)
		), opened AS (
			INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
			SELECT $1,$2,src.rule,src.connector_id||'/'||src.engine||'/'||failure.key,
				src.resource_kind,'',src.engine,'unhealthy'
			FROM sources src CROSS JOIN LATERAL jsonb_each_text(src.unhealthy_since) failure
			WHERE src.revoked_at IS NULL AND src.fresh AND failure.value::timestamptz<=statement_timestamp()-interval '2 minutes'
			ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
		), closing AS (
			SELECT a.alert_id,CASE WHEN src.connector_id IS NULL OR src.revoked_at IS NOT NULL
				THEN 'monitoring_ended' ELSE 'aligned' END AS reason
			FROM cmp_project_alerts a LEFT JOIN sources src ON
				(src.connector_id,src.engine)=(split_part(a.subject_id,'/',1),split_part(a.subject_id,'/',2))
				AND a.rule=src.rule
			WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.rule IN ('docker_container_unhealthy','containerd_container_unhealthy','podman_container_unhealthy')
				AND a.resolved_at IS NULL
				AND (src.connector_id IS NULL OR src.revoked_at IS NOT NULL OR
				(src.fresh AND NOT src.unhealthy_since ? split_part(a.subject_id,'/',3)))
		)
		UPDATE cmp_project_alerts a SET resolved_at=statement_timestamp(),resolution_reason=closing.reason,revision=a.revision+1
		FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL`, tenant, project)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM cmp_container_monitor_logs WHERE (tenant_id,project_id)=($1,$2)
		AND expires_at<=statement_timestamp()`, tenant, project)
	return err
}
