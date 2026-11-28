, closing AS (
    SELECT a.alert_id,
        CASE WHEN t.subject_id IS NULL THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts AS a LEFT JOIN tracked AS t USING (subject_id)
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'instance_power_drift') AND a.resolved_at IS NULL
        AND (t.subject_id IS NULL OR t.observed=t.desired)
), resolved AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(clock_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,resolution_reason=c.reason
    FROM closing AS c WHERE a.alert_id=c.alert_id AND a.resolved_at IS NULL
)
INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,asset_id,resource_kind,account_id,region,source_status)
SELECT $1,$2,'instance_power_drift',t.subject_id,t.asset_id,'instance',t.account_id,t.region,'drifted'
FROM tracked AS t WHERE t.observed<>t.desired
ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING;
