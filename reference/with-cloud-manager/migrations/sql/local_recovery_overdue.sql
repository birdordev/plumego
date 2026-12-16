-- 写入前再次核对操作状态。同一目标有多次逾期时仅打开一条告警。
WITH pending AS MATERIALIZED (
    SELECT DISTINCT o.connector_id,o.connector_id||'/'||CASE WHEN o.plan->>'kind'='site-project-release'
        THEN 'site-project-data-restore' ELSE o.plan->>'kind' END||'/'||(o.plan->>'target') AS subject
    FROM cmp_local_operations o
    JOIN jsonb_to_recordset($3::jsonb) AS checked(connector_id text,operation_id text,sha text)
        ON (o.connector_id,o.operation_id,o.plan->>'sha256')=(checked.connector_id,checked.operation_id,checked.sha)
    WHERE (o.tenant_id,o.project_id)=($1,$2) AND o.status IN ('requested','approved','claimed','uncertain')
), opened AS (
    INSERT INTO cmp_project_alerts
        (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'local_recovery_overdue',p.subject,'site-recovery','','','overdue'
    FROM pending p JOIN cmp_local_connectors c
      ON (c.tenant_id,c.project_id,c.connector_id)=($1,$2,p.connector_id)
    WHERE c.revoked_at IS NULL
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,CASE WHEN c.connector_id IS NULL OR c.revoked_at IS NOT NULL
        THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts a
    LEFT JOIN pending p ON p.subject=a.subject_id
    LEFT JOIN cmp_local_connectors c
      ON (c.tenant_id,c.project_id,c.connector_id)=($1,$2,split_part(a.subject_id,'/',1))
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'local_recovery_overdue')
      AND a.resolved_at IS NULL AND (p.subject IS NULL OR c.connector_id IS NULL OR c.revoked_at IS NOT NULL)
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL;
