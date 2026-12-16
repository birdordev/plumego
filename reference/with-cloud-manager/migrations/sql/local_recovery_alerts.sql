-- 两次查询之间若有新回执到达，旧操作的复核结果不得关闭新一轮告警。
WITH current_results AS (
    SELECT DISTINCT ON (connector_id,plan->>'kind',plan->>'target')
        connector_id,operation_id,connector_id||'/'||
            CASE WHEN plan->>'kind'='site-project-release' THEN 'site-project-data-restore'
                 ELSE plan->>'kind' END||'/'||(plan->>'target') AS subject
    FROM cmp_local_recovery_results
    WHERE (tenant_id,project_id)=($1,$2) AND dispatch_at IS NOT NULL
      AND status IN ('succeeded','rejected') AND outcome <> 'unbudgeted'
    ORDER BY connector_id,plan->>'kind',plan->>'target',dispatch_at DESC,operation_id COLLATE "C" DESC
), latest AS MATERIALIZED (
    SELECT connector_id,subject,verified.outcome
    FROM current_results
    JOIN jsonb_to_recordset($3::jsonb) AS verified(connector_id text,operation_id text,outcome text)
        USING (connector_id,operation_id)
), opened AS (
    INSERT INTO cmp_project_alerts
        (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'local_recovery_objectives_unhealthy',s.subject,'site-recovery','','',s.outcome
    FROM latest s JOIN cmp_local_connectors c
      ON (c.tenant_id,c.project_id,c.connector_id)=($1,$2,s.connector_id)
    WHERE c.revoked_at IS NULL AND s.outcome IN ('missed','unmeasured')
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,CASE WHEN c.connector_id IS NULL OR c.revoked_at IS NOT NULL
        THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts a
    LEFT JOIN latest s ON s.subject=a.subject_id
    LEFT JOIN cmp_local_connectors c
      ON (c.tenant_id,c.project_id,c.connector_id)=($1,$2,split_part(a.subject_id,'/',1))
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'local_recovery_objectives_unhealthy')
      AND a.resolved_at IS NULL AND (s.outcome='met' OR c.connector_id IS NULL OR c.revoked_at IS NOT NULL)
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL;
