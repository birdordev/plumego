WITH clock AS (
    SELECT statement_timestamp() - $3::bigint * interval '1 second' AS heartbeat_cutoff,
           statement_timestamp() - $4::bigint * interval '1 second' AS sample_cutoff
), sources AS MATERIALIZED (
    SELECT c.connector_id,c.revoked_at,
           c.last_seen_at >= clock.heartbeat_cutoff AS connected,
           latest.measured_at >= clock.sample_cutoff AS sampling,
           c.resources @> '[{"kind":"linux-host"}]'::jsonb AS host_listed
    FROM cmp_local_connectors c CROSS JOIN clock
    LEFT JOIN LATERAL (
        SELECT measured_at FROM cmp_local_host_samples h
        WHERE (h.tenant_id,h.project_id,h.connector_id)=(c.tenant_id,c.project_id,c.connector_id)
          AND c.revoked_at IS NULL AND c.last_seen_at >= clock.heartbeat_cutoff
        ORDER BY minute DESC LIMIT 1
    ) latest ON true
    WHERE (c.tenant_id,c.project_id)=($1,$2)
), opened AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'local_connector_offline',connector_id,'local-connector','','','offline'
    FROM sources WHERE revoked_at IS NULL AND NOT connected
    UNION ALL
    SELECT $1,$2,'linux_host_sampling_stale',connector_id,'local-connector','','','stale'
    FROM sources WHERE revoked_at IS NULL AND connected AND NOT sampling AND host_listed IS DISTINCT FROM false
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,
        CASE WHEN s.connector_id IS NULL OR s.revoked_at IS NOT NULL
                  OR (a.rule='linux_host_sampling_stale' AND NOT s.host_listed)
            THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts a LEFT JOIN sources s ON s.connector_id=a.subject_id
    WHERE (a.tenant_id,a.project_id)=($1,$2)
      AND a.rule IN ('local_connector_offline','linux_host_sampling_stale') AND a.resolved_at IS NULL
      AND (s.connector_id IS NULL OR s.revoked_at IS NOT NULL
           OR (a.rule='local_connector_offline' AND s.connected)
           OR (a.rule='linux_host_sampling_stale' AND (s.sampling OR NOT s.host_listed)))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL
