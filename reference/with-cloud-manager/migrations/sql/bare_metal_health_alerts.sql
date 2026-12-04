, active AS MATERIALIZED (
    SELECT alert_id,rule,subject_id,source_status FROM cmp_project_alerts
    WHERE (tenant_id,project_id)=($1,$2) AND rule IN ('bare_metal_health','bare_metal_storage_health')
        AND resolved_at IS NULL
), storage AS (
    SELECT e.subject_id,e.asset_id,e.account_id,e.region,
        CASE WHEN d.drive_count BETWEEN 0 AND $4 AND d.healthy_drives>=0 AND d.warning_drives>=0 AND d.critical_drives>=0
            AND d.healthy_drives+d.warning_drives+d.critical_drives<=d.drive_count THEN
            CASE WHEN d.drive_count=0 THEN 'empty'
                WHEN d.critical_drives>0 THEN 'critical'
                WHEN d.warning_drives>0 AND
                    (d.healthy_drives+d.warning_drives=d.drive_count OR critical.alert_id IS NULL) THEN 'warning'
                WHEN d.healthy_drives=d.drive_count THEN 'ok'
            END
        END AS health
    FROM evidence AS e
    LEFT JOIN LATERAL jsonb_to_record(CASE
        WHEN jsonb_typeof(e.details->'storage')='object'
            AND jsonb_typeof(e.details#>'{storage,drive_count}')='number'
            AND jsonb_typeof(e.details#>'{storage,healthy_drives}')='number'
            AND jsonb_typeof(e.details#>'{storage,warning_drives}')='number'
            AND jsonb_typeof(e.details#>'{storage,critical_drives}')='number'
        THEN e.details->'storage' END) AS d(drive_count numeric,healthy_drives numeric,warning_drives numeric,critical_drives numeric) ON true
    LEFT JOIN active AS critical ON critical.rule='bare_metal_storage_health' AND critical.source_status='critical'
        AND critical.subject_id=e.subject_id||'/critical'
), tracked AS MATERIALIZED (
    SELECT e.subject_id,e.asset_id,e.account_id,e.region,'bare_metal_health' AS rule,
        CASE WHEN e.details->>'health' IN ('ok','warning','critical') THEN e.details->>'health' END AS health
    FROM evidence AS e
    UNION ALL
    SELECT s.subject_id,s.asset_id,s.account_id,s.region,'bare_metal_storage_health',s.health
    FROM storage AS s
), closing AS (
    SELECT a.alert_id,CASE
        WHEN t.subject_id IS NULL OR t.health='empty' THEN 'monitoring_ended'
        WHEN t.health='ok' THEN 'aligned'
        ELSE 'severity_changed' END AS reason
    FROM active AS a
    LEFT JOIN tracked AS t ON a.rule=t.rule AND a.subject_id=t.subject_id||'/'||a.source_status
    WHERE t.subject_id IS NULL OR t.health<>a.source_status
), resolved AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(clock_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,resolution_reason=c.reason
    FROM closing AS c WHERE a.alert_id=c.alert_id AND a.resolved_at IS NULL
)
INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,asset_id,resource_kind,account_id,region,source_status)
SELECT $1,$2,t.rule,t.subject_id||'/'||t.health,t.asset_id,'bare-metal',t.account_id,t.region,t.health
FROM tracked AS t WHERE t.health IN ('warning','critical')
ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING;
