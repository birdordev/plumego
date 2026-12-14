WITH clock AS (
    SELECT date_trunc('minute', statement_timestamp()) AS cutoff
), states AS MATERIALIZED (
    SELECT r.connector_id||'/'||r.resource_id||'/'||r.metric AS subject,r.metric,
        r.enabled AND c.revoked_at IS NULL AND
            (latest.resource_id IS NULL OR latest.resource_id=r.resource_id) AS monitored,
        evidence.points = r.window_minutes AND evidence.measurements = r.window_minutes AS sufficient,evidence.breached,evidence.recovered
    FROM cmp_local_host_threshold_rules r
    JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    CROSS JOIN clock
    LEFT JOIN LATERAL (
        SELECT resource_id,minute FROM cmp_local_host_samples h
        WHERE (h.tenant_id,h.project_id,h.connector_id)=(r.tenant_id,r.project_id,r.connector_id)
        ORDER BY minute DESC LIMIT 1
    ) latest ON true
    CROSS JOIN LATERAL (
        SELECT count(value) AS points,count(DISTINCT measured_at) FILTER (WHERE value IS NOT NULL) AS measurements,
               bool_and(value>=r.threshold) AS breached,
               bool_and(value<r.threshold) AS recovered
        FROM (
            SELECT h.measured_at,CASE r.metric
                WHEN 'cpu_milli' THEN h.cpu_milli
                WHEN 'memory_mib' THEN h.memory_bytes::numeric / 1048576
                ELSE (SELECT max((volume->>'used_bytes')::numeric*10000 /
                                 NULLIF((volume->>'total_bytes')::numeric,0))
                      FROM jsonb_each(h.details->'filesystems') AS mounts(name,volume))
                END AS value
            FROM cmp_local_host_samples h
            WHERE (h.tenant_id,h.project_id,h.connector_id,h.resource_id)=(r.tenant_id,r.project_id,r.connector_id,r.resource_id)
                AND r.enabled AND c.revoked_at IS NULL AND latest.resource_id=r.resource_id
                AND latest.minute>=clock.cutoff-interval '2 minutes'
                AND h.minute>=LEAST(clock.cutoff,latest.minute+interval '1 minute')-r.window_minutes*interval '1 minute'
                AND h.minute<LEAST(clock.cutoff,latest.minute+interval '1 minute')
                AND h.measured_at>=h.minute-interval '1 minute' AND h.measured_at<=statement_timestamp()
        ) points
    ) evidence
    WHERE (r.tenant_id,r.project_id)=($1,$2)
), opened AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'linux_host_threshold',subject,'linux-host','','',metric
    FROM states WHERE monitored AND sufficient AND breached
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,CASE WHEN s.monitored THEN 'aligned' ELSE 'monitoring_ended' END AS reason
    FROM cmp_project_alerts a LEFT JOIN states s ON s.subject=a.subject_id
    WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.rule='linux_host_threshold' AND a.resolved_at IS NULL
        AND (s.subject IS NULL OR NOT s.monitored OR (s.sufficient AND s.recovered))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL
