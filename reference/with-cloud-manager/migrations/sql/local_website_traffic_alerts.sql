WITH clock AS (
    SELECT date_trunc('minute', statement_timestamp()) - interval '2 minutes' AS cutoff
), states AS MATERIALIZED (
    SELECT r.connector_id||'/'||r.site_id||'/'||r.metric AS subject,r.metric,
        r.enabled AND c.revoked_at IS NULL AS monitored,
        s.total >= r.minimum_requests AND s.latest >= clock.cutoff - interval '3 minutes' AS sufficient,
        (CASE r.metric WHEN 'client_error_rate' THEN s.client_errors
            WHEN 'server_error_rate' THEN s.server_errors ELSE s.slow_requests END) * 10000 >= s.total*r.threshold_bp AS breached
    FROM cmp_local_website_traffic_rules r
    JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    CROSS JOIN clock
    CROSS JOIN LATERAL (
        SELECT SUM(m.requests) AS total,MAX(m.minute) AS latest,SUM(m.client_errors) AS client_errors,
            SUM(m.server_errors) AS server_errors,SUM(m.slow_requests) AS slow_requests
        FROM cmp_local_website_traffic_minutes m
        WHERE (m.tenant_id,m.project_id,m.connector_id,m.site_id)=(r.tenant_id,r.project_id,r.connector_id,r.site_id)
        AND r.enabled AND c.revoked_at IS NULL
        AND m.minute >= clock.cutoff - r.window_minutes * interval '1 minute' AND m.minute < clock.cutoff
    ) s
    WHERE (r.tenant_id,r.project_id)=($1,$2)
), queue AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'website_traffic_threshold',subject,'website-traffic','','',metric
      FROM states WHERE monitored AND sufficient AND breached
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,CASE WHEN s.monitored THEN 'aligned' ELSE 'monitoring_ended' END AS reason
    FROM cmp_project_alerts a LEFT JOIN states s ON s.subject=a.subject_id
    WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.rule='website_traffic_threshold' AND a.resolved_at IS NULL
    AND (s.subject IS NULL OR NOT s.monitored OR (s.sufficient AND NOT s.breached))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL
