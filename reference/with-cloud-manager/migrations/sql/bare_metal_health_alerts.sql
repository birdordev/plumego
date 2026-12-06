, active AS MATERIALIZED (
    SELECT alert_id,rule,subject_id,source_status FROM cmp_project_alerts
    WHERE (tenant_id,project_id)=($1,$2) AND rule IN (
        'bare_metal_health','bare_metal_storage_health','bare_metal_fan_health','bare_metal_power_supply_health',
        'bare_metal_temperature_health','bare_metal_memory_health','bare_metal_processor_health')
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
), chassis_components AS (
    SELECT e.subject_id,e.asset_id,e.account_id,e.region,c.rule,d."count" AS device_count,d.healthy,d.warning,d.critical,
        h.unverified_chassis=0 AND d.reporting_chassis=h.verified_chassis AND
            d.healthy+d.warning+d.critical=d."count" AND
            (c.family<>'temperature_sensors' OR component.summary->'unclassified'='0'::jsonb) AS complete
    FROM evidence AS e
    CROSS JOIN (VALUES ('bare_metal_fan_health','fans'),('bare_metal_power_supply_health','power_supplies'),
        ('bare_metal_temperature_health','temperature_sensors')) AS c(rule,family)
    LEFT JOIN LATERAL jsonb_to_record(CASE
        WHEN jsonb_typeof(e.details->'chassis_health')='object'
            AND jsonb_typeof(e.details#>'{chassis_health,verified_chassis}')='number'
            AND jsonb_typeof(e.details#>'{chassis_health,unverified_chassis}')='number'
        THEN e.details->'chassis_health' END) AS h(verified_chassis numeric,unverified_chassis numeric)
        ON h.verified_chassis BETWEEN 1 AND $5 AND h.unverified_chassis BETWEEN 0 AND $5-h.verified_chassis
            AND h.verified_chassis=trunc(h.verified_chassis) AND h.unverified_chassis=trunc(h.unverified_chassis)
    LEFT JOIN LATERAL (SELECT e.details->'chassis_health'->c.family AS summary) AS component ON true
    LEFT JOIN LATERAL jsonb_to_record(CASE
        WHEN jsonb_typeof(component.summary)='object'
            AND jsonb_typeof(component.summary->'reporting_chassis')='number'
            AND jsonb_typeof(component.summary->'count')='number'
            AND jsonb_typeof(component.summary->'healthy')='number'
            AND jsonb_typeof(component.summary->'warning')='number'
            AND jsonb_typeof(component.summary->'critical')='number'
        THEN component.summary END)
        AS d(reporting_chassis numeric,"count" numeric,healthy numeric,warning numeric,critical numeric)
        ON d.reporting_chassis BETWEEN 1 AND h.verified_chassis
            AND CASE WHEN d."count" BETWEEN 0 AND $6
                AND d.healthy BETWEEN 0 AND d."count" AND d.warning BETWEEN 0 AND d."count"
                AND d.critical BETWEEN 0 AND d."count"
                THEN d.healthy+d.warning+d.critical<=d."count" END
            AND d.reporting_chassis=trunc(d.reporting_chassis) AND d."count"=trunc(d."count")
            AND d.healthy=trunc(d.healthy) AND d.warning=trunc(d.warning) AND d.critical=trunc(d.critical)
), chassis_health AS (
    SELECT c.subject_id,c.asset_id,c.account_id,c.region,c.rule,
        CASE WHEN c.critical>0 THEN 'critical'
            WHEN c.warning>0 AND (c.complete OR critical.alert_id IS NULL) THEN 'warning'
            WHEN c.complete AND c.device_count=0 THEN 'empty'
            WHEN c.complete AND c.healthy=c.device_count THEN 'ok'
        END AS health
    FROM chassis_components AS c
    LEFT JOIN active AS critical ON critical.rule=c.rule AND critical.source_status='critical'
        AND critical.subject_id=c.subject_id||'/critical'
), system_components AS (
    SELECT e.subject_id,e.asset_id,e.account_id,e.region,c.rule,
        CASE WHEN d.critical>0 THEN 'critical'
            WHEN d.warning>0 AND (complete.covered OR prior.alert_id IS NULL) THEN 'warning'
            WHEN complete.covered AND d.installed=0 THEN 'empty'
            WHEN complete.covered AND d.healthy=d.installed THEN 'ok'
        END AS health
    FROM evidence AS e
    CROSS JOIN (VALUES ('bare_metal_memory_health','memory','slots',$7::numeric),
        ('bare_metal_processor_health','processors','members',$8::numeric)) AS c(rule,family,total_key,max_members)
    CROSS JOIN LATERAL (SELECT e.details->c.family AS summary) AS component
    CROSS JOIN LATERAL (SELECT
        CASE WHEN jsonb_typeof(summary->c.total_key)='number' THEN (summary->>c.total_key)::numeric END AS members,
        CASE WHEN c.family='memory' THEN 0
            WHEN jsonb_typeof(summary->'other')='number' THEN (summary->>'other')::numeric END AS other
    ) AS counts
    LEFT JOIN LATERAL jsonb_to_record(CASE
        WHEN jsonb_typeof(summary)='object'
            AND jsonb_typeof(summary->'installed')='number'
            AND jsonb_typeof(summary->'absent')='number'
            AND jsonb_typeof(summary->'unclassified')='number'
            AND jsonb_typeof(summary->'healthy')='number'
            AND jsonb_typeof(summary->'warning')='number'
            AND jsonb_typeof(summary->'critical')='number'
            AND jsonb_typeof(summary->'unknown_health')='number'
        THEN summary END)
        AS d(installed numeric,absent numeric,unclassified numeric,
            healthy numeric,warning numeric,critical numeric,unknown_health numeric)
        ON CASE WHEN counts.members BETWEEN 0 AND c.max_members AND counts.members=trunc(counts.members)
            AND counts.other BETWEEN 0 AND counts.members AND counts.other=trunc(counts.other)
            AND d.installed BETWEEN 0 AND counts.members AND d.installed=trunc(d.installed)
            AND d.absent BETWEEN 0 AND counts.members AND d.absent=trunc(d.absent)
            AND d.unclassified BETWEEN 0 AND counts.members AND d.unclassified=trunc(d.unclassified)
            AND d.healthy BETWEEN 0 AND d.installed AND d.healthy=trunc(d.healthy)
            AND d.warning BETWEEN 0 AND d.installed AND d.warning=trunc(d.warning)
            AND d.critical BETWEEN 0 AND d.installed AND d.critical=trunc(d.critical)
            AND d.unknown_health BETWEEN 0 AND d.installed AND d.unknown_health=trunc(d.unknown_health)
            THEN d.installed+d.absent+d.unclassified+counts.other=counts.members
                AND d.healthy+d.warning+d.critical+d.unknown_health=d.installed END
    CROSS JOIN LATERAL (
        SELECT d.unclassified=0 AND d.unknown_health=0 AND
            (c.family='memory' OR NOT (e.details ? 'processor_count') OR e.details->'processor_count'=to_jsonb(d.installed)) AS covered
    ) AS complete
    LEFT JOIN active AS prior ON prior.rule=c.rule AND prior.source_status='critical'
        AND prior.subject_id=e.subject_id||'/critical'
), tracked AS MATERIALIZED (
    SELECT e.subject_id,e.asset_id,e.account_id,e.region,'bare_metal_health' AS rule,
        CASE WHEN e.details->>'health' IN ('ok','warning','critical') THEN e.details->>'health' END AS health
    FROM evidence AS e
    UNION ALL
    SELECT s.subject_id,s.asset_id,s.account_id,s.region,'bare_metal_storage_health',s.health
    FROM storage AS s
    UNION ALL
    SELECT c.subject_id,c.asset_id,c.account_id,c.region,c.rule,c.health
    FROM chassis_health AS c
    UNION ALL
    SELECT c.subject_id,c.asset_id,c.account_id,c.region,c.rule,c.health
    FROM system_components AS c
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
