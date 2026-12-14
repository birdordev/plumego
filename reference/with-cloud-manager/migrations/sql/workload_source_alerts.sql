WITH clock AS (
    SELECT statement_timestamp() - $3::bigint * interval '1 second' AS heartbeat_cutoff,
           statement_timestamp() - interval '3 minutes' AS pod_cutoff,
           statement_timestamp() - interval '90 seconds' AS container_cutoff
), sources AS MATERIALIZED (
    SELECT s.connector_id||'/'||s.cluster_id||'/'||s.namespace AS subject,
           'kubernetes_pod_source_stale' AS rule,'kubernetes-pod-source' AS kind,
           'stale' AS reason,c.revoked_at,c.last_seen_at>=clock.heartbeat_cutoff AS connected,
           s.observed_at<clock.pod_cutoff AS breached,s.observed_at>=clock.pod_cutoff AS recovered
    FROM cmp_pod_monitor_scopes s
    JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    CROSS JOIN clock
    WHERE (s.tenant_id,s.project_id)=($1,$2)
    UNION ALL
    SELECT s.connector_id||'/'||s.engine,'container_source_unhealthy','container-monitor-source',
           CASE WHEN s.last_attempt<clock.container_cutoff THEN 'stale' ELSE 'unavailable' END,
           c.revoked_at,c.last_seen_at>=clock.heartbeat_cutoff,
           s.last_attempt<clock.container_cutoff
              OR (s.unavailable AND COALESCE(s.unavailable_since,s.last_attempt)<=clock.container_cutoff),
           NOT s.unavailable AND s.last_attempt>=clock.container_cutoff
    FROM cmp_container_monitor_sources s
    JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    CROSS JOIN clock
    WHERE (s.tenant_id,s.project_id)=($1,$2)
), opened AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,rule,subject,kind,'','',reason
    FROM sources WHERE revoked_at IS NULL AND connected AND breached
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,
           CASE WHEN s.subject IS NULL OR s.revoked_at IS NOT NULL THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts a LEFT JOIN sources s ON (s.rule,s.subject)=(a.rule,a.subject_id)
    WHERE (a.tenant_id,a.project_id)=($1,$2)
      AND a.rule IN ('kubernetes_pod_source_stale','container_source_unhealthy') AND a.resolved_at IS NULL
      AND (s.subject IS NULL OR s.revoked_at IS NOT NULL OR (s.connected AND s.recovered))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL
