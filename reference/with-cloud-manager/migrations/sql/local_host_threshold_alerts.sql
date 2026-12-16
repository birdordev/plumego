WITH clock AS (
    SELECT date_trunc('minute', statement_timestamp()) AS cutoff
), rules AS (
    SELECT tenant_id,project_id,connector_id,resource_id,metric,enabled,window_minutes,threshold,'linux_host_threshold' AS family
    FROM cmp_local_host_threshold_rules WHERE (tenant_id,project_id)=($1,$2)
    UNION ALL
    SELECT tenant_id,project_id,connector_id,resource_id,metric,enabled,window_minutes,threshold,'linux_host_detail_threshold'
    FROM cmp_local_host_detail_threshold_rules WHERE (tenant_id,project_id)=($1,$2)
    UNION ALL
    SELECT tenant_id,project_id,connector_id,resource_id,metric,enabled,window_minutes,threshold,'linux_host_pressure_threshold'
    FROM cmp_local_host_pressure_threshold_rules WHERE (tenant_id,project_id)=($1,$2)
), states AS MATERIALIZED (
    SELECT r.connector_id||'/'||r.resource_id||'/'||r.metric AS subject,r.metric,r.family,
        r.enabled AND c.revoked_at IS NULL AND
            (latest.resource_id IS NULL OR latest.resource_id=r.resource_id) AS monitored,
        CASE WHEN r.metric='service_restart_increase' THEN restarts.breached OR restarts.recovered
            ELSE evidence.points=r.window_minutes AND evidence.measurements=r.window_minutes END AS sufficient,
        CASE WHEN r.metric='service_restart_increase' THEN restarts.breached ELSE evidence.breached END AS breached,
        CASE WHEN r.metric='service_restart_increase' THEN restarts.recovered ELSE evidence.recovered END AS recovered,
        restarts.trigger_evidence
    FROM rules r
    JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    CROSS JOIN clock
    LEFT JOIN LATERAL (
        SELECT resource_id,minute FROM cmp_local_host_samples h
        WHERE (h.tenant_id,h.project_id,h.connector_id)=(r.tenant_id,r.project_id,r.connector_id)
        ORDER BY minute DESC LIMIT 1
    ) latest ON true
    CROSS JOIN LATERAL (
        SELECT ARRAY['pressure', split_part(r.metric,'_',2), split_part(r.metric,'_',3),
            CASE split_part(r.metric,'_',4)
                WHEN '10s' THEN 'ten_second_bps'
                WHEN '60s' THEN 'sixty_second_bps'
                WHEN '300s' THEN 'three_hundred_second_bps'
            END] AS pressure_path, LEAST(clock.cutoff,latest.minute+interval '1 minute') AS window_end
    ) paths
    CROSS JOIN LATERAL (
        SELECT count(value) AS points,count(DISTINCT measured_at) FILTER (WHERE value IS NOT NULL) AS measurements,
               bool_and(value>=r.threshold) AS breached,
               bool_and(value<r.threshold) AS recovered
        FROM (
            SELECT h.measured_at,CASE r.metric
                WHEN 'cpu_milli' THEN h.cpu_milli
                WHEN 'memory_mib' THEN h.memory_bytes::numeric / 1048576
                WHEN 'filesystem_bp' THEN (SELECT max((volume->>'used_bytes')::numeric*10000 /
                                 NULLIF((volume->>'total_bytes')::numeric,0))
                      FROM jsonb_each(h.details->'filesystems') AS mounts(name,volume))
                WHEN 'swap_bp' THEN (h.details->'swap'->>'used_bytes')::numeric*10000 /
                     NULLIF((h.details->'swap'->>'total_bytes')::numeric,0)
                ELSE CASE WHEN r.family='linux_host_pressure_threshold' THEN (h.details #>> paths.pressure_path)::numeric
                    ELSE observed.value END
                END AS value
            FROM cmp_local_host_samples h
            LEFT JOIN LATERAL (
                SELECT CASE WHEN count(*)=count(value) THEN max(value) END AS value
                FROM (
                    SELECT CASE r.metric
                        WHEN 'disk_io_bps' THEN (target->>'read_bytes_per_second')::numeric+(target->>'write_bytes_per_second')::numeric
                        WHEN 'disk_busy_bp' THEN (target->>'busy_bps')::numeric
                        WHEN 'network_drops_ps' THEN (target->>'receive_drops_per_second')::numeric+(target->>'transmit_drops_per_second')::numeric
                        WHEN 'network_errors_ps' THEN (target->>'receive_errors_per_second')::numeric+(target->>'transmit_errors_per_second')::numeric
                        WHEN 'inode_bp' THEN (target->>'used_inodes')::numeric*10000/NULLIF((target->>'total_inodes')::numeric,0)
                        END AS value
                    FROM jsonb_each(CASE
                        WHEN r.metric IN ('disk_io_bps','disk_busy_bp') THEN h.details->'disks'
                        WHEN r.metric IN ('network_drops_ps','network_errors_ps') THEN h.details->'interfaces'
                        WHEN r.metric='inode_bp' THEN h.details->'filesystems'
                        END) AS targets(name,target)
                    WHERE r.metric <> 'inode_bp' OR (target->>'total_inodes')::numeric IS DISTINCT FROM 0
                ) measured
            ) observed ON r.metric IN ('disk_io_bps','disk_busy_bp','network_drops_ps','network_errors_ps','inode_bp')
            WHERE (h.tenant_id,h.project_id,h.connector_id,h.resource_id)=(r.tenant_id,r.project_id,r.connector_id,r.resource_id)
                AND r.enabled AND c.revoked_at IS NULL AND latest.resource_id=r.resource_id
                AND latest.minute>=clock.cutoff-interval '2 minutes'
                AND r.metric<>'service_restart_increase'
                AND h.minute>=paths.window_end-r.window_minutes*interval '1 minute'
                AND h.minute<paths.window_end
                AND h.measured_at>=h.minute-interval '1 minute' AND h.measured_at<=statement_timestamp()
        ) points
    ) evidence
    LEFT JOIN LATERAL (
        WITH samples AS MATERIALIZED (
            SELECT h.minute,h.measured_at,h.details
            FROM cmp_local_host_samples h
            WHERE (h.tenant_id,h.project_id,h.connector_id,h.resource_id)=(r.tenant_id,r.project_id,r.connector_id,r.resource_id)
                AND r.metric='service_restart_increase' AND r.enabled AND c.revoked_at IS NULL
                AND latest.resource_id=r.resource_id AND latest.minute>=clock.cutoff-interval '2 minutes'
                AND h.minute>=paths.window_end-(r.window_minutes+1)*interval '1 minute'
                AND h.minute<paths.window_end
                AND h.measured_at>=h.minute-interval '1 minute' AND h.measured_at<=statement_timestamp()
        ), counters AS (
            SELECT service.name,
                (h.details->'service_restarts'->>service.name)::bigint AS value,
                h.minute
            FROM samples h
            CROSS JOIN LATERAL jsonb_object_keys(CASE WHEN jsonb_typeof(h.details->'services')='object'
                THEN h.details->'services' END) AS service(name)
        ), deltas AS (
            SELECT name,value,lag(value) OVER (PARTITION BY name ORDER BY minute) AS previous
            FROM counters
        ), per_service AS (
            SELECT name,count(value)=r.window_minutes+1 AND COALESCE(bool_and(value>=previous),false) AS complete,
                min(value) AS start_count,max(value) AS end_count,max(value)-min(value) AS increase
            FROM deltas
            GROUP BY name
        ), agreed AS (
            SELECT (SELECT count(DISTINCT measured_at) FROM samples)=r.window_minutes+1 AS window_complete,
                jsonb_agg(jsonb_build_object('name',name,'start_count',start_count,'end_count',end_count) ORDER BY name COLLATE "C")
                    FILTER (WHERE complete AND increase>=r.threshold) AS matches,
                COALESCE(bool_and(complete AND increase<r.threshold),false) AS below
            FROM per_service
        )
        SELECT window_complete AND matches IS NOT NULL AS breached,window_complete AND below AS recovered,
            CASE WHEN window_complete AND matches IS NOT NULL THEN jsonb_build_object(
                'window_start',paths.window_end-(r.window_minutes+1)*interval '1 minute',
                'window_end',paths.window_end-interval '1 minute',
                'threshold',r.threshold,'services',matches)
            END AS trigger_evidence
        FROM agreed
    ) restarts ON r.metric='service_restart_increase'
    WHERE (r.tenant_id,r.project_id)=($1,$2)
), opened AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status,service_restart_evidence)
    SELECT $1,$2,family,subject,'linux-host','','',metric,trigger_evidence
    FROM states WHERE monitored AND sufficient AND breached
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,CASE WHEN s.monitored THEN 'aligned' ELSE 'monitoring_ended' END AS reason
    FROM cmp_project_alerts a LEFT JOIN states s ON (s.subject,s.family)=(a.subject_id,a.rule)
    WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.rule IN ('linux_host_threshold','linux_host_detail_threshold','linux_host_pressure_threshold') AND a.resolved_at IS NULL
        AND (s.subject IS NULL OR NOT s.monitored OR (s.sufficient AND s.recovered))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL
