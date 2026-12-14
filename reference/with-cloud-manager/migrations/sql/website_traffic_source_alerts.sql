WITH clock AS (
    SELECT statement_timestamp() - $3::bigint * interval '1 second' AS heartbeat_cutoff,
           statement_timestamp() - interval '2 minutes' AS stale_cutoff,
           statement_timestamp() - interval '90 seconds' AS unavailable_cutoff
), sources AS MATERIALIZED (
    SELECT s.connector_id||'/'||s.site_id AS subject,c.revoked_at,
           c.last_seen_at>=clock.heartbeat_cutoff AS connected,
           s.health_at<clock.stale_cutoff OR s.unavailable_since<=clock.unavailable_cutoff AS breached,
           s.health_at>=clock.stale_cutoff AND s.unavailable_since IS NULL AS recovered,
           CASE WHEN s.health_at<clock.stale_cutoff THEN 'stale' ELSE 'unavailable' END AS reason
    FROM cmp_local_website_traffic_sources s
    JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    CROSS JOIN clock
    WHERE (s.tenant_id,s.project_id)=($1,$2) AND s.health_at IS NOT NULL
), opened AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'website_traffic_source_unhealthy',subject,'website-traffic','','',reason
    FROM sources WHERE revoked_at IS NULL AND connected AND breached
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,
           CASE WHEN s.subject IS NULL OR s.revoked_at IS NOT NULL THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts a LEFT JOIN sources s ON s.subject=a.subject_id
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'website_traffic_source_unhealthy') AND a.resolved_at IS NULL
      AND (s.subject IS NULL OR s.revoked_at IS NOT NULL OR (s.connected AND s.recovered))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL
